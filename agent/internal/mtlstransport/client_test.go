package mtlstransport

import (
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
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/komari-monitor/komari-agent/internal/enrollment"
	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
)

func testRoot(t *testing.T, usage x509.ExtKeyUsage) (*x509.Certificate, ed25519.PrivateKey) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test only CA"}, IsCA: true, BasicConstraintsValid: true, MaxPathLen: 1, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(365 * 24 * time.Hour), KeyUsage: x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{usage}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return cert, key
}
func TestVerifiedTransportForHTTPAndWSS(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	root, rootKey := testRoot(t, x509.ExtKeyUsageClientAuth)
	issuerPub, issuerKey, _ := ed25519.GenerateKey(nil)
	issuerTemplate := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "test issuing"}, IsCA: true, BasicConstraintsValid: true, MaxPathLenZero: true, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(30 * 24 * time.Hour), KeyUsage: x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	issuerDER, err := x509.CreateCertificate(rand.Reader, issuerTemplate, root, issuerPub, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	issuer, err := x509.ParseCertificate(issuerDER)
	if err != nil {
		t.Fatal(err)
	}
	nodePub, nodeKey, _ := ed25519.GenerateKey(nil)
	uri, _ := url.Parse("spiffe://pierops.internal/node/550e8400-e29b-41d4-a716-446655440001")
	serial := new(big.Int).Lsh(big.NewInt(1), 90)
	leafTemplate := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "test node"}, URIs: []*url.URL{uri}, NotBefore: now.Add(-time.Minute), NotAfter: now.Add(72 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, BasicConstraintsValid: true}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTemplate, issuer, nodePub, issuerKey)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(leafDER)
	if err != nil {
		t.Fatal(err)
	}
	ticketPub, _, _ := ed25519.GenerateKey(nil)
	ticketEncoded, _ := v2.FormatPublicKey(ticketPub)
	issuerHash := sha256.Sum256(issuer.RawSubjectPublicKeyInfo)
	issuerID := hex.EncodeToString(issuerHash[:20])
	if len(issuer.SubjectKeyId) > 0 {
		issuerID = hex.EncodeToString(issuer.SubjectKeyId)
	}
	metadata := &enrollment.PersistedIdentity{NodeUUID: "550e8400-e29b-41d4-a716-446655440001", TrustDomain: "pierops.internal", SerialNumber: fmt.Sprintf("%032x", serial), IssuingCAID: issuerID, NotBefore: leaf.NotBefore, NotAfter: leaf.NotAfter, HubPublicKey: ticketEncoded, HubKeyID: v2.PublicKeyID(ticketPub)}
	pair := tls.Certificate{Certificate: [][]byte{leafDER, issuerDER}, PrivateKey: nodeKey, Leaf: leaf}
	clientRoots := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: root.Raw})
	if err := enrollment.ValidateIdentity(metadata, pair, clientRoots, now); err != nil {
		t.Fatal(err)
	}
	serverRoot, serverKey := testRoot(t, x509.ExtKeyUsageServerAuth)
	serverPub, serverLeafKey, _ := ed25519.GenerateKey(nil)
	serverTemplate := &x509.Certificate{SerialNumber: big.NewInt(3), Subject: pkix.Name{CommonName: "test Hub"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true}
	serverDER, err := x509.CreateCertificate(rand.Reader, serverTemplate, serverRoot, serverPub, serverKey)
	if err != nil {
		t.Fatal(err)
	}
	serverPair := tls.Certificate{Certificate: [][]byte{serverDER}, PrivateKey: serverLeafKey}
	roots := x509.NewCertPool()
	roots.AddCert(serverRoot)
	clientPool := x509.NewCertPool()
	clientPool.AddCert(root)
	var requests atomic.Int32
	var rejectConfirm atomic.Bool
	var dropRenewal atomic.Bool
	dropRenewal.Store(true)
	var renewalLock sync.Mutex
	var renewalRequest enrollment.RenewalRequest
	var renewalResult *enrollment.CertificateResult
	muxRenewal := func(w http.ResponseWriter, r *http.Request) {
		renewalLock.Lock()
		defer renewalLock.Unlock()
		var req enrollment.RenewalRequest
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			w.WriteHeader(400)
			return
		}
		if renewalResult == nil {
			renewalRequest = req
			block, _ := pem.Decode([]byte(req.CSRPEM))
			csr, e := x509.ParseCertificateRequest(block.Bytes)
			if e != nil || csr.CheckSignature() != nil {
				w.WriteHeader(400)
				return
			}
			template := *leafTemplate
			template.SerialNumber = new(big.Int).Add(serial, big.NewInt(1))
			template.URIs = csr.URIs
			der, e := x509.CreateCertificate(rand.Reader, &template, issuer, csr.PublicKey, issuerKey)
			if e != nil {
				t.Error(e)
				w.WriteHeader(500)
				return
			}
			leafPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
			renewalResult = &enrollment.CertificateResult{GrantID: "renewal:" + req.RequestID, NodeUUID: metadata.NodeUUID, TrustDomain: metadata.TrustDomain, SerialNumber: fmt.Sprintf("%032x", template.SerialNumber), IssuingCAID: issuerID, NotBefore: template.NotBefore, NotAfter: template.NotAfter, CertificatePEM: leafPEM, ChainPEM: leafPEM + string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: issuerDER})), HubPublicKey: metadata.HubPublicKey, HubKeyID: metadata.HubKeyID}
		} else if req != renewalRequest {
			t.Error("restart changed renewal request or CSR")
			w.WriteHeader(409)
			return
		}
		if dropRenewal.Swap(false) {
			w.WriteHeader(502)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": renewalResult})
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/agent/identity/confirm", func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if rejectConfirm.Load() {
			w.WriteHeader(503)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]string{"node_uuid": metadata.NodeUUID, "serial_number": fmt.Sprintf("%032x", r.TLS.PeerCertificates[0].SerialNumber), "auth_mode": "mtls_only"}})
	})
	mux.HandleFunc("/api/agent/identity/renew", muxRenewal)
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		kind, data, err := conn.ReadMessage()
		if err == nil {
			_ = conn.WriteMessage(kind, data)
		}
	})
	mux.HandleFunc("/hold", func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_, _, _ = conn.ReadMessage()
	})
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "https://untrusted.example.invalid/steal")
		w.WriteHeader(307)
	})
	server := httptest.NewUnstartedServer(mux)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{serverPair}, MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: clientPool, SessionTicketsDisabled: true}
	server.StartTLS()
	defer server.Close()
	dial := (&net.Dialer{Timeout: 3 * time.Second}).DialContext
	client := newClient(server.URL, "", roots, metadata, pair, clientRoots, dial)
	defer client.Close()
	if err = client.Confirm(context.Background()); err != nil {
		t.Fatal(err)
	}
	conn, _, err := client.WebSocketDialer(false).Dial("wss"+strings.TrimPrefix(server.URL, "https")+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = conn.WriteMessage(websocket.TextMessage, []byte("verified")); err != nil {
		t.Fatal(err)
	}
	_, message, err := conn.ReadMessage()
	conn.Close()
	if err != nil || string(message) != "verified" {
		t.Fatal("verified WSS failed")
	}
	if plain, _, err := client.WebSocketDialer(false).Dial("ws"+strings.TrimPrefix(server.URL, "https")+"/ws", nil); err == nil {
		plain.Close()
		t.Fatal("plaintext WebSocket accepted")
	}
	request, _ := http.NewRequest("POST", server.URL+"/redirect", strings.NewReader("test-only-body"))
	response, err := client.HTTPClient(3 * time.Second).Do(request)
	if err != nil || response.StatusCode != 307 {
		t.Fatal("redirect policy changed")
	}
	response.Body.Close()
	var stolen atomic.Int32
	other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { stolen.Add(1) }))
	defer other.Close()
	request, _ = http.NewRequest("POST", other.URL, strings.NewReader("test-only-body"))
	if _, err = client.HTTPClient(time.Second).Do(request); err == nil || stolen.Load() != 0 {
		t.Fatal("request escaped configured Hub")
	}
	request, _ = http.NewRequest("POST", server.URL+"/api/agent/identity/confirm?token=test-only", strings.NewReader("{}"))
	if _, err = client.HTTPClient(time.Second).Do(request); err == nil {
		t.Fatal("legacy token used in mTLS mode")
	}
	ordinary := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("ordinary HTTPS endpoint received a machine HTTP request")
	}))
	ordinary.TLS = &tls.Config{Certificates: []tls.Certificate{serverPair}, MinVersion: tls.VersionTLS13}
	ordinary.StartTLS()
	defer ordinary.Close()
	withoutMTLS := newClient(ordinary.URL, "", roots, metadata, pair, clientRoots, dial)
	defer withoutMTLS.Close()
	if err := withoutMTLS.Confirm(context.Background()); err == nil {
		t.Fatal("ordinary HTTPS endpoint accepted as mutual TLS Hub")
	}
	wrongCA := newClient(server.URL, "", x509.NewCertPool(), metadata, pair, clientRoots, dial)
	defer wrongCA.Close()
	if err := wrongCA.Confirm(context.Background()); err == nil {
		t.Fatal("wrong Server CA accepted")
	}
	expiredPair := pair
	expiredLeaf := *pair.Leaf
	expiredLeaf.NotAfter = now.Add(-time.Second)
	expiredPair.Leaf = &expiredLeaf
	expired := newClient(server.URL, "", roots, metadata, expiredPair, clientRoots, dial)
	defer expired.Close()
	if err := expired.Confirm(context.Background()); err == nil {
		t.Fatal("expired identity used for transport")
	}

	t.Run("Agent-closes-existing-WSS-at-certificate-expiry", func(t *testing.T) {
		template := *leafTemplate
		template.NotAfter = time.Now().UTC().Truncate(time.Second).Add(2 * time.Second)
		der, e := x509.CreateCertificate(rand.Reader, &template, issuer, nodePub, issuerKey)
		if e != nil {
			t.Fatal(e)
		}
		shortLeaf, e := x509.ParseCertificate(der)
		if e != nil {
			t.Fatal(e)
		}
		shortMeta := *metadata
		shortMeta.NotAfter = shortLeaf.NotAfter
		shortPair := tls.Certificate{Certificate: [][]byte{der, issuerDER}, PrivateKey: nodeKey, Leaf: shortLeaf}
		short := newClient(server.URL, "", roots, &shortMeta, shortPair, clientRoots, dial)
		defer short.Close()
		ws, _, e := short.WebSocketDialer(false).Dial("wss"+strings.TrimPrefix(server.URL, "https")+"/hold", nil)
		if e != nil {
			t.Fatal(e)
		}
		defer ws.Close()
		_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, _, e = ws.ReadMessage(); e == nil {
			t.Fatal("expired Agent WSS remained open")
		}
		if time.Now().Before(shortLeaf.NotAfter) {
			t.Fatal("Agent WSS closed before certificate deadline")
		}
		_ = ws.Close() // wait for concurrent timer cleanup before inspecting the map
		short.mu.RLock()
		remaining := len(short.connections)
		short.mu.RUnlock()
		if remaining != 0 {
			t.Fatal("expired connection still tracked")
		}
		if e = short.Confirm(context.Background()); e == nil {
			t.Fatal("expired identity reused over HTTP")
		}
	})
	if requests.Load() != 1 {
		t.Fatal("rejected requests reached Hub confirmation handler")
	}
	t.Run("rotation-response-loss-and-Agent-restart", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "identity")
		persistTransportFixture(t, dir, metadata, pair, clientRoots)
		active := newClient(server.URL, dir, roots, metadata, pair, clientRoots, dial)
		defer active.Close()
		if active.Renew(context.Background()) == nil {
			t.Fatal("lost renewal response treated as success")
		}
		if active.Metadata().SerialNumber != metadata.SerialNumber {
			t.Fatal("lost response activated unknown certificate")
		}
		active.Close()
		active, e := New(Options{Endpoint: server.URL, StateDir: dir, DialContext: dial, ServerCA: writeServerRoot(t, serverRoot)})
		if e != nil {
			t.Fatal(e)
		}
		defer active.Close()
		rejectConfirm.Store(true)
		if active.Renew(context.Background()) == nil {
			t.Fatal("unconfirmed new connection activated")
		}
		if active.Metadata().SerialNumber != metadata.SerialNumber {
			t.Fatal("confirmation failure changed active identity")
		}
		active.Close()
		active, e = New(Options{Endpoint: server.URL, StateDir: dir, DialContext: dial, ServerCA: writeServerRoot(t, serverRoot)})
		if e != nil {
			t.Fatal(e)
		}
		defer active.Close()
		rejectConfirm.Store(false)
		if e = active.ResumeRotation(context.Background()); e != nil {
			t.Fatal(e)
		}
		if e = active.Confirm(context.Background()); e != nil {
			t.Fatal(e)
		}
		stored, pair, roots, e := enrollment.LoadIdentity(dir)
		if e != nil || stored.SerialNumber == metadata.SerialNumber || pair.PrivateKey.(ed25519.PrivateKey).Equal(nodeKey) {
			t.Fatal("rotation failed to persist a new key/certificate", e)
		}
		if e = enrollment.ValidateIdentity(stored, pair, roots, time.Now().UTC()); e != nil {
			t.Fatal(e)
		}
	})

}

