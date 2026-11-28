package machine

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/internal/access"
	"github.com/komari-monitor/komari/internal/config"
	enroll "github.com/komari-monitor/komari/internal/enrollment"
	"github.com/komari-monitor/komari/internal/metricstore"
	"github.com/komari-monitor/komari/pkg/rpc"
	agent "github.com/komari-monitor/komari/web/agent"
	enrollweb "github.com/komari-monitor/komari/web/enrollment"
	"github.com/komari-monitor/komari/web/filemanager"
)

// runFormalAgent builds and executes the actual independent Agent module. It
// enrolls via the real Hub service over HTTPS, then runs its normal monitoring
// workers and a signed file operation over the dedicated machine listener.
func (f *tlsFixture) runFormalAgent(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	source, err := filepath.Abs("../../../agent")
	if err != nil {
		t.Fatal(err)
	}
	buildContext, cancelBuild := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancelBuild()
	binary := filepath.Join(dir, "pierops-agent")
	build := exec.CommandContext(buildContext, "go", "build", "-race", "-o", binary, ".")
	build.Dir = source
	build.Env = append(os.Environ(), "GOWORK=off")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build actual Agent: %v\n%s", err, output)
	}
	caPath := filepath.Join(dir, "server-ca.crt")
	if err = os.WriteFile(caPath, f.serverRootsPEM, 0600); err != nil {
		t.Fatal(err)
	}
	handler := enrollweb.NewHandler(f.s.Enrollment())
	router := gin.New()
	_ = router.SetTrustedProxies(nil)
	router.POST("/api/enrollment/v1/bootstrap", handler.HandleBootstrap)
	router.POST("/api/enrollment/v1/redeem", handler.HandleRedeem)
	router.POST("/api/enrollment/v1/recover/challenge", handler.HandleRecoverChallenge)
	router.POST("/api/enrollment/v1/recover/complete", handler.HandleRecoverComplete)
	management := httptest.NewUnstartedServer(enrollweb.ProtectIngress(router))
	management.TLS = f.server.TLS.Clone()
	management.TLS.ClientAuth = tls.NoClientCert
	management.TLS.ClientCAs = nil
	management.TLS.VerifyConnection = nil
	management.TLS.VerifyPeerCertificate = nil
	management.TLS.GetConfigForClient = nil
	management.StartTLS()
	defer management.Close()
	grant, err := f.s.Enrollment().CreateGrant(context.Background(), enroll.CreateGrantRequest{NodeName: "formal Agent integration", Now: time.Now().UTC()})
	if err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(dir, "identity")
	enrollmentContext, cancelEnrollment := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancelEnrollment()
	command := exec.CommandContext(enrollmentContext, binary, "enroll", "--endpoint", management.URL, "--state-dir", stateDir, "--ca-cert", caPath, "--token-stdin")
	runtimeEnv := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "TMPDIR=" + dir, "LANG=C", "TZ=UTC"}
	command.Env = runtimeEnv
	command.Dir = dir
	command.Stdin = strings.NewReader(grant.RawToken + "\n")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("actual Agent enrollment failed: %v\n%s", err, output)
	}
	if err = config.Set(metricstore.MetricDBDSNKey, filepath.Join(dir, "metrics.db")); err != nil {
		t.Fatal(err)
	}
	if err = metricstore.InitializeStore(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = metricstore.CloseStoreContext(context.Background()) })
	workspace := filepath.Join(dir, "workspace")
	if err = os.Mkdir(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	workspace, err = filepath.EvalSymlinks(workspace)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(workspace, "transport.txt")
	data := []byte("actual Hub and Agent mTLS operation\n")
	if err = os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "agent.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer logFile.Close()
	worker := exec.Command(binary, "--auth-mode", "mtls", "--endpoint", f.server.URL, "--identity-dir", stateDir, "--server-ca-cert", caPath, "--disable-auto-update", "--interval", "1", "--reconnect-interval", "1", "--max-retries", "1", "--month-rotate", "0", "--custom-ipv4", "192.0.2.10", "--custom-ipv6", "2001:db8::10", "--enable-file-read", "--file-roots", workspace)
	worker.Env = runtimeEnv
	worker.Dir = dir
	worker.Stdout = logFile
	worker.Stderr = logFile
	if err = worker.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var waitError error
	go func() { waitError = worker.Wait(); close(done) }()
	t.Cleanup(func() {
		_ = worker.Process.Signal(os.Interrupt)
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			_ = worker.Process.Kill()
			<-done
		}
	})
	deadline := time.Now().Add(20 * time.Second)
	for !agent.CanControl(grant.Grant.NodeUUID, access.FileRead) {
		select {
		case <-done:
			raw, _ := os.ReadFile(logPath)
			t.Fatalf("actual Agent stopped: %v\n%s", waitError, raw)
		default:
		}
		if time.Now().After(deadline) {
			raw, _ := os.ReadFile(logPath)
			t.Fatalf("actual Agent did not report verified capability\n%s", raw)
		}
		time.Sleep(25 * time.Millisecond)
	}
	operationContext, cancelOperation := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelOperation()
	operationContext = rpc.NewContextWithMeta(operationContext, &rpc.ContextMeta{Principal: &rpc.Principal{Type: rpc.PrincipalInternal}})
	raw, err := filemanager.Call(operationContext, grant.Grant.NodeUUID, "stat", map[string]any{"path": file})
	if err != nil {
		log, _ := os.ReadFile(logPath)
		t.Fatalf("signed file operation through actual Agent: %v\n%s", err, log)
	}
	var result struct {
		Size int64  `json:"size"`
		Name string `json:"name"`
	}
	if json.Unmarshal(raw, &result) != nil || result.Size != int64(len(data)) || result.Name != "transport.txt" {
		t.Fatalf("actual Agent file response mismatch: %s", raw)
	}
	modes := f.s.ConnectionModes(grant.Grant.NodeUUID)
	if len(modes) != 1 || modes[0] != "mtls" {
		t.Fatalf("actual Agent did not use exclusive machine transport: %v", modes)
	}
	t.Log(fmt.Sprintf("formal Agent UUID=%s authenticated via HTTPS enrollment and TLS 1.3 WSS; signed file stat returned %d bytes", grant.Grant.NodeUUID, result.Size))
}
