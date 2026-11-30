//go:build unix

package provisioning

import (
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
	"time"

	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
)

func TestLoadedVerifierRequiresOutOfBandFullPin(t *testing.T) {
	dir := t.TempDir()
	os.Chmod(dir, 0700)
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{81}, 32))
	public := key.Public().(ed25519.PublicKey)
	der, err := x509.MarshalPKIXPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config-public.pem"), pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), 0644); err != nil {
		t.Fatal(err)
	}
	v, err := LoadVerifier(dir, "config-public.pem", v2.ConfigSigningKeyID(public))
	if err != nil {
		t.Fatal(err)
	}
	raw := receiverConfig(t, key, 0, time.Unix(1000, 0))
	p, err := v.VerifyAndPlan(bytes.NewReader(raw), receiverNode, 0, nil, nil, time.Unix(1000, 0))
	if err != nil || !p.SignatureVerified || p.ApplySupported {
		t.Fatal(p, err)
	}
	other := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{82}, 32)).Public().(ed25519.PublicKey)
	for _, pin := range []string{"", v2.ConfigSigningKeyID(other), v2.PublicKeyID(public), "config-ed25519-sha256:short"} {
		if _, err := LoadVerifier(dir, "config-public.pem", pin); err == nil {
			t.Fatal("automatic or wrong-domain trust established")
		}
	}
	// A file replacement cannot change an already loaded verifier or establish
	// new trust while the operator pin remains unchanged.
	replacement, err := x509.MarshalPKIXPublicKey(other)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config-public.pem"), pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: replacement}), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadVerifier(dir, "config-public.pem", v2.ConfigSigningKeyID(public)); err == nil {
		t.Fatal("substituted key trusted")
	}
	if _, err := v.VerifyAndPlan(bytes.NewReader(raw), receiverNode, 0, nil, nil, time.Unix(1000, 0)); err != nil {
		t.Fatal("loaded trust snapshot mutated", err)
	}
}
