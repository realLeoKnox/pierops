package enrollment

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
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
	now := time.Now().UTC()

	// Build minimal test CA (Root -> Issuing) in test memory.
	rootPub, rootPriv, _ := ed25519.GenerateKey(rand.Reader)
	rootTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Agent Test Root CA"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(24 * time.Hour),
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
		NotAfter:              now.Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            0,
		MaxPathLenZero:        true,
	}
	issDER, _ := x509.CreateCertificate(rand.Reader, issTmpl, rootCert, issPub, rootPriv)
	issCert, _ := x509.ParseCertificate(issDER)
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
				GrantID:     testGrantID,
				NodeUUID:    testUUID,
				TrustDomain: testDomain,
				NodeName:    "agent-test-01",
				ExpiresAt:   now.Add(15 * time.Minute),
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
		issuedReqID = req.RequestID
		issuedPub = csr.PublicKey.(ed25519.PublicKey)

		signPub := issuedPub
		if returnWrongKey.Load() {
			signPub, _, _ = ed25519.GenerateKey(rand.Reader)
		}
		leafTmpl := &x509.Certificate{
			SerialNumber:          big.NewInt(100),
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
				SerialNumber:   "00000064",
				IssuingCAID:    "test-iss",
				NotBefore:      leafTmpl.NotBefore,
				NotAfter:       leafTmpl.NotAfter,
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
				SerialNumber:   "00000064",
				IssuingCAID:    "test-iss",
				NotBefore:      now.Add(-time.Minute),
				NotAfter:       now.Add(72 * time.Hour),
				CertificatePEM: issuedLeafPEM,
				ChainPEM:       issuedLeafPEM + string(issPEM),
				HubPublicKey:   "ed25519:hubPub",
				HubKeyID:       "0123456789abcdef",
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
	if id.NodeUUID != testUUID || id.SerialNumber != "00000064" {
		t.Fatalf("unexpected persisted identity: %+v", id)
	}
	keyStat, err := os.Stat(filepath.Join(stateDir, "node.key"))
	if err != nil || keyStat.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 node.key, got err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "pending_enrollment.json")); !os.IsNotExist(err) {
		t.Fatal("pending_enrollment.json should be cleaned up after successful recovery")
	}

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
