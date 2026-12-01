package machine

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/komari-monitor/komari/cmd/flags"
	"github.com/komari-monitor/komari/database/dbcore"
	enroll "github.com/komari-monitor/komari/internal/enrollment"
	identity "github.com/komari-monitor/komari/internal/machine"
	"github.com/komari-monitor/komari/internal/mtlstransport"
	"github.com/komari-monitor/komari/internal/pki"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	agent "github.com/komari-monitor/komari/web/agent"
	"github.com/komari-monitor/komari/web/connection"
	"gorm.io/gorm"
)

type tlsFixture struct {
	s              *identity.Service
	pk             *pki.Service
	db             *gorm.DB
	server         *httptest.Server
	roots          *x509.CertPool
	caDir          string
	serverRootsPEM []byte
}
type tlsNode struct {
	result *enroll.EnrollmentResult
	pair   tls.Certificate
	key    []byte
}

func newTLSFixture(t *testing.T) *tlsFixture {
	t.Helper()
	now := time.Now().UTC()
	dir := t.TempDir()
	flags.DatabaseType = "sqlite"
	flags.DatabaseFile = filepath.Join(dir, "hub.db")
	db := dbcore.GetDBInstance()
	sql, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sql.SetMaxOpenConns(1)
	root, err := pki.GenerateRootCA(pki.RootCAOptions{Now: now.Add(-48 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	caDir := filepath.Join(dir, "pki")
	slot, err := pki.InitIssuingSlot(caDir, "test", "test only")
	if err != nil {
		t.Fatal(err)
	}
	csr, err := os.ReadFile(slot.CSRPath)
	if err != nil {
		t.Fatal(err)
	}
	issuer, err := pki.SignIssuingCA(root.Certificate, root.PrivateKey, csr, pki.IssueCAOptions{Now: now.Add(-48 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pki.ActivateIssuingSlot(caDir, "test", issuer.CertificatePEM, root.CertificatePEM, now); err != nil {
		t.Fatal(err)
	}
	cfg, err := pki.ResolvePKIDirConfig(caDir, pki.DefaultTrustDomain)
	if err != nil {
		t.Fatal(err)
	}
	authority, err := pki.LoadIssuingAuthority(cfg, now)
	if err != nil {
		t.Fatal(err)
	}
	pk, err := pki.NewService(db, authority)
	if err != nil {
		t.Fatal(err)
	}
	service, err := identity.New(db, pk, filepath.Join(dir, "auth"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close(); identity.SetDefault(nil); _ = dbcore.Close() })
	identity.SetDefault(service)
	t.Cleanup(agent.ConfigureMachineAuthorization(service))
	service.SetOnChange(func(node, keep string) { service.CloseConnections(node, keep); agent.ClearMachineState(node) })
	ticketPub, ticketKey, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = agent.SetSigningKey(ticketKey); err != nil {
		t.Fatal(err)
	}
	encoded, _ := v2.FormatPublicKey(ticketPub)
	if err = service.ConfigureEnrollment(func() (string, string, bool) { return encoded, v2.PublicKeyID(ticketPub), true }); err != nil {
		t.Fatal(err)
	}
	serverRootPub, serverRootKey, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	serverRootTemplate := &x509.Certificate{SerialNumber: big.NewInt(54), Subject: pkix.Name{CommonName: "Separate HTTPS test root"}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, MaxPathLen: 1}
	serverRootDER, err := x509.CreateCertificate(rand.Reader, serverRootTemplate, serverRootTemplate, serverRootPub, serverRootKey)
	if err != nil {
		t.Fatal(err)
	}
	serverRootCertificate, err := x509.ParseCertificate(serverRootDER)
	if err != nil {
		t.Fatal(err)
	}
	serverRoot := &pki.GeneratedRootCA{Certificate: serverRootCertificate, PrivateKey: serverRootKey}
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(55), Subject: pkix.Name{CommonName: "test HTTPS"}, DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, template, serverRoot.Certificate, pub, serverRoot.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pair := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}
	roots := x509.NewCertPool()
	roots.AddCert(serverRoot.Certificate)
	tlsConfig, err := mtlstransport.NewTLSConfig(service, pk, pair, roots)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(ProtectIngress(NewRouter(service)))
	server.Config.ConnContext = service.ConnContext
	server.Listener = service.TrackListener(server.Listener)
	server.TLS = tlsConfig
	server.StartTLS()
	t.Cleanup(server.Close)
	return &tlsFixture{s: service, pk: pk, db: db, server: server, roots: roots, caDir: caDir, serverRootsPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: serverRootCertificate.Raw})}
}
func (f *tlsFixture) node(t *testing.T, confirm bool) *tlsNode {
	t.Helper()
	now := time.Now().UTC()
	grant, err := f.s.Enrollment().CreateGrant(context.Background(), enroll.CreateGrantRequest{NodeName: "TLS test node", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	key, csr, err := pki.GenerateNodeCSR(grant.Grant.NodeUUID, pki.DefaultTrustDomain)
	if err != nil {
		t.Fatal(err)
	}
	result, err := f.s.Enrollment().Redeem(context.Background(), enroll.RedeemRequest{Token: grant.RawToken, RequestID: "TLS-request-001", CSRPEM: string(csr), Now: now})
	if err != nil {
		t.Fatal(err)
	}
	pair, err := tls.X509KeyPair([]byte(result.ChainPEM), key)
	if err != nil {
		t.Fatal(err)
	}
	node := &tlsNode{result: result, pair: pair, key: key}
	if confirm {
		if _, err = f.s.Confirm(context.Background(), []byte(result.ChainPEM), now); err != nil {
			t.Fatal(err)
		}
	}
	return node
}
func (f *tlsFixture) config(node *tlsNode) *tls.Config {
	config := &tls.Config{MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13, RootCAs: f.roots, ServerName: "localhost"}
	if node != nil {
		config.Certificates = []tls.Certificate{node.pair}
	}
	return config
}
func (f *tlsFixture) request(t *testing.T, config *tls.Config, path, body string, headers http.Header) (int, []byte, error) {
	t.Helper()
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: config, DisableKeepAlives: true}}
	defer client.CloseIdleConnections()
	request, err := http.NewRequest("POST", f.server.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header = headers
	if request.Header == nil {
		request.Header = make(http.Header)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	return response.StatusCode, raw, err
}
func (f *tlsFixture) socket(t *testing.T, node *tlsNode) *websocket.Conn {
	t.Helper()
	dialer := websocket.Dialer{TLSClientConfig: f.config(node), HandshakeTimeout: 5 * time.Second}
	conn, _, err := dialer.Dial("wss"+strings.TrimPrefix(f.server.URL, "https")+"/api/clients/v2/rpc", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err = conn.WriteJSON(v2.Request{JSONRPC: v2.Version, ID: "test", Method: v2.MethodAgentBasicInfo, Params: map[string]any{"info": map[string]any{}}}); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	var response v2.Response
	if err = conn.ReadJSON(&response); err != nil || response.Error != nil {
		t.Fatalf("actual WS RPC failed: %+v %v", response.Error, err)
	}
	return conn
}
func mustDisconnect(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	start := time.Now()
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, _, err := conn.ReadMessage(); err == nil {
		t.Fatal("connection remained usable")
	}
	if time.Since(start) > 2500*time.Millisecond {
		t.Fatal("connection only timed out at client rather than being actively disconnected")
	}
}
func TestMTLSTransportSecurityAndLifecycle(t *testing.T) {
	f := newTLSFixture(t)
	node := f.node(t, false)
	t.Run("requires-real-client-cert-not-headers", func(t *testing.T) {
		status, _, err := f.request(t, f.config(nil), "/api/agent/identity/confirm", "{}", http.Header{"X-SSL-Client-Cert": []string{node.result.CertificatePEM}, "X-Client-UUID": []string{node.result.NodeUUID}})
		if err == nil && status < 400 {
			t.Fatal("certificate headers authenticated without TLS certificate")
		}
	})
	t.Run("pending-has-no-operational-access", func(t *testing.T) {
		status, _, err := f.request(t, f.config(node), "/api/clients/v2/rpc", `{"jsonrpc":"2.0","method":"agent.basic_info","id":1,"params":{"info":{}}}`, nil)
		if err != nil || status != 403 {
			t.Fatalf("pending identity entered operational route: %d %v", status, err)
		}
	})
	t.Run("confirmation-binds-certificate-not-header", func(t *testing.T) {
		status, raw, err := f.request(t, f.config(node), "/api/agent/identity/confirm", "{}", http.Header{"X-Client-UUID": []string{"other-node"}, "X-SSL-Client-Cert": []string{"forged"}})
		if err != nil || status != 200 || !bytes.Contains(raw, []byte(node.result.NodeUUID)) {
			t.Fatalf("certificate identity not confirmed: %d %s %v", status, raw, err)
		}
	})
	t.Run("server-hostname-verification", func(t *testing.T) {
		config := f.config(node)
		config.ServerName = "wrong.example.invalid"
		if _, _, err := f.request(t, config, "/api/agent/identity/confirm", "{}", nil); err == nil {
			t.Fatal("wrong server hostname accepted")
		}
	})
	t.Run("tls12-downgrade-rejected", func(t *testing.T) {
		config := f.config(node)
		config.MinVersion = tls.VersionTLS12
		config.MaxVersion = tls.VersionTLS12
		if _, _, err := f.request(t, config, "/api/agent/identity/confirm", "{}", nil); err == nil {
			t.Fatal("TLS 1.2 downgrade accepted")
		}
	})
	t.Run("wrong-server-ca", func(t *testing.T) {
		config := f.config(node)
		config.RootCAs = x509.NewCertPool()
		if _, _, err := f.request(t, config, "/api/agent/identity/confirm", "{}", nil); err == nil {
			t.Fatal("unknown HTTPS CA accepted")
		}
	})
	t.Run("unregistered-cryptographically-valid", func(t *testing.T) {
		key, csr, err := pki.GenerateNodeCSR(node.result.NodeUUID, pki.DefaultTrustDomain)
		if err != nil {
			t.Fatal(err)
		}
		issued, err := f.pk.Authority().IssueNodeCertificate(pki.IssueRequest{NodeUUID: node.result.NodeUUID, CSRPEM: csr, Now: time.Now().UTC()})
		if err != nil {
			t.Fatal(err)
		}
		pair, err := tls.X509KeyPair(issued.ChainPEM, key)
		if err != nil {
			t.Fatal(err)
		}
		config := f.config(nil)
		config.Certificates = []tls.Certificate{pair}
		if status, _, err := f.request(t, config, "/api/agent/identity/confirm", "{}", nil); err == nil && status < 400 {
			t.Fatal("unregistered certificate authenticated")
		}
	})
	t.Run("no-admin-plugin-or-enrollment-routes", func(t *testing.T) {
		for _, path := range []string{"/api/admin/access/users", "/api/enrollment/v1/redeem", "/api/rpc2", "/api/plugins/anything"} {
			status, _, err := f.request(t, f.config(node), path, "{}", nil)
			if err != nil || status != 404 {
				t.Fatalf("unexpected route %s: %d %v", path, status, err)
			}
		}
	})
	t.Run("rejects-legacy-credential-on-mtls", func(t *testing.T) {
		status, _, err := f.request(t, f.config(node), "/api/agent/identity/confirm?token=test-only", "{}", nil)
		if err != nil || status != 400 {
			t.Fatalf("legacy credential accepted: %d %v", status, err)
		}
	})
	t.Run("cross-node-basic-info-rejected", func(t *testing.T) {
		raw, _ := json.Marshal(v2.Request{JSONRPC: v2.Version, ID: 1, Method: v2.MethodAgentBasicInfo, Params: map[string]any{"info": map[string]any{"uuid": "other-node"}}})
		status, _, err := f.request(t, f.config(node), "/api/clients/v2/rpc", string(raw), nil)
		if err != nil || status != 400 {
			t.Fatalf("cross-node payload accepted: %d %v", status, err)
		}
	})
	t.Run("formal-agent-enrollment-monitoring-and-file-ticket", func(t *testing.T) { f.runFormalAgent(t) })
	t.Run("actual-wss-rpc", func(t *testing.T) { _ = f.socket(t, node) })
	t.Run("machine-websocket-bypasses-plugin-hooks", func(t *testing.T) {
		old := connection.Interceptor()
		connection.SetFrameInterceptor(denyMachinePlugin{})
		defer connection.SetFrameInterceptor(old)
		_ = f.socket(t, node)
	})
	t.Run("session-resumption-disabled", func(t *testing.T) {
		config := f.config(node)
		config.ClientSessionCache = tls.NewLRUClientSessionCache(4)
		transport := &http.Transport{TLSClientConfig: config, DisableKeepAlives: true}
		defer transport.CloseIdleConnections()
		client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
		for i := 0; i < 2; i++ {
			resumed := false
			ctx := httptrace.WithClientTrace(context.Background(), &httptrace.ClientTrace{TLSHandshakeDone: func(state tls.ConnectionState, err error) { resumed = state.DidResume }})
			request, _ := http.NewRequestWithContext(ctx, "POST", f.server.URL+"/api/agent/identity/confirm", strings.NewReader("{}"))
			response, err := client.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, response.Body)
			response.Body.Close()
			if resumed || response.StatusCode != 200 {
				t.Fatal("TLS session resumed or request failed")
			}
		}
	})
	t.Run("certificate-revocation-disconnects-wss", func(t *testing.T) {
		n := f.node(t, true)
		conn := f.socket(t, n)
		if err := f.pk.RevokeCertificate(context.Background(), n.result.SerialNumber, "owner", "test", "", time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		mustDisconnect(t, conn)
		if status, _, err := f.request(t, f.config(n), "/api/agent/identity/confirm", "{}", nil); err == nil && status < 400 {
			t.Fatal("revoked certificate reconnected")
		}
	})
	t.Run("node-revocation-disconnects-wss", func(t *testing.T) {
		n := f.node(t, true)
		conn := f.socket(t, n)
		if err := f.pk.RevokeNodeIdentity(context.Background(), n.result.NodeUUID, "owner", "test", "", time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		mustDisconnect(t, conn)
		if f.s.AllowLegacy(context.Background(), n.result.NodeUUID) {
			t.Fatal("node revocation left legacy authentication usable")
		}
	})
	t.Run("node-freeze-disconnects-wss", func(t *testing.T) {
		n := f.node(t, true)
		conn := f.socket(t, n)
		if err := f.s.SetMode(context.Background(), n.result.NodeUUID, identity.ModeSuspended, "owner", "test", time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		mustDisconnect(t, conn)
	})

	t.Run("certificate-expiry-disconnects-wss", func(t *testing.T) {
		n := f.node(t, true)
		leaf, err := x509.ParseCertificate(n.pair.Certificate[0])
		if err != nil {
			t.Fatal(err)
		}
		template := *leaf
		template.NotBefore = time.Now().UTC().Add(-30 * time.Second)
		template.NotAfter = time.Now().UTC().Add(2 * time.Second)
		keyPEM, err := os.ReadFile(filepath.Join(f.caDir, "issuers", "test", "issuing.key"))
		if err != nil {
			t.Fatal(err)
		}
		signer, err := pki.ParseEd25519PrivateKeyPEM(keyPEM)
		if err != nil {
			t.Fatal(err)
		}
		der, err := x509.CreateCertificate(rand.Reader, &template, f.pk.Authority().IssuingCertificate(), leaf.PublicKey, signer)
		if err != nil {
			t.Fatal(err)
		}
		encoded := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
		short, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatal(err)
		}
		chain := append(encoded, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.pk.Authority().IssuingCertificate().Raw})...)
		if err = f.db.Model(&pki.NodeCertificate{}).Where("serial_number = ?", n.result.SerialNumber).Updates(map[string]any{"certificate_pem": string(encoded), "cert_fingerprint": pki.CertDERFingerprint(short), "not_before": short.NotBefore, "not_after": short.NotAfter}).Error; err != nil {
			t.Fatal(err)
		}
		n.pair, err = tls.X509KeyPair(chain, n.key)
		if err != nil {
			t.Fatal(err)
		}
		conn := f.socket(t, n)
		mustDisconnect(t, conn)
		if status, _, err := f.request(t, f.config(n), "/api/agent/identity/confirm", "{}", nil); err == nil && status < 400 {
			t.Fatal("expired certificate reconnected")
		}
	})
	t.Run("wrong-client-ca", func(t *testing.T) {
		root, err := pki.GenerateRootCA(pki.RootCAOptions{Now: time.Now().UTC()})
		if err != nil {
			t.Fatal(err)
		}
		pub, key, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		uri, err := pki.BuildNodeSPIFFEURI(pki.DefaultTrustDomain, node.result.NodeUUID)
		if err != nil {
			t.Fatal(err)
		}
		template := &x509.Certificate{SerialNumber: new(big.Int).Lsh(big.NewInt(1), 90), URIs: []*url.URL{uri}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, BasicConstraintsValid: true}
		der, err := x509.CreateCertificate(rand.Reader, template, root.Certificate, pub, root.PrivateKey)
		if err != nil {
			t.Fatal(err)
		}
		config := f.config(nil)
		config.Certificates = []tls.Certificate{{Certificate: [][]byte{der, root.Certificate.Raw}, PrivateKey: key}}
		if status, _, err := f.request(t, config, "/api/agent/identity/confirm", "{}", nil); err == nil && status < 400 {
			t.Fatal("untrusted client CA authenticated")
		}
	})
	t.Run("configuration-admin-and-pull", f.configurationAdminAndPull)
	t.Run("configuration-reviewed-publish", f.configurationReviewedHTTPBoundary)
	t.Run("protected-configuration-deployment", f.protectedConfigurationDeployment)
	t.Run("ca-revocation-disconnects-wss", func(t *testing.T) {
		n := f.node(t, true)
		conn := f.socket(t, n)
		if err := pki.RevokeIssuingSlot(f.caDir, "test", "test", time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		mustDisconnect(t, conn)
	})
}

type denyMachinePlugin struct{}

func (denyMachinePlugin) OnConnect(*connection.ConnInfo) (bool, string) {
	return true, "test plugin denies ordinary connections"
}
func (denyMachinePlugin) OnMessage(_ *connection.ConnInfo, kind int, data []byte) (int, []byte, bool) {
	return kind, data, false
}
func (denyMachinePlugin) OnSend(_ *connection.ConnInfo, kind int, data []byte) (int, []byte, bool) {
	return kind, data, false
}
func (denyMachinePlugin) OnClose(*connection.ConnInfo) {}
