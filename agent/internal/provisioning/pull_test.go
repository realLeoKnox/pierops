//go:build unix

package provisioning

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
	"github.com/komari-monitor/komari-agent/internal/enrollment"
	"github.com/komari-monitor/komari-agent/internal/mtlstransport"
	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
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
func TestPullUsesRealMTLSAndPersistsOnlyVerifiedCandidate(t *testing.T) {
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
	uri, _ := url.Parse("spiffe://pierops.internal/node/11111111-1111-4111-8111-111111111111")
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
	metadata := &enrollment.PersistedIdentity{NodeUUID: "11111111-1111-4111-8111-111111111111", TrustDomain: "pierops.internal", SerialNumber: fmt.Sprintf("%032x", serial), IssuingCAID: issuerID, NotBefore: leaf.NotBefore, NotAfter: leaf.NotAfter, HubPublicKey: ticketEncoded, HubKeyID: v2.PublicKeyID(ticketPub)}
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
	clientPool := x509.NewCertPool()
	clientPool.AddCert(root)

	var mode atomic.Int32
	var ackCalls atomic.Int32
	var failAckOnce atomic.Bool
	configKey := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{51}, 32))
	raw := receiverConfig(t, configKey, 0, now)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/agent/identity/confirm" {
			json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]any{"node_uuid": receiverNode, "serial_number": metadata.SerialNumber, "auth_mode": "mtls_only"}})
			return
		}

		if r.URL.Path == "/api/agent/config/ack" {
			ackCalls.Add(1)
			if failAckOnce.Swap(false) {
				w.WriteHeader(503)
				return
			}
			if r.Method != "POST" || r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "" || r.Header.Get("Content-Type") != "application/json" {
				t.Error("unexpected ACK transport")
				w.WriteHeader(400)
				return
			}
			ack, err := v2.DecodeConfigAck(r.Body)
			if err != nil || ack.Revision != 3 {
				t.Error("ACK not from durable snapshot")
				w.WriteHeader(400)
				return
			}
			receipt := v2.ConfigReceipt{Version: 1, NodeUUID: receiverNode, Mode: ack.Mode, Revision: ack.Revision, Digest: ack.Digest, ReceivedAt: now.Unix(), PublicationAuditID: 11, AuditID: 12}
			switch mode.Load() {
			case 1:
				w.Header().Set("Location", "https://untrusted.example.invalid/steal")
				w.WriteHeader(307)
				return
			case 2:
				w.WriteHeader(503)
				return
			case 3:
				w.Write(bytes.Repeat([]byte{'x'}, v2.MaxConfigAckBytes+1))
				return
			case 4:
				receipt.Digest = strings.Repeat("a", 64)
			case 5:
				receipt.NodeUUID = "22222222-2222-4222-8222-222222222222"
			case 6:
				receipt.Mode = "applied"
			}
			b, _ := json.Marshal(receipt)
			w.Write(b)
			return
		}
		if (r.URL.Path != "/api/agent/config" && r.URL.Path != "/api/agent/config/sync") || r.URL.RawQuery != "" || r.Method != "GET" || r.Header.Get("Authorization") != "" || r.ContentLength != 0 || r.TLS == nil || len(r.TLS.VerifiedChains) == 0 {
			t.Error("unexpected pull identity/request")
			w.WriteHeader(400)
			return
		}

		if r.URL.Path == "/api/agent/config/sync" && mode.Load() == 7 {
			w.WriteHeader(409)
			return
		}
		if r.URL.Path == "/api/agent/config/sync" && mode.Load() == 0 {
			base, err := strconv.ParseUint(r.Header.Get("X-PierOps-Config-Revision"), 10, 64)
			if err != nil || base > 3 {
				t.Error("wrong sync header")
				w.WriteHeader(400)
				return
			}
			batch := v2.ConfigSync{Version: 1, NodeUUID: receiverNode, BaseRevision: base, HeadRevision: 3, Configs: []v2.SignedConfig{}}
			first := base
			if first == 0 {
				first = 1
			}
			for revision := first; revision <= 3; revision++ {
				b := receiverConfig(t, configKey, revision-1, now)
				e, _ := v2.DecodeSignedConfig(bytes.NewReader(b))
				batch.Configs = append(batch.Configs, e)
			}
			encoded, _ := json.Marshal(batch)
			w.Write(encoded)
			return
		}
		switch mode.Load() {
		case 1:
			w.Header().Set("Location", "https://untrusted.example.invalid/config")
			w.WriteHeader(307)
		case 2:
			w.WriteHeader(503)
		case 3:
			w.Write(bytes.Repeat([]byte{'x'}, v2.MaxSignedConfigBytes+1))
		default:
			w.Write(raw)
		}
	})
	server := httptest.NewUnstartedServer(handler)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{serverPair}, MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: clientPool, SessionTicketsDisabled: true}
	server.StartTLS()
	defer server.Close()
	identityDir := t.TempDir()
	os.Chmod(identityDir, 0700)
	persistTransportFixture(t, identityDir, metadata, pair, clientRoots)
	caPath := filepath.Join(t.TempDir(), "server-ca.crt")
	if err := os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: serverRoot.Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	client, err := mtlstransport.New(mtlstransport.Options{Endpoint: server.URL, StateDir: identityDir, ServerCA: caPath})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	dir := t.TempDir()
	os.Chmod(dir, 0700)
	v, _ := NewVerifier(configKey.Public().(ed25519.PublicKey))
	receiver, err := InitializeReceiver(dir, receiverNode, v, now)
	if err != nil {
		t.Fatal(err)
	}
	defer receiver.Close()
	for _, m := range []int32{1, 2, 3} {
		mode.Store(m)
		if _, err := receiver.Pull(context.Background(), client, nil, nil); err == nil {
			t.Fatalf("mode %d accepted", m)
		}
		if _, err := receiver.PullSync(context.Background(), client, nil, nil); err == nil {
			t.Fatalf("sync mode %d accepted", m)
		}

	}
	if _, err := receiver.Pull(context.Background(), nil, nil, nil); err == nil {
		t.Fatal("missing transport accepted")
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := receiver.Pull(cancelled, client, nil, nil); err == nil {
		t.Fatal("cancelled pull accepted")
	}
	mode.Store(0)
	preview, err := receiver.Pull(context.Background(), client, nil, []string{"file.write"})
	if err != nil || preview.Revision != 1 || preview.ApplySupported || len(preview.EffectiveCapabilities) != 0 {
		t.Fatalf("pull candidate: %+v %v", preview, err)
	}
	if _, err := receiver.Pull(context.Background(), client, nil, nil); err == nil {
		t.Fatal("network replay accepted")
	}
	for i := 0; i < 2; i++ {
		p, err := receiver.PullSync(context.Background(), client, nil, []string{"file.write"})
		if err != nil || p.Revision != 3 || p.ApplySupported {
			t.Fatal("real mTLS sync recovery/retry failed", p, err)
		}
	}
	status, err := receiver.Status()
	if err != nil || status.Revision != 3 || status.Digest == "" {
		t.Fatal("durable sync status", status, err)
	}

	before, _ := receiver.Status()
	for _, failure := range []int32{1, 2, 3, 4, 5, 6} {
		mode.Store(failure)
		if _, err := receiver.ReportCandidate(context.Background(), client); err == nil {
			t.Fatal("invalid ACK response accepted", failure)
		}
		after, _ := receiver.Status()
		if after != before {
			t.Fatal("failed report altered local acceptance")
		}
	}
	mode.Store(0)
	first, err := receiver.ReportCandidate(context.Background(), client)
	if err != nil {
		t.Fatal(err)
	}
	again, err := receiver.ReportCandidate(context.Background(), client)
	if err != nil || again != first {
		t.Fatal("report retry failed", again, err)
	}
	mode.Store(7)
	if _, err := receiver.PullSync(context.Background(), client, nil, nil); err != ErrHistoryRecoveryRequired {
		t.Fatal("history gap not classified", err)
	}
	recovery, err := receiver.ActivitySnapshot(v2.EffectiveMonitoring{ReportSeconds: 7, BasicMinutes: 3}, nil, nil, time.Now().UTC())
	if err != nil || recovery.ApplyStatus != "recovery_required" || recovery.FailureCode != "history_recovery_required" || recovery.AcceptedRevision != 3 {
		t.Fatal("history recovery status", recovery, err)
	}
	mode.Store(0)
	if _, err := receiver.PullSync(context.Background(), client, nil, nil); err != nil {
		t.Fatal(err)
	}
	recovered, err := receiver.ActivitySnapshot(v2.EffectiveMonitoring{ReportSeconds: 7, BasicMinutes: 3}, nil, nil, time.Now().UTC())
	if err != nil || recovered.ApplyStatus != "accepted_not_applied" {
		t.Fatal("verified anchor did not clear transient history gap", recovered, err)
	}
	ackCalls.Store(0)
	failAckOnce.Store(true)
	ctx, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	pulls := 0
	receiver.RunSync(ctx, client, 20*time.Millisecond, func() ([]string, []string) { return nil, []string{"file.write"} }, func() {
		pulls++
		if pulls == 4 {
			stop()
		}
	}, nil)
	if pulls != 4 || ackCalls.Load() != 2 {
		t.Fatalf("candidate ACK retry/cache: pulls=%d acknowledgements=%d", pulls, ackCalls.Load())
	}
	if status, e := receiver.Status(); e != nil || status.Revision != 3 {
		t.Fatal("sync cancellation lost candidate")
	}
	receiver.Close()
	if _, err := receiver.ReportCandidate(context.Background(), client); err == nil {
		t.Fatal("closed receiver reported")
	}

}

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
