package enrollment

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAgentEnrollmentVerifiedHTTPSBreakpointRecoveryAndKeyMismatch(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)

	// Build minimal test CA (Root -> Issuing) in test memory.
	rootPub, rootPriv, _ := ed25519.GenerateKey(rand.Reader)
	rootTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Agent Test Root CA"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            1,
	}
	rootDER, _ := x509.CreateCertificate(rand.Reader, rootTmpl, rootTmpl, rootPub, rootPriv)
	rootCert, _ := x509.ParseCertificate(rootDER)

	issPub, issPriv, _ := ed25519.GenerateKey(rand.Reader)
	issTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(2),
		Subject:               pkix.Name{CommonName: "Agent Test Issuing CA"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            0,
		MaxPathLenZero:        true,
	}
	issDER, _ := x509.CreateCertificate(rand.Reader, issTmpl, rootCert, issPub, rootPriv)
	issCert, _ := x509.ParseCertificate(issDER)
	rootPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rootDER}))
	hubKey, _ := v2.FormatPublicKey(rootPub)
	hubKeyID := v2.PublicKeyID(rootPub)
	issuerIDHash := sha256.Sum256(issCert.RawSubjectPublicKeyInfo)
	issuerID := hex.EncodeToString(issuerIDHash[:20])
	if len(issCert.SubjectKeyId) > 0 {
		issuerID = hex.EncodeToString(issCert.SubjectKeyId)
	}
	serial := new(big.Int).Add(new(big.Int).Lsh(big.NewInt(1), 80), big.NewInt(100))
	serialHex := fmt.Sprintf("%032x", serial)
	issPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: issDER})

	const (
		testGrantID = "grant-agent-test-01"
		testUUID    = "550e8400-e29b-41d4-a716-446655440099"
		testDomain  = "pierops.internal"
		testToken   = "pierops_enroll_v1_testTokenSecretValue"
		testNonce   = "00112233445566778899aabbccddeeff"
	)

	var dropRedeemOnce atomic.Bool
	dropRedeemOnce.Store(true)
	var returnWrongKey atomic.Bool
	var issuedLeafPEM string
	var issuedReqID string
	var issuedPub ed25519.PublicKey

	mux := http.NewServeMux()
	mux.HandleFunc("/api/enrollment/v1/bootstrap", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "success",
			"data": bootstrapResponse{
				ClientCARootsPEM: rootPEM,
				GrantID:          testGrantID,
				NodeUUID:         testUUID,
				TrustDomain:      testDomain,
				NodeName:         "agent-test-01",
				ExpiresAt:        now.Add(15 * time.Minute),
			},
		})
	})
	mux.HandleFunc("/api/enrollment/v1/redeem", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Token     string `json:"token"`
			RequestID string `json:"request_id"`
			CSRPEM    string `json:"csr_pem"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		blk, _ := pem.Decode([]byte(req.CSRPEM))
		csr, _ := x509.ParseCertificateRequest(blk.Bytes)
		if issuedReqID != "" && !returnWrongKey.Load() {
			if issuedReqID != req.RequestID || !issuedPub.Equal(csr.PublicKey.(ed25519.PublicKey)) {
				t.Error("retry replaced request or key")
			}
			w.WriteHeader(http.StatusConflict)
			return
		}
		issuedReqID = req.RequestID
		issuedPub = csr.PublicKey.(ed25519.PublicKey)

		signPub := issuedPub
		if returnWrongKey.Load() {
			signPub, _, _ = ed25519.GenerateKey(rand.Reader)
		}
		leafTmpl := &x509.Certificate{
			SerialNumber:          serial,
			Subject:               pkix.Name{CommonName: testUUID},
			URIs:                  csr.URIs,
			NotBefore:             now.Add(-time.Minute),
			NotAfter:              now.Add(72 * time.Hour),
			KeyUsage:              x509.KeyUsageDigitalSignature,
			ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
			BasicConstraintsValid: true,
		}
		leafDER, _ := x509.CreateCertificate(rand.Reader, leafTmpl, issCert, signPub, issPriv)
		issuedLeafPEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER}))

		if dropRedeemOnce.Swap(false) {
			// Simulate Hub committed transaction, but HTTP response lost in transit!
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"status":"error","message":"simulated response drop"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "success",
			"data": enrollResponse{
				GrantID:        testGrantID,
				NodeUUID:       testUUID,
				TrustDomain:    testDomain,
				NodeName:       "agent-test-01",
				SerialNumber:   serialHex,
				IssuingCAID:    issuerID,
				NotBefore:      leafTmpl.NotBefore,
				NotAfter:       leafTmpl.NotAfter,
				HubPublicKey:   hubKey,
				HubKeyID:       hubKeyID,
				CertificatePEM: issuedLeafPEM,
				ChainPEM:       issuedLeafPEM + string(issPEM),
			},
		})
	})
	mux.HandleFunc("/api/enrollment/v1/recover/challenge", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "success",
			"data": challengeResponse{
				ChallengeID: "rch-001",
				GrantID:     testGrantID,
				RequestID:   issuedReqID,
				Nonce:       testNonce,
				ExpiresAt:   now.Add(time.Minute),
			},
		})
	})
	mux.HandleFunc("/api/enrollment/v1/recover/complete", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Signature string `json:"signature"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		sig, _ := base64.StdEncoding.DecodeString(req.Signature)
		payload := []byte(recoverySignDomain + "rch-001\x00" + testGrantID + "\x00" + issuedReqID + "\x00" + testNonce)
		if !ed25519.Verify(issuedPub, payload, sig) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "success",
			"data": enrollResponse{
				GrantID:        testGrantID,
				NodeUUID:       testUUID,
				TrustDomain:    testDomain,
				NodeName:       "agent-test-01",
				SerialNumber:   serialHex,
				IssuingCAID:    issuerID,
				NotBefore:      now.Add(-time.Minute),
				NotAfter:       now.Add(72 * time.Hour),
				CertificatePEM: issuedLeafPEM,
				ChainPEM:       issuedLeafPEM + string(issPEM),
				HubPublicKey:   hubKey,
				HubKeyID:       hubKeyID,
			},
		})
	})

	ts := httptest.NewTLSServer(mux)
	defer ts.Close()

	caPath := filepath.Join(t.TempDir(), "hub-ca.crt")
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ts.Certificate().Raw})
	if err := os.WriteFile(caPath, caPEM, 0o644); err != nil {
		t.Fatal(err)
	}

	stateDir := filepath.Join(t.TempDir(), "identity")

	// 1. Wrong HTTPS CA / untrusted server cert MUST fail closed!
	if _, err := Enroll(context.Background(), Options{
		Endpoint: ts.URL,
		Token:    testToken,
		StateDir: stateDir,
	}); err == nil {
		t.Fatal("expected untrusted HTTPS server certificate rejected")
	}

	// 2. First attempt drops HTTP response after Hub commits; pending_enrollment.json remains on disk!
	if _, err := Enroll(context.Background(), Options{
		Endpoint: ts.URL,
		Token:    testToken,
		StateDir: stateDir,
		CACert:   caPath,
	}); err == nil {
		t.Fatal("expected error on simulated dropped redeem response")
	}
	pendingRaw, err := os.ReadFile(filepath.Join(stateDir, "pending_enrollment.json"))
	if err != nil {
		t.Fatalf("expected pending_enrollment.json checkpoint on disk, got %v", err)
	}
	if strings.Contains(string(pendingRaw), testToken) {
		t.Fatal("raw enrollment token must never be written to pending_enrollment.json")
	}

	// 3. Re-running Enroll automatically resumes via recovery challenge and persists 0600 node.key + identity.json!
	id, err := Enroll(context.Background(), Options{
		Endpoint: ts.URL,
		Token:    testToken,
		StateDir: stateDir,
		CACert:   caPath,
	})
	if err != nil {
		t.Fatalf("breakpoint recovery Enroll failed: %v", err)
	}
	if id.NodeUUID != testUUID || id.SerialNumber != serialHex {
		t.Fatalf("unexpected persisted identity: %+v", id)
	}
	pointer, err := os.ReadFile(filepath.Join(stateDir, "active_generation"))
	if err != nil {
		t.Fatal(err)
	}
	keyStat, err := os.Stat(filepath.Join(stateDir, "generations", strings.TrimSpace(string(pointer)), "node.key"))
	if err != nil || keyStat.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 node.key, got err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "pending_enrollment.json")); !os.IsNotExist(err) {
		t.Fatal("pending_enrollment.json should be cleaned up after successful recovery")
	}

	// Immutable generation and key-pair are readable together; enrollment cannot
	// overwrite a successfully activated identity, even with another grant.
	stored, pair, roots, err := LoadIdentity(stateDir)
	if err != nil || stored.NodeUUID != id.NodeUUID || pair.Leaf == nil || string(roots) != rootPEM {
		t.Fatalf("invalid activated generation: %v", err)
	}
	if _, err := Enroll(context.Background(), Options{Endpoint: ts.URL, Token: "different-grant", StateDir: stateDir, CACert: caPath}); err == nil {
		t.Fatal("enrolled identity overwritten")
	}
	good := &enrollResponse{GrantID: testGrantID, NodeUUID: testUUID, TrustDomain: testDomain, NodeName: "agent-test-01", SerialNumber: serialHex, IssuingCAID: issuerID, NotBefore: now.Add(-time.Minute), NotAfter: now.Add(72 * time.Hour), CertificatePEM: issuedLeafPEM, ChainPEM: issuedLeafPEM + string(issPEM), HubPublicKey: hubKey, HubKeyID: hubKeyID}
	priv := pair.PrivateKey.(ed25519.PrivateKey)
	csr, err := createNodeCSRPEM(priv, testUUID, testDomain)
	if err != nil {
		t.Fatal(err)
	}
	pin := &pendingState{GrantID: testGrantID, NodeUUID: testUUID, TrustDomain: testDomain, CSRPEM: string(csr), ClientCARootsPEM: rootPEM}
	if err := verifyIssuedCertificate(good, pin, priv.Public().(ed25519.PublicKey), now); err != nil {
		t.Fatal(err)
	}
	t.Run("renewal-generation-recovery", func(t *testing.T) { testRotationRecovery(t, id, good, pin, priv, issCert, issPriv, now) })
	for _, field := range []string{"uuid", "domain", "grant", "serial", "issuer", "time", "ticket-id", "ticket-key", "roots", "csr"} {
		t.Run(field, func(t *testing.T) {
			bad := *good
			p := *pin
			switch field {
			case "uuid":
				bad.NodeUUID = "other"
			case "domain":
				bad.TrustDomain = "other"
			case "grant":
				bad.GrantID = "other"
			case "serial":
				bad.SerialNumber = "001"
			case "issuer":
				bad.IssuingCAID = "other"
			case "time":
				bad.NotAfter = bad.NotAfter.Add(time.Hour)
			case "ticket-id":
				bad.HubKeyID = "other"
			case "ticket-key":
				bad.HubPublicKey = "ed25519:invalid"
			case "roots":
				p.ClientCARootsPEM = string(caPEM)
			case "csr":
				p.CSRPEM = "corrupt"
			}
			if verifyIssuedCertificate(&bad, &p, priv.Public().(ed25519.PublicKey), now) == nil {
				t.Fatal("invalid binding accepted")
			}
		})
	}
	for _, stage := range []string{"created", "node.key", "certificate.crt", "chain.crt", "client-ca-roots.crt", "identity.json", "before-pointer", "after-pointer"} {
		t.Run("fault-"+stage, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "identity")
			store, e := openIdentityStore(dir)
			if e != nil {
				t.Fatal(e)
			}
			defer store.close()
			injected := errors.New("injected interruption")
			store.hook = func(name string) error {
				if name == stage {
					return injected
				}
				return nil
			}
			if err := store.activate(good, pin, priv, id); !errors.Is(err, injected) {
				t.Fatalf("fault not reached: %v", err)
			}
			pointer, e := store.read("active_generation")
			if stage == "after-pointer" {
				if e != nil {
					t.Fatal(e)
				}
				if _, _, _, e = store.loadGeneration(strings.TrimSpace(string(pointer))); e != nil {
					t.Fatal(e)
				}
			} else {
				if !errors.Is(e, os.ErrNotExist) {
					t.Fatal("partial identity activated")
				}
				store.hook = nil
				if e = store.activate(good, pin, priv, id); e != nil {
					t.Fatal(e)
				}
			}
		})
	}
	// Resume before any Redeem reached the Hub. Persist exactly the original
	// request/key/CSR and verify the next run does not regenerate them.
	for _, phase := range []string{"prepared", "redeem_unknown"} {
		t.Run("resume-"+phase, func(t *testing.T) {
			issuedReqID = ""
			issuedPub = nil
			dropRedeemOnce.Store(false)
			dir := filepath.Join(t.TempDir(), "resume")
			store, e := openIdentityStore(dir)
			if e != nil {
				t.Fatal(e)
			}
			key, e := store.key()
			if e != nil {
				t.Fatal(e)
			}
			csr, e := createNodeCSRPEM(key, testUUID, testDomain)
			if e != nil {
				t.Fatal(e)
			}
			digest := sha256.Sum256([]byte(testToken))
			p := pendingState{Version: 1, Phase: phase, TokenDigest: hex.EncodeToString(digest[:]), Endpoint: ts.URL, RequestID: "original-request-001", GrantID: testGrantID, NodeUUID: testUUID, TrustDomain: testDomain, CSRPEM: string(csr), ClientCARootsPEM: rootPEM}
			raw, _ := json.Marshal(p)
			if e = store.write("pending_enrollment.json", raw); e != nil {
				t.Fatal(e)
			}
			store.close()
			if _, e = Enroll(context.Background(), Options{Endpoint: ts.URL, Token: testToken, StateDir: dir, CACert: caPath}); e != nil {
				t.Fatal(e)
			}
			if issuedReqID != p.RequestID || !issuedPub.Equal(key.Public()) {
				t.Fatal("resume changed original request identity")
			}
		})
	}

	t.Run("received-response-resumes-without-Hub", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "cached")
		store, e := openIdentityStore(dir)
		if e != nil {
			t.Fatal(e)
		}
		der, e := x509.MarshalPKCS8PrivateKey(priv)
		if e != nil {
			t.Fatal(e)
		}
		if e = store.write("node.key", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})); e != nil {
			t.Fatal(e)
		}
		digest := sha256.Sum256([]byte(testToken))
		p := *pin
		p.Version = 1
		p.Phase = "response_received"
		p.Response = good
		p.Endpoint = ts.URL
		p.RequestID = "cached-request-001"
		p.TokenDigest = hex.EncodeToString(digest[:])
		raw, _ := json.Marshal(p)
		if e = store.write("pending_enrollment.json", raw); e != nil {
			t.Fatal(e)
		}
		store.close()
		before := issuedReqID
		cancelled, cancel := context.WithCancel(context.Background())
		cancel()
		if _, e = Enroll(cancelled, Options{Endpoint: ts.URL, Token: testToken, StateDir: dir, CACert: caPath}); e != nil {
			t.Fatal(e)
		}
		if issuedReqID != before {
			t.Fatal("cached response unexpectedly contacted Hub")
		}
	})
	// 4. Returned certificate with mismatched public key MUST be rejected!
	returnWrongKey.Store(true)
	mismatchDir := filepath.Join(t.TempDir(), "mismatch")
	if _, err := Enroll(context.Background(), Options{
		Endpoint: ts.URL,
		Token:    testToken,
		StateDir: mismatchDir,
		CACert:   caPath,
	}); err == nil || !strings.Contains(err.Error(), "does not match local node private key") {
		t.Fatalf("expected local key mismatch rejection, got %v", err)
	}
}
