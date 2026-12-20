package provisioninge2e

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/komari-monitor/komari/cmd/flags"
	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/internal/config"
	"github.com/komari-monitor/komari/internal/machine"
	"github.com/komari-monitor/komari/internal/metricstore"
	"github.com/komari-monitor/komari/internal/pki"
	"github.com/komari-monitor/komari/internal/provisioning"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	"github.com/komari-monitor/komari/web/agent"
)

func TestFormalHubAgentProvisioning(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("optional provisioning runtime first release is Linux; process acceptance runs in Linux CI")
	}
	budget := 8 * time.Minute
	if releaseProfileEnabled() {
		budget = 12 * time.Minute
	}
	started := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	defer func() {
		t.Logf("provisioning elapsed=%s budget=%s context=%v", time.Since(started), budget, ctx.Err())
	}()
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	keys := filepath.Join(dir, "keys")
	fence := filepath.Join(dir, "fence")
	data := filepath.Join(dir, "data")
	identity := filepath.Join(dir, "identity")
	candidate := filepath.Join(dir, "candidate")
	agentKeys := filepath.Join(dir, "agent-keys")
	agentFence := filepath.Join(dir, "agent-fence")
	for _, p := range []string{keys, fence, data, candidate, agentKeys, agentFence} {
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	hubBinary, agentBinary := filepath.Join(dir, "hub"), filepath.Join(dir, "agent")
	build := func(source, output string) {
		t.Helper()
		begin := time.Now()
		defer func() {
			t.Logf("build %s elapsed=%s", filepath.Base(output), time.Since(begin))
		}()
		args := []string{"build", "-race", "-o", output, "."}
		if releaseProfileEnabled() {
			args = []string{"build", "-trimpath", "-ldflags=-s -w", "-o", output, "."}
		}
		cmd := exec.CommandContext(ctx, "go", args...)
		cmd.Dir = source
		cmd.Env = append(os.Environ(), "GOWORK=off")
		if releaseProfileEnabled() && output == agentBinary {
			cmd.Env = append(cmd.Env, "CGO_ENABLED=0")
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("formal binary build: %v %s", err, out)
		}
	}
	build(filepath.Join(root, "hub"), hubBinary)
	build(filepath.Join(root, "agent"), agentBinary)
	configTool := filepath.Join(dir, "pierops-config")
	build(filepath.Join(root, "hub", "cmd", "pierops-config"), configTool)
	write := func(path string, raw []byte) {
		t.Helper()
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	writePub := func(name string, pub any) provisioning.PublicKeyFile {
		t.Helper()
		der, err := x509.MarshalPKIXPublicKey(pub)
		if err != nil {
			t.Fatal(err)
		}
		write(filepath.Join(keys, name), pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
		return provisioning.PublicKeyFile{Directory: keys, Name: name}
	}
	now := time.Now().UTC()
	clientRoot, err := pki.GenerateRootCA(pki.RootCAOptions{Now: now.Add(-48 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	pkiDir := filepath.Join(dir, "pki")
	slot, err := pki.InitIssuingSlot(pkiDir, "main", "runtime test")
	if err != nil {
		t.Fatal(err)
	}
	csr, err := os.ReadFile(slot.CSRPath)
	if err != nil {
		t.Fatal(err)
	}
	issuer, err := pki.SignIssuingCA(clientRoot.Certificate, clientRoot.PrivateKey, csr, pki.IssueCAOptions{Now: now.Add(-48 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pki.ActivateIssuingSlot(pkiDir, "main", issuer.CertificatePEM, clientRoot.CertificatePEM, now); err != nil {
		t.Fatal(err)
	}
	serverRoot, err := pki.GenerateRootCA(pki.RootCAOptions{Now: now.Add(-time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	// ClientAuth and ServerAuth roots are deliberately separate, including EKU.
	serverRootTemplate := *serverRoot.Certificate
	serverRootTemplate.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	serverRootDER, e := x509.CreateCertificate(rand.Reader, &serverRootTemplate, &serverRootTemplate, serverRoot.PrivateKey.Public(), serverRoot.PrivateKey)
	if e != nil {
		t.Fatal(e)
	}
	serverRoot.Certificate, e = x509.ParseCertificate(serverRootDER)
	if e != nil {
		t.Fatal(e)
	}
	serverRoot.CertificatePEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: serverRootDER})
	serverPub, serverPrivate, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	serverTemplate := &x509.Certificate{SerialNumber: big.NewInt(55), BasicConstraintsValid: true, Subject: pkix.Name{CommonName: "test server"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, serverTemplate, serverRoot.Certificate, serverPub, serverRoot.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	serverCert := filepath.Join(keys, "server.crt")
	serverKey := filepath.Join(keys, "server.key")
	serverCA := filepath.Join(keys, "server-ca.crt")
	write(serverCert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	privateDER, _ := x509.MarshalPKCS8PrivateKey(serverPrivate)
	write(serverKey, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privateDER}))
	write(serverCA, serverRoot.CertificatePEM)
	ticketPath := filepath.Join(keys, "ticket.key")
	_, _, _, err = agent.InitSigningKey(ticketPath)
	if err != nil {
		t.Fatal(err)
	}
	ticketEncoded, _, _ := agent.SigningPublicKeyInfo()
	ticket, _ := v2.ParsePublicKey(ticketEncoded)
	configPub, configPrivate, _ := ed25519.GenerateKey(nil)
	privateDER, _ = x509.MarshalPKCS8PrivateKey(configPrivate)
	write(filepath.Join(keys, "configuration.pem"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privateDER}))
	flags.DatabaseType = "sqlite"
	flags.DatabaseFile = filepath.Join(data, "hub.db")
	dbcore.SetVersionID("development")
	if err := dbcore.Initialize(); err != nil {
		t.Fatal(err)
	}
	db := dbcore.GetDBInstance()
	defer dbcore.Close()
	os.Chmod(flags.DatabaseFile, 0600)
	if err := db.Create(&models.User{UUID: "runtime-owner", Username: "runtime-owner", Passwd: "test-unused", AccessRole: "owner"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&models.Session{UUID: "runtime-owner", Session: "isolated-runtime-session", Expires: now.Add(time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := config.Set(metricstore.MetricDBDSNKey, filepath.Join(data, "metrics.db")); err != nil {
		t.Fatal(err)
	}
	if err := metricstore.InitializeStore(); err != nil {
		t.Fatal(err)
	}
	metricstore.CloseStoreContext(context.Background())
	deployment := provisioning.Deployment{Version: 1, DatabasePath: flags.DatabaseFile, KeyDirectory: keys, SigningKeyFile: "configuration.pem", ExpectedKeyID: v2.ConfigSigningKeyID(configPub), InstanceID: "formal-runtime-instance", FenceDirectory: fence, TicketKey: writePub("ticket-public.pem", ticket), InventoryComplete: true, ReleaseKeys: []provisioning.PublicKeyFile{}}
	issuerBlock, _ := pem.Decode(issuer.CertificatePEM)
	issuerCert, _ := x509.ParseCertificate(issuerBlock.Bytes)
	deployment.CAKeys = []provisioning.PublicKeyFile{writePub("root-public.pem", clientRoot.Certificate.PublicKey), writePub("issuer-public.pem", issuerCert.PublicKey)}
	raw, _ := json.Marshal(deployment)
	manifest := filepath.Join(keys, "deployment.json")
	write(manifest, raw)
	configDB, err := deployment.OpenDatabase(false)
	if err != nil {
		t.Fatal(err)
	}
	sql, _ := configDB.DB()
	defer sql.Close()
	configDB.Exec("PRAGMA journal_mode=WAL")
	signer, err := deployment.LoadSigner()
	if err != nil {
		t.Fatal(err)
	}
	base, _ := provisioning.NewStore(configDB, signer, nil)
	if err := base.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	oldSnapshot := filepath.Join(data, "before-fence.db")
	if err := configDB.Exec("VACUUM INTO ?", oldSnapshot).Error; err != nil {
		t.Fatal(err)
	}
	os.Chmod(oldSnapshot, 0600)
	initial, err := provisioning.InitializeFencedStore(configDB, signer, nil, deployment.FenceOptions())
	if err != nil {
		t.Fatal(err)
	}
	initial.CloseFence()
	address := func() string {
		l, e := net.Listen("tcp", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		a := l.Addr().String()
		l.Close()
		return a
	}
	managementAddress, machineAddress := address(), address()
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "TMPDIR=" + dir, "TZ=UTC", "KOMARI_LISTEN=" + managementAddress, "PIEROPS_TICKET_KEY_FILE=" + ticketPath, "PIEROPS_PKI_DIR=" + pkiDir, "PIEROPS_IDENTITY_STATE_DIR=" + filepath.Join(dir, "machine-state"), "PIEROPS_MTLS_LISTEN=" + machineAddress, "PIEROPS_MTLS_SERVER_CERT=" + serverCert, "PIEROPS_MTLS_SERVER_KEY=" + serverKey, "PIEROPS_MTLS_SERVER_CA=" + serverCA, "PIEROPS_PROVISIONING_MANIFEST=" + manifest}
	// Default-off is verified through the actual Hub command as well.
	disabledEnv := []string{}
	for _, value := range env {
		if !strings.HasPrefix(value, "PIEROPS_PROVISIONING_MANIFEST=") {
			disabledEnv = append(disabledEnv, value)
		}
	}
	disabled := exec.CommandContext(ctx, hubBinary, "server", "--database", flags.DatabaseFile)
	disabled.Dir = dir
	disabled.Env = disabledEnv
	disabledOutput, _ := os.Create(filepath.Join(dir, "disabled-hub.log"))
	disabled.Stdout = disabledOutput
	disabled.Stderr = disabledOutput
	if e := disabled.Start(); e != nil {
		t.Fatal(e)
	}
	disabledClient := &http.Client{Timeout: time.Second}
	ready := false
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); {
		r, e := disabledClient.Get("http://" + managementAddress + "/ping")
		if e == nil {
			r.Body.Close()
			if r.StatusCode == 200 {
				ready = true
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !ready {
		disabled.Process.Kill()
		disabled.Wait()
		log, _ := os.ReadFile(filepath.Join(dir, "disabled-hub.log"))
		t.Fatalf("default Hub startup failed: %s", log)
	}
	disabledRequest, _ := http.NewRequest("GET", "http://"+managementAddress+"/api/admin/config/nodes/11111111-1111-4111-8111-111111111111/current", nil)
	disabledRequest.AddCookie(&http.Cookie{Name: "session_token", Value: "isolated-runtime-session"})
	disabledResponse, e := disabledClient.Do(disabledRequest)
	if e != nil {
		t.Fatal(e)
	}
	disabledResponse.Body.Close()
	disabled.Process.Signal(syscall.SIGTERM)
	disabled.Wait()
	disabledOutput.Close()
	if disabledResponse.StatusCode != 503 {
		t.Fatal("default Hub unexpectedly enabled configuration", disabledResponse.StatusCode)
	}
	// Use the actual CLI entrypoint to prove enabled invalid deployments do
	// not leave a management-only or ordinary unfenced process running.
	for _, kind := range []string{"wrong-pin", "missing-fence", "old-database", "unsafe-key-directory"} {
		bad := deployment
		badEnv := append([]string{}, env...)
		database := flags.DatabaseFile
		restore := func() {}
		switch kind {
		case "wrong-pin":
			bad.ExpectedKeyID = "config-ed25519-sha256:" + strings.Repeat("0", 64)
		case "missing-fence":
			original := filepath.Join(fence, "fence.json")
			saved := filepath.Join(fence, "saved.json")
			if e := os.Rename(original, saved); e != nil {
				t.Fatal(e)
			}
			restore = func() { os.Rename(saved, original) }
		case "old-database":
			bad.DatabasePath = oldSnapshot
			database = oldSnapshot
		case "unsafe-key-directory":
			os.Chmod(keys, 0755)
			restore = func() { os.Chmod(keys, 0700) }
		}
		badPath := filepath.Join(keys, "bad-deployment.json")
		raw, _ := json.Marshal(bad)
		write(badPath, raw)
		for i, value := range badEnv {
			if strings.HasPrefix(value, "PIEROPS_PROVISIONING_MANIFEST=") {
				badEnv[i] = "PIEROPS_PROVISIONING_MANIFEST=" + badPath
			}
		}
		failureCtx, stop := context.WithTimeout(ctx, 15*time.Second)
		command := exec.CommandContext(failureCtx, hubBinary, "server", "--database", database)
		command.Dir = dir
		command.Env = badEnv
		output, e := command.CombinedOutput()
		stop()
		restore()
		if e == nil || !bytes.Contains(output, []byte("secure provisioning deployment rejected")) {
			t.Fatalf("formal startup did not reject %s safely: %v %s", kind, e, output)
		}
	}
	hubLog, err := os.Create(filepath.Join(dir, "hub.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer hubLog.Close()
	hub := exec.CommandContext(ctx, hubBinary, "server", "--database", flags.DatabaseFile)
	hub.Dir = dir
	hub.Env = env
	hub.Stdout = hubLog
	hub.Stderr = hubLog
	if err := hub.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if hub.Process != nil {
			hub.Process.Signal(syscall.SIGTERM)
			hub.Wait()
		}
	}()
	client := &http.Client{Timeout: 3 * time.Second}
	wait := func(message string, test func() bool) {
		t.Helper()
		deadline := time.Now().Add(40 * time.Second)
		for time.Now().Before(deadline) {
			if test() {
				return
			}
			time.Sleep(200 * time.Millisecond)
		}
		log, _ := os.ReadFile(filepath.Join(dir, "hub.log"))
		agentOutput, _ := os.ReadFile(filepath.Join(dir, "agent.log"))
		t.Fatalf("%s: Hub=%s Agent=%s", message, log, agentOutput)
	}
	baseURL := "http://" + managementAddress
	wait("actual Hub ready", func() bool {
		r, e := client.Get(baseURL + "/ping")
		if e != nil {
			return false
		}
		r.Body.Close()
		return r.StatusCode == 200
	})
	owner := func(method, path string, body any) map[string]json.RawMessage {
		t.Helper()
		raw, _ := json.Marshal(body)
		r, _ := http.NewRequest(method, baseURL+path, bytes.NewReader(raw))
		r.AddCookie(&http.Cookie{Name: "session_token", Value: "isolated-runtime-session"})
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Idempotency-Key", fmt.Sprintf("runtime-publication-%d", time.Now().UnixNano()))
		resp, e := client.Do(r)
		if e != nil {
			t.Fatal(e)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			t.Fatalf("owner %s: %d %s", path, resp.StatusCode, b)
		}
		var result map[string]json.RawMessage
		json.Unmarshal(b, &result)
		return result
	}
	grant := owner("POST", "/api/admin/enrollment/grants", map[string]any{"node_name": "runtime-node"})
	var grantData struct {
		Token string `json:"token"`
		Grant struct {
			NodeUUID string `json:"node_uuid"`
		} `json:"grant"`
	}
	json.Unmarshal(grant["data"], &grantData)
	if grantData.Token == "" {
		t.Fatal("grant response shape unavailable")
	}
	target, _ := url.Parse(baseURL)
	proxy := httputil.NewSingleHostReverseProxy(target)
	tlsProxy := httptest.NewUnstartedServer(proxy)
	pair, _ := tls.LoadX509KeyPair(serverCert, serverKey)
	tlsProxy.TLS = &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS13}
	tlsProxy.StartTLS()
	defer tlsProxy.Close()
	runAgent := func(args ...string) []byte {
		t.Helper()
		c := exec.CommandContext(ctx, agentBinary, args...)
		c.Dir = dir
		c.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "TMPDIR=" + dir}
		c.Stdin = strings.NewReader(grantData.Token + "\n")
		out, e := c.CombinedOutput()
		if e != nil {
			t.Fatalf("actual Agent command failed: %v %s", e, out)
		}
		return out
	}
	var enrolled struct {
		NodeUUID string `json:"node_uuid"`
	}
	json.Unmarshal(runAgent("enroll", "--endpoint", tlsProxy.URL, "--state-dir", identity, "--ca-cert", serverCA, "--token-stdin"), &enrolled)
	// Prepare an aged, registered test identity so the unmodified renewal task
	// must rotate it during this process acceptance, rather than waiting days.
	pointer, e := os.ReadFile(filepath.Join(identity, "active_generation"))
	if e != nil {
		t.Fatal(e)
	}
	generation := filepath.Join(identity, "generations", strings.TrimSpace(string(pointer)))
	chain, e := os.ReadFile(filepath.Join(generation, "chain.crt"))
	if e != nil {
		t.Fatal(e)
	}
	key, e := os.ReadFile(filepath.Join(generation, "node.key"))
	if e != nil {
		t.Fatal(e)
	}
	oldPair, e := tls.X509KeyPair(chain, key)
	if e != nil {
		t.Fatal(e)
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(serverRoot.CertificatePEM)
	confirmation := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, Certificates: []tls.Certificate{oldPair}}}}
	response, e := confirmation.Post("https://"+machineAddress+"/api/agent/identity/confirm", "application/json", strings.NewReader("{}"))
	if e != nil {
		t.Fatal(e)
	}
	response.Body.Close()
	confirmation.CloseIdleConnections()
	if response.StatusCode != 200 {
		t.Fatal("test identity confirmation rejected")
	}
	metadataRaw, e := os.ReadFile(filepath.Join(generation, "identity.json"))
	if e != nil {
		t.Fatal(e)
	}
	var metadata map[string]any
	if e = json.Unmarshal(metadataRaw, &metadata); e != nil {
		t.Fatal(e)
	}
	originalSerial := metadata["serial_number"].(string)
	authorityCfg, e := pki.ResolvePKIDirConfig(pkiDir, pki.DefaultTrustDomain)
	if e != nil {
		t.Fatal(e)
	}
	authority, e := pki.LoadIssuingAuthority(authorityCfg, time.Now().UTC())
	if e != nil {
		t.Fatal(e)
	}
	pk, e := pki.NewService(configDB, authority)
	if e != nil {
		t.Fatal(e)
	}
	newKey, newCSR, e := pki.GenerateNodeCSR(enrolled.NodeUUID, pki.DefaultTrustDomain)
	if e != nil {
		t.Fatal(e)
	}
	aged, e := pk.IssueAndRegister(ctx, pki.IssueAndRegisterRequest{NodeUUID: enrolled.NodeUUID, CSRPEM: newCSR, Now: time.Now().UTC().Add(-40 * time.Hour), Actor: "runtime-test-fixture"})
	if e != nil {
		t.Fatal(e)
	}
	if e = pk.RevokeCertificate(ctx, originalSerial, "runtime-test", "replace temporary certificate", "", time.Now().UTC()); e != nil {
		t.Fatal(e)
	}
	metadata["serial_number"] = aged.SerialNumber
	metadata["issuing_ca_id"] = aged.IssuingCAID
	metadata["not_before"] = aged.NotBefore
	metadata["not_after"] = aged.NotAfter
	metadataRaw, _ = json.Marshal(metadata)
	for name, body := range map[string][]byte{"node.key": newKey, "certificate.crt": aged.CertificatePEM, "chain.crt": aged.ChainPEM, "identity.json": metadataRaw} {
		write(filepath.Join(generation, name), body)
	}
	hashes := map[string]string{}
	for _, name := range []string{"node.key", "certificate.crt", "chain.crt", "identity.json", "client-ca-roots.crt"} {
		raw, e := os.ReadFile(filepath.Join(generation, name))
		if e != nil {
			t.Fatal(e)
		}
		sum := sha256.Sum256(raw)
		hashes[name] = hex.EncodeToString(sum[:])
	}
	generationManifest, _ := json.Marshal(map[string]any{"version": 1, "sha256": hashes})
	write(filepath.Join(generation, "generation.json"), generationManifest)
	publicDER, _ := x509.MarshalPKIXPublicKey(configPub)
	write(filepath.Join(agentKeys, "configuration-public.pem"), pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: publicDER}))
	agentManifest := filepath.Join(agentKeys, "provisioning.json")
	raw, _ = json.Marshal(struct {
		Version         int    `json:"version"`
		KeyDirectory    string `json:"key_directory"`
		PublicKeyFile   string `json:"public_key_file"`
		ExpectedKeyID   string `json:"expected_key_id"`
		StateDirectory  string `json:"state_directory"`
		PollSeconds     int    `json:"poll_seconds"`
		ApplyMonitoring bool   `json:"apply_monitoring"`
		FenceDirectory  string `json:"fence_directory"`
	}{1, agentKeys, "configuration-public.pem", deployment.ExpectedKeyID, candidate, 2, true, agentFence})
	write(agentManifest, raw)
	runAgent("config-init", "--manifest", agentManifest, "--identity-dir", identity, "--confirm-node", enrolled.NodeUUID)
	agentLog, _ := os.Create(filepath.Join(dir, "agent.log"))
	defer agentLog.Close()
	process := exec.CommandContext(ctx, agentBinary, "--auth-mode", "mtls", "--endpoint", "https://"+machineAddress, "--identity-dir", identity, "--server-ca-cert", serverCA, "--provisioning-manifest", agentManifest, "--interval", "7", "--info-report-interval", "3", "--disable-auto-update", "--month-rotate", "0", "--custom-ipv4", "192.0.2.10", "--custom-ipv6", "2001:db8::10")
	process.Dir = dir
	process.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "TMPDIR=" + dir}
	process.Stdout = agentLog
	process.Stderr = agentLog
	if err := process.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if process.Process != nil {
			process.Process.Signal(syscall.SIGCONT)
			process.Process.Signal(syscall.SIGTERM)
			process.Wait()
		}
	}()
	wait("Agent confirmation", func() bool {
		var count int64
		db.Model(&models.Client{}).Where("uuid = ?", enrolled.NodeUUID).Count(&count)
		return count == 1
	})
	wait("actual automatic identity renewal", func() bool {
		var mode machine.NodeMode
		configDB.Where("node_uuid = ?", enrolled.NodeUUID).First(&mode)
		return mode.LastRenewedAt != nil
	})
	// These samples are real Hub receive times, returned by its existing
	// recent-report API, not the overlay fields or synthetic timer callbacks.
	samplePeriod := func(label string, seconds int) {
		t.Helper()
		since := time.Now().UTC()
		wait(label, func() bool {
			result := owner("GET", "/api/recent/"+enrolled.NodeUUID, nil)
			var reports []v2.Report
			raw := result["data"]
			if len(raw) == 0 {
				raw = result["result"]
			}
			if json.Unmarshal(raw, &reports) != nil {
				return false
			}
			times := []time.Time{}
			for _, r := range reports {
				if r.UpdatedAt.After(since) {
					times = append(times, r.UpdatedAt)
				}
			}
			if len(times) < 4 {
				return false
			}
			for i := 1; i < len(times); i++ {
				gap := times[i].Sub(times[i-1])
				if gap < time.Duration(seconds)*time.Second-400*time.Millisecond || gap > time.Duration(seconds+2)*time.Second {
					t.Fatalf("%s actual receive gap %s, expected %ds", label, gap, seconds)
				}
			}
			t.Logf("%s: %d actual reports, receive window=%s", label, len(times), times[len(times)-1].Sub(times[0]))
			return true
		})
	}
	samplePeriod("local base seven-second cadence", 7)
	if releaseProfileEnabled() {
		switchProfileAgent(t, ctx, &process, "")
		sampleReleaseAgent(t, ctx, process, "default_disabled", 10*time.Second)
		switchProfileAgent(t, ctx, &process, agentManifest)
	}
	var initialBasic models.Client
	db.Where("uuid = ?", enrolled.NodeUUID).First(&initialBasic)
	proposal := v2.ConfigProposal{SchemaVersion: 1, NodeUUID: enrolled.NodeUUID, Revision: 1, IssuedAt: time.Now().Add(-time.Second).Unix(), ExpiresAt: time.Now().Add(time.Hour).Unix(), Monitoring: v2.MonitoringConfig{ReportIntervalSeconds: 2, BasicInfoMinutes: 1}}
	owner("POST", "/api/admin/config/nodes/"+enrolled.NodeUUID+"/publish", map[string]any{"confirm_uuid": enrolled.NodeUUID, "proposal": proposal})
	// Inspect the real dedicated route with the currently persisted (possibly
	// rotated) identity; status codes only, never response bodies or secrets.
	wait("actual configuration sync route", func() bool {
		pointer, e := os.ReadFile(filepath.Join(identity, "active_generation"))
		if e != nil {
			return false
		}
		gen := filepath.Join(identity, "generations", strings.TrimSpace(string(pointer)))
		pair, e := tls.LoadX509KeyPair(filepath.Join(gen, "chain.crt"), filepath.Join(gen, "node.key"))
		if e != nil {
			return false
		}
		probe := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, Certificates: []tls.Certificate{pair}}}}
		defer probe.CloseIdleConnections()
		req, _ := http.NewRequest("GET", "https://"+machineAddress+"/api/agent/config/sync", nil)
		req.Header.Set("X-PierOps-Config-Revision", "0")
		res, e := probe.Do(req)
		if e != nil {
			t.Log("configuration probe transport unavailable")
			return false
		}
		res.Body.Close()
		if res.StatusCode != 200 {
			t.Logf("configuration probe status=%d", res.StatusCode)
		}
		return res.StatusCode == 200
	})
	wait("actual Agent candidate ACK", func() bool {
		var result struct{ Revision uint64 }
		configDB.Table("provisioning_config_receipts").Where("node_uuid = ?", enrolled.NodeUUID).First(&result)
		return result.Revision == 1
	})
	wait("durable active overlay", func() bool {
		raw, e := os.ReadFile(filepath.Join(candidate, "active.json"))
		if e != nil {
			return false
		}
		var a struct{ Revision uint64 }
		return json.Unmarshal(raw, &a) == nil && a.Revision == 1
	})
	activityAt := func(revision uint64, status string) provisioning.Activity {
		t.Helper()
		var observed provisioning.Activity
		var nextProbe time.Time
		wait("authenticated active report "+status, func() bool {
			if time.Now().Before(nextProbe) {
				return false
			}
			nextProbe = time.Now().Add(3 * time.Second)
			result := owner("GET", "/api/admin/config/nodes/"+enrolled.NodeUUID+"/active", nil)
			var state struct {
				PublishedRevision uint64                 `json:"published_revision"`
				Activity          *provisioning.Activity `json:"activity"`
				LastReportAt      int64                  `json:"last_report_at"`
				Stale             bool                   `json:"report_may_be_stale"`
			}
			if json.Unmarshal(result["data"], &state) != nil || state.Activity == nil {
				return false
			}
			a := state.Activity
			if a.Report.AcceptedRevision != revision || a.Report.ActiveRevision != revision || a.Report.ApplyStatus != status || state.LastReportAt == 0 || state.Stale {
				return false
			}
			if a.NodeUUID != enrolled.NodeUUID || a.AuditID == 0 || a.Fingerprint == "" {
				t.Fatal("active transport attribution missing")
			}
			observed = *a
			return true
		})
		return observed
	}
	firstActivity := activityAt(1, "active")
	if firstActivity.Report.Effective.ReportSeconds != 2 || firstActivity.Report.Effective.BasicMinutes != 1 {
		t.Fatal("wrong actual active report")
	}
	// Re-load the actual automatically rotated identity for independent route
	// checks. All credentials remain temporary; no legacy fallback is accepted.
	machineProbe := func(path string, body []byte, legacy bool) int {
		t.Helper()
		pointer, e := os.ReadFile(filepath.Join(identity, "active_generation"))
		if e != nil {
			t.Fatal(e)
		}
		gen := filepath.Join(identity, "generations", strings.TrimSpace(string(pointer)))
		pair, e := tls.LoadX509KeyPair(filepath.Join(gen, "chain.crt"), filepath.Join(gen, "node.key"))
		if e != nil {
			t.Fatal(e)
		}
		probe := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, Certificates: []tls.Certificate{pair}}}}
		defer probe.CloseIdleConnections()
		method := "GET"
		if body != nil {
			method = "POST"
		}
		request, _ := http.NewRequest(method, "https://"+machineAddress+path, bytes.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("X-PierOps-Config-Revision", "0")
		if legacy {
			request.Header.Set("Authorization", "Bearer synthetic-legacy-credential")
		}
		response, e := probe.Do(request)
		if e != nil {
			return 0
		}
		response.Body.Close()
		return response.StatusCode
	}
	if status := machineProbe("/api/agent/config/sync", nil, true); status != 400 {
		t.Fatal("legacy credentials admitted to secure config route", status)
	}
	falseClaim := firstActivity.Report
	falseClaim.Effective.ReportSeconds = 99
	falseBody, _ := json.Marshal(falseClaim)
	if status := machineProbe("/api/agent/config/active", falseBody, false); status != 409 {
		t.Fatal("false signed monitoring claim accepted", status)
	}
	injected := append([]byte{}, falseBody[:len(falseBody)-1]...)
	injected = append(injected, []byte(`,"node_uuid":"22222222-2222-4222-8222-222222222222"}`)...)
	if status := machineProbe("/api/agent/config/active", injected, false); status != 400 {
		t.Fatal("client-selected node accepted", status)
	}
	// Invalid owner parameters must leave both durable candidate and overlay.
	candidateStable, e := os.ReadFile(filepath.Join(candidate, "accepted.json"))
	if e != nil {
		t.Fatal(e)
	}
	activeStable, e := os.ReadFile(filepath.Join(candidate, "active.json"))
	if e != nil {
		t.Fatal(e)
	}
	invalid := proposal
	invalid.BaseRevision = 1
	invalid.Revision = 2
	invalid.Monitoring.ReportIntervalSeconds = 0
	invalidBody, _ := json.Marshal(map[string]any{"confirm_uuid": enrolled.NodeUUID, "proposal": invalid})
	invalidReq, _ := http.NewRequest("POST", baseURL+"/api/admin/config/nodes/"+enrolled.NodeUUID+"/publish", bytes.NewReader(invalidBody))
	invalidReq.AddCookie(&http.Cookie{Name: "session_token", Value: "isolated-runtime-session"})
	invalidReq.Header.Set("Content-Type", "application/json")
	invalidReq.Header.Set("Idempotency-Key", "invalid-runtime-publication")
	invalidResponse, e := client.Do(invalidReq)
	if e != nil {
		t.Fatal(e)
	}
	invalidResponse.Body.Close()
	if invalidResponse.StatusCode != 400 {
		t.Fatal("invalid owner parameter accepted")
	}
	actualCandidate, _ := os.ReadFile(filepath.Join(candidate, "accepted.json"))
	actualActive, _ := os.ReadFile(filepath.Join(candidate, "active.json"))
	if !bytes.Equal(candidateStable, actualCandidate) || !bytes.Equal(activeStable, actualActive) {
		t.Fatal("invalid configuration replaced last known good")
	}
	receiptResult := owner("GET", "/api/admin/config/nodes/"+enrolled.NodeUUID+"/receipt", nil)
	var candidateReceipt struct {
		Receipt *v2.ConfigReceipt `json:"receipt"`
	}
	json.Unmarshal(receiptResult["data"], &candidateReceipt)
	if candidateReceipt.Receipt == nil || candidateReceipt.Receipt.Mode != v2.ConfigCandidateAccepted {
		t.Fatal("candidate ACK was redefined")
	}
	samplePeriod("signed two-second cadence", 2)
	// Basic info is independently observed in the primary database. Base is
	// three minutes; the signed one-minute overlay must refresh it earlier.
	basicDeadline := time.Now().Add(75 * time.Second)
	for time.Now().Before(basicDeadline) {
		var c models.Client
		db.Where("uuid = ?", enrolled.NodeUUID).First(&c)
		if c.UpdatedAt.After(initialBasic.UpdatedAt.Add(40 * time.Second)) {
			break
		}
		time.Sleep(time.Second)
	}
	var refreshed models.Client
	db.Where("uuid = ?", enrolled.NodeUUID).First(&refreshed)
	if !refreshed.UpdatedAt.After(initialBasic.UpdatedAt.Add(40*time.Second)) || refreshed.UpdatedAt.Sub(initialBasic.UpdatedAt) > 90*time.Second {
		t.Fatal("actual one-minute basic-info overlay not observed")
	}
	t.Logf("actual basic-info refresh gap=%s", refreshed.UpdatedAt.Sub(initialBasic.UpdatedAt))
	if releaseProfileEnabled() {
		candidateManifest := filepath.Join(agentKeys, "candidate-profile.json")
		original, e := os.ReadFile(agentManifest)
		if e != nil {
			t.Fatal(e)
		}
		candidateOnly := bytes.Replace(original, []byte(`,"apply_monitoring":true`), nil, 1)
		if bytes.Equal(original, candidateOnly) {
			t.Fatal("profile manifest opt-in")
		}
		write(candidateManifest, candidateOnly)
		switchProfileAgent(t, ctx, &process, candidateManifest)
		sampleReleaseAgent(t, ctx, process, "candidate_sync_retained_overlay_disabled", 10*time.Second)
		switchProfileAgent(t, ctx, &process, agentManifest)
		activityAt(1, "active")
		sampleReleaseAgent(t, ctx, process, "active_normal_sync", 10*time.Second)
	}

	agentCPU := func() (uint64, string) {
		raw, e := os.ReadFile(fmt.Sprintf("/proc/%d/stat", process.Process.Pid))
		if e != nil {
			t.Fatal(e)
		}
		tail := strings.Fields(string(raw)[strings.LastIndex(string(raw), ")")+1:])
		if len(tail) < 13 {
			t.Fatal("process counters unavailable")
		}
		user, e := strconv.ParseUint(tail[11], 10, 64)
		if e != nil {
			t.Fatal(e)
		}
		system, e := strconv.ParseUint(tail[12], 10, 64)
		if e != nil {
			t.Fatal(e)
		}
		status, e := os.ReadFile(fmt.Sprintf("/proc/%d/status", process.Process.Pid))
		if e != nil {
			t.Fatal(e)
		}
		rss := "unknown"
		for _, line := range strings.Split(string(status), "\n") {
			if strings.HasPrefix(line, "VmRSS:") {
				rss = strings.TrimSpace(strings.TrimPrefix(line, "VmRSS:"))
			}
		}
		return user + system, rss
	}
	var auditsBefore, auditsAfter int64
	configDB.Model(&models.OperationAudit{}).Where("action = ?", "config.active").Count(&auditsBefore)
	cpuBefore, _ := agentCPU()
	idleStart := time.Now()
	time.Sleep(10 * time.Second)
	cpuAfter, rss := agentCPU()
	configDB.Model(&models.OperationAudit{}).Where("action = ?", "config.active").Count(&auditsAfter)
	if auditsAfter != auditsBefore {
		t.Fatal("idle heartbeat grew activity audit history")
	}
	ticks, e := exec.CommandContext(ctx, "getconf", "CLK_TCK").Output()
	if e != nil {
		t.Fatal(e)
	}
	hz, e := strconv.ParseFloat(strings.TrimSpace(string(ticks)), 64)
	if e != nil || hz <= 0 {
		t.Fatal("clock tick conversion")
	}
	binaryMode := "race"
	if releaseProfileEnabled() {
		binaryMode = "release_nonrace"
	}
	t.Logf("AGENT_IDLE wall_seconds=%.3f total_agent_cpu_seconds=%.3f rss=%s activity_audit_growth=0 (includes ordinary monitoring; isolated Linux %s binary)", time.Since(idleStart).Seconds(), float64(cpuAfter-cpuBefore)/hz, rss, binaryMode)
	sampleReleaseAgent(t, ctx, process, "long_idle_normal_sync", 60*time.Second)
	// Loss of Hub connectivity preserves the durable candidate. The same live
	// Agent resumes its bounded polling after the real Hub process restarts.
	candidateBefore, e := os.ReadFile(filepath.Join(candidate, "accepted.json"))
	if e != nil {
		t.Fatal(e)
	}
	hub.Process.Signal(syscall.SIGTERM)
	if e := hub.Wait(); e != nil {
		t.Fatal("Hub did not shut down cleanly", e)
	}
	sampleReleaseAgent(t, ctx, process, "hub_unreachable", 10*time.Second)
	time.Sleep(3 * time.Second)
	candidateAfter, e := os.ReadFile(filepath.Join(candidate, "accepted.json"))
	if e != nil || !bytes.Equal(candidateBefore, candidateAfter) {
		t.Fatal("outage changed durable candidate")
	}
	hub = exec.CommandContext(ctx, hubBinary, "server", "--database", flags.DatabaseFile)
	hub.Dir = dir
	hub.Env = env
	hub.Stdout = hubLog
	hub.Stderr = hubLog
	if e := hub.Start(); e != nil {
		t.Fatal(e)
	}
	wait("Hub restart", func() bool {
		r, e := client.Get(baseURL + "/ping")
		if e != nil {
			return false
		}
		r.Body.Close()
		return r.StatusCode == 200
	})
	activityAt(1, "active") // actual outage recovery reestablished a fresh report
	// Restart the actual Agent to exercise OpenReceiver, never re-initialize it.
	process.Process.Signal(syscall.SIGTERM)
	if e := process.Wait(); e != nil {
		t.Fatal("Agent did not shut down cleanly", e)
	}
	process = exec.CommandContext(ctx, agentBinary, "--auth-mode", "mtls", "--endpoint", "https://"+machineAddress, "--identity-dir", identity, "--server-ca-cert", serverCA, "--provisioning-manifest", agentManifest, "--interval", "7", "--info-report-interval", "3", "--disable-auto-update", "--month-rotate", "0", "--custom-ipv4", "192.0.2.10", "--custom-ipv6", "2001:db8::10")
	process.Dir = dir
	process.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "TMPDIR=" + dir}
	process.Stdout = agentLog
	process.Stderr = agentLog
	if e := process.Start(); e != nil {
		t.Fatal(e)
	}
	time.Sleep(3 * time.Second)
	candidateAfter, e = os.ReadFile(filepath.Join(candidate, "accepted.json"))
	if e != nil || !bytes.Equal(candidateBefore, candidateAfter) {
		t.Fatal("same revision was rewritten on restart")
	}
	samplePeriod("restart restores active two-second cadence", 2)
	// Offline rotation is performed through both real CLIs with the Hub and
	// Agent stopped. The fixed Agent root/UUID/accepted revision are unchanged.
	process.Process.Signal(syscall.SIGTERM)
	if e := process.Wait(); e != nil {
		t.Fatal("stop Agent for offline trust update", e)
	}
	hub.Process.Signal(syscall.SIGTERM)
	if e := hub.Wait(); e != nil {
		t.Fatal("stop Hub for offline trust update", e)
	}
	rotatedPub, rotatedPrivate, _ := ed25519.GenerateKey(nil)
	rotatedDER, _ := x509.MarshalPKCS8PrivateKey(rotatedPrivate)
	write(filepath.Join(keys, "configuration-b.pem"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: rotatedDER}))
	writePub("configuration-b-public.pem", rotatedPub)
	exportDir := filepath.Join(dir, "trust-export")
	if e := os.Mkdir(exportDir, 0700); e != nil {
		t.Fatal(e)
	}
	runTool := func(args ...string) {
		t.Helper()
		c := exec.CommandContext(ctx, configTool, args...)
		c.Dir = dir
		c.Env = append(env, "HOME="+dir)
		if out, e := c.CombinedOutput(); e != nil {
			t.Fatalf("formal configuration tool: %v %s", e, out)
		}
	}
	draftFile := filepath.Join(exportDir, "rotation-draft.json")
	runTool("trust-plan", "--manifest", manifest, "--confirm-instance", deployment.InstanceID, "--new-public-key", filepath.Join(keys, "configuration-b-public.pem"), "--expected-generation", "0", "--reason", "formal offline rotation", "--out", draftFile)
	draftBytes, e := os.ReadFile(draftFile)
	if e != nil {
		t.Fatal(e)
	}
	draftHash := sha256.Sum256(draftBytes)
	runTool("trust-update", "--manifest", manifest, "--confirm-instance", deployment.InstanceID, "--policy", draftFile, "--policy-sha256", hex.EncodeToString(draftHash[:]), "--expected-generation", "0", "--reason", "formal offline rotation")
	nodePolicy := filepath.Join(exportDir, "node-policy.json")
	runTool("trust-export", "--manifest", manifest, "--confirm-instance", deployment.InstanceID, "--node", enrolled.NodeUUID, "--out", nodePolicy)
	policyBytes, e := os.ReadFile(nodePolicy)
	if e != nil {
		t.Fatal(e)
	}
	policyHash := sha256.Sum256(policyBytes)
	runAgent("config-trust", "--manifest", agentManifest, "--identity-dir", identity, "--server-ca-cert", serverCA, "--confirm-node", enrolled.NodeUUID, "--policy", nodePolicy, "--policy-sha256", hex.EncodeToString(policyHash[:]), "--expected-generation", "0", "--reason", "formal offline rotation")
	deployment.TrustID = deployment.ExpectedKeyID
	deployment.ExpectedKeyID = v2.ConfigSigningKeyID(rotatedPub)
	deployment.SigningKeyFile = "configuration-b.pem"
	updatedDeployment, _ := json.Marshal(deployment)
	write(manifest, updatedDeployment)
	hub = exec.CommandContext(ctx, hubBinary, "server", "--database", flags.DatabaseFile)
	hub.Dir = dir
	hub.Env = env
	hub.Stdout = hubLog
	hub.Stderr = hubLog
	if e := hub.Start(); e != nil {
		t.Fatal(e)
	}
	wait("Hub offline rotated signer ready", func() bool {
		r, e := client.Get(baseURL + "/ping")
		if e != nil {
			return false
		}
		r.Body.Close()
		return r.StatusCode == 200
	})
	process = exec.CommandContext(ctx, agentBinary, "--auth-mode", "mtls", "--endpoint", "https://"+machineAddress, "--identity-dir", identity, "--server-ca-cert", serverCA, "--provisioning-manifest", agentManifest, "--interval", "7", "--info-report-interval", "3", "--disable-auto-update", "--month-rotate", "0", "--custom-ipv4", "192.0.2.10", "--custom-ipv6", "2001:db8::10")
	process.Dir = dir
	process.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "TMPDIR=" + dir}
	process.Stdout = agentLog
	process.Stderr = agentLog
	if e := process.Start(); e != nil {
		t.Fatal(e)
	}
	freshRotationReport := activityAt(1, "active")
	if freshRotationReport.Report.TrustGeneration != 1 {
		t.Fatal("rotation report not yet a fresh review basis")
	}
	t.Log("formal offline trust rotation A → B complete; next revision retains exact A anchor")
	// A subsequent live revision changes the real schedule, then expires.
	proposal.BaseRevision = 1
	proposal.Revision = 2
	proposal.IssuedAt = time.Now().Add(-time.Second).Unix()
	proposal.ExpiresAt = time.Now().Add(30 * time.Second).Unix()
	proposal.Monitoring.ReportIntervalSeconds = 4
	previewResponse := owner("POST", "/api/admin/config/nodes/"+enrolled.NodeUUID+"/preview", map[string]any{"confirm_uuid": enrolled.NodeUUID, "proposal": proposal})
	var reviewed struct {
		ReviewID string `json:"review_id"`
		Mode     string `json:"mode"`
	}
	if json.Unmarshal(previewResponse["data"], &reviewed) != nil || reviewed.ReviewID == "" || reviewed.Mode != "unsigned_preview" {
		t.Fatal("formal unsigned preview response")
	}
	owner("POST", "/api/admin/config/nodes/"+enrolled.NodeUUID+"/review-publish", map[string]any{"confirm_uuid": enrolled.NodeUUID, "review_id": reviewed.ReviewID})
	t.Log("formal unsigned preview → owner review-publish signed cross-key revision 2")

	wait("second active revision", func() bool {
		raw, e := os.ReadFile(filepath.Join(candidate, "active.json"))
		if e != nil {
			return false
		}
		var a struct{ Revision uint64 }
		return json.Unmarshal(raw, &a) == nil && a.Revision == 2
	})
	activityAt(2, "active")
	samplePeriod("second signed four-second cadence", 4)
	for time.Now().Unix() <= proposal.ExpiresAt+1 {
		time.Sleep(time.Second)
	}
	expiredActivity := activityAt(2, "expired")
	if expiredActivity.Report.Effective.ReportSeconds != 7 || expiredActivity.Report.Effective.BasicMinutes != 3 || expiredActivity.Report.FailureCode != "configuration_expired" {
		t.Fatal("expiry report did not describe exact local base")
	}
	samplePeriod("expiration restores seven-second local base", 7)
	candidateBefore, e = os.ReadFile(filepath.Join(candidate, "accepted.json"))
	if e != nil {
		t.Fatal(e)
	}
	var retained struct{ Revision uint64 }
	if json.Unmarshal(candidateBefore, &retained) != nil || retained.Revision != 2 {
		t.Fatal("expiration erased acceptance watermark")
	}
	// More than the bounded sixteen successors requires controlled recovery.
	// Pause only this isolated Agent, publish seventeen real signed revisions,
	// then prove it reports the gap without resetting/advancing its watermark.
	if e = process.Process.Signal(syscall.SIGSTOP); e != nil {
		t.Fatal(e)
	}
	// Restart while paused to remove any pre-pause in-flight responses, and
	// prove persisted activity is not silently restored as fresh heartbeat.
	hub.Process.Signal(syscall.SIGTERM)
	if e = hub.Wait(); e != nil {
		t.Fatal(e)
	}
	hub = exec.CommandContext(ctx, hubBinary, "server", "--database", flags.DatabaseFile)
	hub.Dir = dir
	hub.Env = env
	hub.Stdout = hubLog
	hub.Stderr = hubLog
	if e = hub.Start(); e != nil {
		t.Fatal(e)
	}
	wait("Hub restart while Agent paused", func() bool {
		response, e := client.Get(baseURL + "/ping")
		if e != nil {
			return false
		}
		response.Body.Close()
		return response.StatusCode == 200
	})
	oldState := owner("GET", "/api/admin/config/nodes/"+enrolled.NodeUUID+"/active", nil)
	var staleState struct {
		Activity *provisioning.Activity `json:"activity"`
		Last     int64                  `json:"last_report_at"`
		Stale    bool                   `json:"report_may_be_stale"`
	}
	if json.Unmarshal(oldState["data"], &staleState) != nil || staleState.Activity == nil || staleState.Last != 0 || !staleState.Stale {
		t.Fatal("Hub restart invented fresh activity")
	}
	for revision := uint64(3); revision <= 19; revision++ {
		successor := proposal
		successor.BaseRevision = revision - 1
		successor.Revision = revision
		successor.IssuedAt = time.Now().Add(-time.Second).Unix()
		successor.ExpiresAt = time.Now().Add(time.Hour).Unix()
		successor.Monitoring.ReportIntervalSeconds = 4
		owner("POST", "/api/admin/config/nodes/"+enrolled.NodeUUID+"/publish", map[string]any{"confirm_uuid": enrolled.NodeUUID, "proposal": successor})
		time.Sleep(350 * time.Millisecond)

		if revision == 10 {
			// Stop Hub before waking the paused Agent: it cannot consume a partial
			// newly published chain while the independent offline policy is installed.
			hub.Process.Signal(syscall.SIGTERM)
			if e := hub.Wait(); e != nil {
				t.Fatal(e)
			}
			process.Process.Signal(syscall.SIGCONT)
			process.Process.Signal(syscall.SIGTERM)
			if e := process.Wait(); e != nil {
				t.Fatal(e)
			}
			checkBefore, e := os.ReadFile(filepath.Join(agentFence, "fence.json"))
			if e != nil {
				t.Fatal(e)
			}
			runAgent("config-check", "--manifest", agentManifest, "--identity-dir", identity, "--confirm-node", enrolled.NodeUUID)
			checkAfter, e := os.ReadFile(filepath.Join(agentFence, "fence.json"))
			if e != nil || !bytes.Equal(checkBefore, checkAfter) {
				t.Fatal("formal offline diagnosis changed fence")
			}
			cPub, cPrivate, _ := ed25519.GenerateKey(nil)
			cDER, _ := x509.MarshalPKCS8PrivateKey(cPrivate)
			write(filepath.Join(keys, "configuration-c.pem"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: cDER}))
			writePub("configuration-c-public.pem", cPub)
			draftC := filepath.Join(exportDir, "rotation-c.json")
			runTool("trust-plan", "--manifest", manifest, "--confirm-instance", deployment.InstanceID, "--new-public-key", filepath.Join(keys, "configuration-c-public.pem"), "--old-state", "retired", "--expected-generation", "1", "--reason", "missed-window cross-key recovery", "--out", draftC)
			draftBytes, e := os.ReadFile(draftC)
			if e != nil {
				t.Fatal(e)
			}
			draftHash := sha256.Sum256(draftBytes)
			runTool("trust-update", "--manifest", manifest, "--confirm-instance", deployment.InstanceID, "--policy", draftC, "--policy-sha256", hex.EncodeToString(draftHash[:]), "--expected-generation", "1", "--reason", "missed-window cross-key recovery")
			revokeA := filepath.Join(exportDir, "revoke-original.json")
			runTool("trust-plan", "--manifest", manifest, "--confirm-instance", deployment.InstanceID, "--key-id", deployment.TrustID, "--state", "revoked", "--expected-generation", "2", "--reason", "original key compromise drill", "--out", revokeA)
			revokeBytes, e := os.ReadFile(revokeA)
			if e != nil {
				t.Fatal(e)
			}
			revokeHash := sha256.Sum256(revokeBytes)
			runTool("trust-update", "--manifest", manifest, "--confirm-instance", deployment.InstanceID, "--policy", revokeA, "--policy-sha256", hex.EncodeToString(revokeHash[:]), "--expected-generation", "2", "--reason", "original key compromise drill")
			nodeC := filepath.Join(exportDir, "node-policy-c.json")
			runTool("trust-export", "--manifest", manifest, "--confirm-instance", deployment.InstanceID, "--node", enrolled.NodeUUID, "--out", nodeC)
			policyBytes, e := os.ReadFile(nodeC)
			if e != nil {
				t.Fatal(e)
			}
			policyHash := sha256.Sum256(policyBytes)
			runAgent("config-trust", "--manifest", agentManifest, "--identity-dir", identity, "--server-ca-cert", serverCA, "--confirm-node", enrolled.NodeUUID, "--policy", nodeC, "--policy-sha256", hex.EncodeToString(policyHash[:]), "--expected-generation", "1", "--reason", "original key compromise drill")
			retained, e := os.ReadFile(filepath.Join(candidate, "accepted.json"))
			if e != nil || !bytes.Equal(retained, candidateBefore) {
				t.Fatal("offline trust update rewrote accepted revision")
			}
			deployment.SigningKeyFile = "configuration-c.pem"
			deployment.ExpectedKeyID = v2.ConfigSigningKeyID(cPub)
			manifestBytes, _ := json.Marshal(deployment)
			write(manifest, manifestBytes)
			hub = exec.CommandContext(ctx, hubBinary, "server", "--database", flags.DatabaseFile)
			hub.Dir = dir
			hub.Env = env
			hub.Stdout = hubLog
			hub.Stderr = hubLog
			if e := hub.Start(); e != nil {
				t.Fatal(e)
			}
			wait("Hub C signer with retired B and revoked A", func() bool {
				res, e := client.Get(baseURL + "/ping")
				if e != nil {
					return false
				}
				res.Body.Close()
				return res.StatusCode == 200
			})
			t.Log("formal trust generation 1 → 3 installed offline; A revoked, B retired, C active; revision 2 anchor retained")
		}
	}
	oldProcess := process
	process = exec.CommandContext(ctx, oldProcess.Path, oldProcess.Args[1:]...)
	process.Dir = oldProcess.Dir
	process.Env = oldProcess.Env
	process.Stdout = oldProcess.Stdout
	process.Stderr = oldProcess.Stderr
	if e := process.Start(); e != nil {
		t.Fatal(e)
	}
	// The original bounded Sync endpoint still refuses the gap. Recovery is a
	// separate fully checked multi-page path, never a latest-head shortcut.
	if status := machineProbe("/api/agent/config/sync", nil, false); status != 409 {
		t.Fatal("short sync admitted history gap", status)
	}
	recovered := activityAt(19, "active")
	if recovered.Report.Effective.ReportSeconds != 4 || recovered.Report.TrustGeneration != 3 {
		t.Fatal("formal paginated recovery report", recovered.Report)
	}
	afterGap, e := os.ReadFile(filepath.Join(candidate, "accepted.json"))
	if e != nil {
		t.Fatal(e)
	}
	var recoveredCandidate struct {
		Revision uint64
		Node     string
	}
	if json.Unmarshal(afterGap, &recoveredCandidate) != nil || recoveredCandidate.Revision != 19 || recoveredCandidate.Node != enrolled.NodeUUID {
		t.Fatal("recovery identity/watermark mismatch")
	}
	progressBytes, e := os.ReadFile(filepath.Join(candidate, "recovery.json"))
	if e != nil {
		t.Fatal(e)
	}
	var completedProgress struct {
		Complete bool
		Pages    []string
	}
	if json.Unmarshal(progressBytes, &completedProgress) != nil || !completedProgress.Complete || len(completedProgress.Pages) != 2 {
		t.Fatal("recovery did not traverse two original pages")
	}
	t.Log("formal Agent verified two immutable recovery pages before accepting/activating revision 19")
	// Rollback copies old parameters into a fresh owner-reviewed revision signed
	// by C. It never replays A's now-revoked signature or lowers a watermark.
	rollbackContext := owner("GET", "/api/admin/config/nodes/"+enrolled.NodeUUID+"/context", nil)
	var contextData struct {
		Revision uint64              `json:"revision"`
		History  []v2.ConfigProposal `json:"history"`
	}
	if json.Unmarshal(rollbackContext["data"], &contextData) != nil || contextData.Revision != 19 {
		t.Fatal("formal rollback context")
	}
	var rollback v2.ConfigProposal
	for _, history := range contextData.History {
		if history.Revision == 1 {
			rollback = history
		}
	}
	if rollback.Revision != 1 || rollback.Monitoring.ReportIntervalSeconds != 2 {
		t.Fatal("original parameters not available for rollback")
	}
	rollback.BaseRevision = 19
	rollback.Revision = 20
	rollback.IssuedAt = time.Now().Unix() - 1
	rollback.ExpiresAt = time.Now().Add(time.Hour).Unix()
	rollbackPreview := owner("POST", "/api/admin/config/nodes/"+enrolled.NodeUUID+"/preview", map[string]any{"confirm_uuid": enrolled.NodeUUID, "proposal": rollback})
	if json.Unmarshal(rollbackPreview["data"], &reviewed) != nil || reviewed.ReviewID == "" {
		t.Fatal("formal rollback preview")
	}
	rollbackPublished := owner("POST", "/api/admin/config/nodes/"+enrolled.NodeUUID+"/review-publish", map[string]any{"confirm_uuid": enrolled.NodeUUID, "review_id": reviewed.ReviewID})
	var rollbackPublication provisioning.Publication
	if json.Unmarshal(rollbackPublished["data"], &rollbackPublication) != nil || rollbackPublication.Revision != 20 || rollbackPublication.Signed.KeyID != deployment.ExpectedKeyID {
		t.Fatal("rollback was not a new C-signed revision")
	}
	activityAt(20, "active")
	samplePeriod("rollback as new revision restores two-second cadence", 2)
	afterGap, e = os.ReadFile(filepath.Join(candidate, "accepted.json"))
	if e != nil {
		t.Fatal(e)
	}
	t.Log("formal rollback of original A parameters produced C-signed revision 20, actual two-second reports observed")

	// Freeze must preserve the newly verified recovered candidate, not a pre-recovery or pre-rollback snapshot.
	candidateBefore = append([]byte{}, afterGap...)
	// The real runtime rechecks historical public material after bootstrap.
	// A newly introduced CA-purpose key reuse must block config traffic.
	conflictDir := filepath.Join(pkiDir, "generations", "inventory-conflict")
	if e = os.Mkdir(conflictDir, 0700); e != nil {
		t.Fatal(e)
	}
	defer os.RemoveAll(conflictDir) // only this explicitly disposable test directory
	template := &x509.Certificate{SerialNumber: big.NewInt(999), Subject: pkix.Name{CommonName: "isolated inventory conflict"}, IsCA: true, BasicConstraintsValid: true, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	conflictDER, e := x509.CreateCertificate(rand.Reader, template, template, configPub, configPrivate)
	if e != nil {
		t.Fatal(e)
	}
	conflictFile := filepath.Join(conflictDir, "root-bundle.crt")
	write(conflictFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: conflictDER}))
	inventoryStatus := func() int {
		request, _ := http.NewRequest("GET", baseURL+"/api/admin/config/nodes/"+enrolled.NodeUUID+"/current", nil)
		request.AddCookie(&http.Cookie{Name: "session_token", Value: "isolated-runtime-session"})
		response, e := client.Do(request)
		if e != nil {
			t.Fatal(e)
		}
		response.Body.Close()
		return response.StatusCode
	}
	if status := inventoryStatus(); status != 503 {
		t.Fatal("post-bootstrap CA purpose conflict admitted", status)
	}
	if e = os.Remove(conflictFile); e != nil {
		t.Fatal(e)
	}
	if e = os.Remove(conflictDir); e != nil {
		t.Fatal(e)
	}
	if status := inventoryStatus(); status != 200 {
		t.Fatal("repair required unsafe reset", status)
	}
	// Identity revocation/freeze remains authoritative for configuration routes.
	owner("POST", "/api/admin/identity/nodes/"+enrolled.NodeUUID+"/manage", map[string]any{"action": "freeze", "confirm_uuid": enrolled.NodeUUID, "reason": "isolated process acceptance"})
	if status := machineProbe("/api/agent/config/sync", nil, false); status != 0 && status != 403 {
		t.Fatal("frozen node admitted to config route", status)
	}
	if status := machineProbe("/api/agent/config/active", falseBody, false); status != 0 && status != 403 {
		t.Fatal("frozen node admitted to active route", status)
	}
	// An authenticated current identity is blocked before it can read new config;
	// the candidate stays present and no local authentication fallback is used.
	time.Sleep(2 * time.Second)
	candidateAfter, e = os.ReadFile(filepath.Join(candidate, "accepted.json"))
	if e != nil || !bytes.Equal(candidateBefore, candidateAfter) {
		t.Fatal("freeze removed or rewrote candidate")
	}
	owner("POST", "/api/admin/identity/nodes/"+enrolled.NodeUUID+"/manage", map[string]any{"action": "revoke-node", "confirm_uuid": enrolled.NodeUUID, "reason": "isolated final identity revocation drill"})
	if status := machineProbe("/api/agent/config/recovery", []byte(`{}`), false); status != 0 && status != 403 {
		t.Fatal("revoked node admitted to recovery", status)
	}
	revokedCandidate, e := os.ReadFile(filepath.Join(candidate, "accepted.json"))
	if e != nil || !bytes.Equal(candidateBefore, revokedCandidate) {
		t.Fatal("identity revocation changed local accepted state")
	}
	t.Log("formal Hub/Agent: owner publication, automatic mTLS sync, durable candidate ACK, observed monitoring cadence, separate active audit/report, renewal, restart, outage and expiry executed")
}
