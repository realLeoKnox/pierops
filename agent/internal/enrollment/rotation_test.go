package enrollment

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testRotationRecovery(t *testing.T, base *PersistedIdentity, old *enrollResponse, pin *pendingState, oldKey ed25519.PrivateKey, issuer *x509.Certificate, issuerKey ed25519.PrivateKey, now time.Time) {
	for _, fault := range []string{"created", "node.key", "chain.crt", "identity.json", "before-pointer", "after-pointer", "none"} {
		t.Run(fault, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "identity")
			store, err := openIdentityStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			if err = store.activate(old, pin, oldKey, base); err != nil {
				t.Fatal(err)
			}
			orphan, e := store.stage(old, pin, oldKey, base)
			if e != nil {
				t.Fatal(e)
			}
			store.close()
			rotation, err := OpenRotation(dir, "https://hub.example.invalid", true, now)
			if err != nil {
				t.Fatal(err)
			}
			request := rotation.Request()
			newKey := append(ed25519.PrivateKey(nil), rotation.key...)
			if newKey.Public().(ed25519.PublicKey).Equal(oldKey.Public()) {
				t.Fatal("renewal reused old key")
			}
			rotation.Close()
			// Unknown network outcome/restart must preserve key, CSR and request ID.
			rotation, err = OpenRotation(dir, "https://hub.example.invalid", true, now)
			if err != nil {
				t.Fatal(err)
			}
			if rotation.Request() != request || !rotation.key.Equal(newKey) {
				t.Fatal("rotation regenerated pending request")
			}
			leafTemplate := &x509.Certificate{SerialNumber: new(big.Int).Lsh(big.NewInt(7), 80), URIs: []*url.URL{}, NotBefore: now.Add(-time.Minute), NotAfter: now.Add(72 * time.Hour), BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
			block, _ := pem.Decode([]byte(request.CSRPEM))
			csr, e := x509.ParseCertificateRequest(block.Bytes)
			if e != nil {
				t.Fatal(e)
			}
			leafTemplate.URIs = csr.URIs
			der, e := x509.CreateCertificate(rand.Reader, leafTemplate, issuer, newKey.Public(), issuerKey)
			if e != nil {
				t.Fatal(e)
			}
			result := *old
			result.GrantID = "renewal:" + request.RequestID
			result.SerialNumber = fmt.Sprintf("%032x", leafTemplate.SerialNumber)
			result.CertificatePEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
			result.ChainPEM = result.CertificatePEM + string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: issuer.Raw}))
			bad := result
			bad.NodeUUID = "wrong-node"
			if rotation.StoreResponse(&bad, now) == nil {
				t.Fatal("cross-node renewal response accepted")
			}
			if err = rotation.StoreResponse(&result, now); err != nil {
				t.Fatal(err)
			}
			rotation.Close()
			original, _, _, err := LoadIdentity(dir)
			if err != nil || original.SerialNumber != old.SerialNumber {
				t.Fatal("unconfirmed candidate activated")
			}
			rotation, err = OpenRotation(dir, "https://hub.example.invalid", false, now)
			if err != nil {
				t.Fatal(err)
			}
			injected := errors.New("injected rotation interruption")
			rotation.store.hook = func(stage string) error {
				if stage == fault {
					return injected
				}
				return nil
			}
			err = rotation.Activate(now)
			if fault != "none" && !errors.Is(err, injected) {
				t.Fatalf("fault not reached: %v", err)
			}
			if fault == "none" && err != nil {
				t.Fatal(err)
			}
			rotation.Close()
			if fault != "none" {
				rotation, err = OpenRotation(dir, "https://hub.example.invalid", false, now)
				if err != nil {
					t.Fatal(err)
				}
				if !rotation.HasResponse() {
					t.Fatal("lost cached response on restart")
				}
				if err = rotation.Activate(now); err != nil {
					t.Fatal(err)
				}
				rotation.Close()
			}
			active, pair, _, err := LoadIdentity(dir)
			if err != nil || active.SerialNumber != result.SerialNumber || !pair.PrivateKey.(ed25519.PrivateKey).Equal(newKey) {
				t.Fatal("new complete generation unavailable", err)
			}
			if err = CleanupRetiredKey(dir, now.Add(5*time.Minute)); err != nil {
				t.Fatal(err)
			}
			raw, e := os.ReadFile(filepath.Join(dir, "retired_generation.json"))
			if e != nil {
				t.Fatal(e)
			}
			var rec retiredGeneration
			json.Unmarshal(raw, &rec)
			priorKey := filepath.Join(dir, "generations", rec.Generation, "node.key")
			if _, err = os.Stat(priorKey); err != nil {
				t.Fatal("old key deleted inside bounded overlap")
			}
			if err = CleanupRetiredKey(dir, now.Add(7*time.Minute)); err != nil {
				t.Fatal(err)
			}
			if _, err = os.Stat(priorKey); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("retired private key retained")
			}
			if _, err = os.Stat(filepath.Join(dir, "generations", orphan, "node.key")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("retired key copy in interrupted generation retained")
			}
			pointer, _ := os.ReadFile(filepath.Join(dir, "active_generation"))
			if _, err = os.Stat(filepath.Join(dir, "generations", strings.TrimSpace(string(pointer)), "node.key")); err != nil {
				t.Fatal("active key deleted")
			}
		})
	}
}
