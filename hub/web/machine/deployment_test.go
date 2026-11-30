package machine

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/internal/pki"
	config "github.com/komari-monitor/komari/internal/provisioning"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	serverAgent "github.com/komari-monitor/komari/web/agent"
	"github.com/komari-monitor/komari/web/api"
	provisionweb "github.com/komari-monitor/komari/web/provisioning"
	management "github.com/komari-monitor/komari/web/router"
	"github.com/pquerna/otp/totp"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// The PKI fixture retains its existing global identity DB. Configuration uses
// a separate temporary DB bound to the same immutable verified node UUIDs;
// this exercises dependency injection without resetting dbcore or deleting
// the preceding lifecycle cases' state. No production database is involved.
func (f *tlsFixture) protectedConfigurationDeployment(t *testing.T) {
	gin.SetMode(gin.TestMode)
	node := f.node(t, true)
	dir := t.TempDir()
	keys := t.TempDir()
	fence := t.TempDir()
	for _, path := range []string{dir, keys, fence} {
		if err := os.Chmod(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, "configuration.db")
	db, err := gorm.Open(sqlite.Open(path+"?_journal_mode=WAL&_synchronous=FULL&_foreign_keys=on&_busy_timeout=5000"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	sql, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sql.Close()
	sql.SetMaxOpenConns(1)
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&models.Client{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&models.Client{UUID: node.result.NodeUUID}).Error; err != nil {
		t.Fatal(err)
	}
	configPub, configPrivate, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	write := func(name string, raw []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(keys, name), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	privateDER, err := x509.MarshalPKCS8PrivateKey(configPrivate)
	if err != nil {
		t.Fatal(err)
	}
	write("signer.pem", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privateDER}))
	writePub := func(name string, pub any) config.PublicKeyFile {
		t.Helper()
		der, err := x509.MarshalPKIXPublicKey(pub)
		if err != nil {
			t.Fatal(err)
		}
		write(name, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
		return config.PublicKeyFile{Directory: keys, Name: name}
	}
	encoded, _, ok := serverAgent.SigningPublicKeyInfo()
	if !ok {
		t.Fatal("test ticket key unavailable")
	}
	ticket, err := v2.ParsePublicKey(encoded)
	if err != nil {
		t.Fatal(err)
	}
	deployment := config.Deployment{Version: 1, DatabasePath: path, KeyDirectory: keys, SigningKeyFile: "signer.pem", ExpectedKeyID: v2.ConfigSigningKeyID(configPub), InstanceID: "isolated-tls-deployment", FenceDirectory: fence, TicketKey: writePub("ticket.pem", ticket), InventoryComplete: true, ReleaseKeys: []config.PublicKeyFile{}}
	caConfig, err := pki.ResolvePKIDirConfig(f.caDir, pki.DefaultTrustDomain)
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := os.ReadFile(caConfig.ClientCABundlePath)
	if err != nil {
		t.Fatal(err)
	}
	caKeys := map[string]any{}
	issuer := f.pk.Authority().IssuingCertificate()
	caKeys[fmt.Sprintf("%x", issuer.RawSubjectPublicKeyInfo)] = issuer.PublicKey
	for len(bytes.TrimSpace(bundle)) > 0 {
		block, rest := pem.Decode(bundle)
		if block == nil {
			t.Fatal("test CA bundle malformed")
		}
		bundle = rest
		certificate, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		caKeys[fmt.Sprintf("%x", certificate.RawSubjectPublicKeyInfo)] = certificate.PublicKey
	}
	for _, pub := range caKeys {
		deployment.CAKeys = append(deployment.CAKeys, writePub(fmt.Sprintf("ca-%d.pem", len(deployment.CAKeys)), pub))
	}
	raw, err := json.Marshal(deployment)
	if err != nil {
		t.Fatal(err)
	}
	write("deployment.json", raw)
	loaded, err := config.LoadDeployment(filepath.Join(keys, "deployment.json"))
	if err != nil {
		t.Fatal(err)
	}
	signer, err := loaded.LoadSigner()
	if err != nil {
		t.Fatal(err)
	}
	base, err := config.NewStore(db, signer, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := base.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	store, err := config.InitializeFencedStore(db, signer, nil, loaded.FenceOptions())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseFence()
	handler := provisionweb.NewHandler(store, f.s)
	router := gin.New()
	router.Use(api.IdentityMiddleware())
	management.RegisterWithProvisioning(router, handler)
	owner := "protected-config-owner"
	if err := f.db.Create(&models.User{UUID: owner, Username: owner, Passwd: "unused-test", AccessRole: "owner", TwoFactor: "JBSWY3DPEHPK3PXP"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Create(&models.Session{UUID: owner, Session: "session-protected-config", Expires: time.Now().Add(time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	proposal := v2.ConfigProposal{SchemaVersion: 1, NodeUUID: node.result.NodeUUID, Revision: 1, IssuedAt: now.Unix(), ExpiresAt: now.Add(time.Hour).Unix(), Monitoring: v2.MonitoringConfig{ReportIntervalSeconds: 3, BasicInfoMinutes: 5}}
	body, _ := json.Marshal(map[string]any{"confirm_uuid": proposal.NodeUUID, "proposal": proposal})
	request := httptest.NewRequest("POST", "/api/admin/config/nodes/"+proposal.NodeUUID+"/publish", bytes.NewReader(body))
	request.AddCookie(&http.Cookie{Name: "session_token", Value: "session-protected-config"})
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "protected-http-publish")
	code, err := totp.GenerateCode("JBSWY3DPEHPK3PXP", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("X-2FA-Code", code)
	output := httptest.NewRecorder()
	router.ServeHTTP(output, request)
	if output.Code != 200 {
		t.Fatal("protected publication failed", output.Code, output.Body)
	}
	machine := httptest.NewUnstartedServer(ProtectIngress(NewRouterWithProvisioning(f.s, handler)))
	machine.Config.ConnContext = f.s.ConnContext
	machine.Listener = f.s.TrackListener(machine.Listener)
	machine.TLS = f.server.TLS.Clone()
	machine.StartTLS()
	defer machine.Close()
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: f.config(node), DisableKeepAlives: true}}
	defer client.CloseIdleConnections()
	response, err := client.Get(machine.URL + "/api/agent/config")
	if err != nil {
		t.Fatal(err)
	}
	raw, err = io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != 200 {
		t.Fatal("protected TLS pull", response.StatusCode, err)
	}
	envelope, err := v2.DecodeSignedConfig(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v2.VerifyConfig(envelope, proposal.NodeUUID, 0, time.Now(), configPub); err != nil {
		t.Fatal(err)
	}
	publication, err := store.Current(context.Background(), proposal.NodeUUID)
	if err != nil {
		t.Fatal(err)
	}
	ack := v2.ConfigAck{Version: 1, Mode: v2.ConfigCandidateAccepted, Revision: 1, Digest: publication.Digest}
	body, _ = json.Marshal(ack)
	response, err = client.Post(machine.URL+"/api/agent/config/ack", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	raw, err = io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != 200 {
		t.Fatal("protected TLS ACK", response.StatusCode, string(raw), err)
	}
	receipt, err := v2.DecodeConfigReceipt(bytes.NewReader(raw))
	if err != nil || receipt.ValidateFor(proposal.NodeUUID, ack) != nil {
		t.Fatal(receipt, err)
	}
	store.CloseFence()
	diagnosis, err := config.InspectFence(context.Background(), db, signer, loaded.FenceOptions())
	if err != nil || diagnosis.State != "ready" || diagnosis.DatabaseSequence == nil || *diagnosis.DatabaseSequence != 2 {
		t.Fatal("protected chain did not advance external fence", diagnosis, err)
	}
}