func TestServerCAFileBoundary(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ca.crt")
	if err := os.WriteFile(path, []byte("public test certificate"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := readServerCA(path); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(dir, "alias")
	if err := os.Symlink(path, alias); err != nil {
		t.Fatal(err)
	}
	if _, err := readServerCA(alias); err == nil {
		t.Fatal("Server CA symlink accepted")
	}
	if err := os.Chmod(path, 0666); err != nil {
		t.Fatal(err)
	}
	if _, err := readServerCA(path); err == nil {
		t.Fatal("world-writable Server CA trusted")
	}
}

func writeServerRoot(t *testing.T, root *x509.Certificate) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "server-ca.crt")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: root.Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

// Writes the public documented generation layout solely for dynamic test keys.
func persistTransportFixture(t *testing.T, dir string, meta *enrollment.PersistedIdentity, pair tls.Certificate, roots []byte) {
	t.Helper()
	id := "0123456789abcdef0123456789abcdef"
	path := filepath.Join(dir, "generations", id)
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	key, _ := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	rawMeta, _ := json.Marshal(meta)
	leaf := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]})
	chain := append(append([]byte(nil), leaf...), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[1]})...)
	files := map[string][]byte{"node.key": pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}), "certificate.crt": leaf, "chain.crt": chain, "client-ca-roots.crt": roots, "identity.json": rawMeta}
	hashes := map[string]string{}
	for name, raw := range files {
		sum := sha256.Sum256(raw)
		hashes[name] = hex.EncodeToString(sum[:])
		if err := os.WriteFile(filepath.Join(path, name), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	manifest, _ := json.Marshal(map[string]any{"version": 1, "sha256": hashes})
	if err := os.WriteFile(filepath.Join(path, "generation.json"), manifest, 0600); err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string]string{"active_generation": id + "\n", "identity-layout-v1": "1\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
	}
}
