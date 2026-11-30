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

	v2 "github.com/komari-monitor/komari/protocol/v2"
)

func TestLoadedSignerRequiresPinAndIndependentInventory(t *testing.T) {
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{81}, 32))
	pub := key.Public().(ed25519.PublicKey)
	keyID := v2.ConfigSigningKeyID(pub)
	ticket := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{82}, 32)).Public().(ed25519.PublicKey)
	ca := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{83}, 32)).Public().(ed25519.PublicKey)
	release := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{84}, 32)).Public().(ed25519.PublicKey)
	dir := t.TempDir()
	os.Chmod(dir, 0700)
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.pem"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0600); err != nil {
		t.Fatal(err)
	}
	separation := KeySeparation{Ticket: ticket, CertificateAuthorities: []ed25519.PublicKey{ca}, Releases: []ed25519.PublicKey{release}}
	signer, err := LoadSigner(dir, "config.pem", keyID, separation)
	if err != nil {
		t.Fatal(err)
	}
	p := configAt(0)
	signed, err := signer.Sign(configTestNode, 0, p, time.Unix(1000, 0))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v2.VerifyConfig(signed, configTestNode, 0, time.Unix(1000, 0), pub); err != nil {
		t.Fatal("loaded key did not sign correctly", err)
	}
	for _, pin := range []string{"", v2.ConfigSigningKeyID(ticket), "configuration-key"} {
		if _, err := LoadSigner(dir, "config.pem", pin, separation); err == nil {
			t.Fatal("wrong/missing pin accepted")
		}
	}
	for _, inventory := range []KeySeparation{
		{}, {Ticket: ticket},
		{Ticket: pub, CertificateAuthorities: []ed25519.PublicKey{ca}},
		{Ticket: ticket, CertificateAuthorities: []ed25519.PublicKey{pub}},
		{Ticket: ticket, CertificateAuthorities: []ed25519.PublicKey{ca}, Releases: []ed25519.PublicKey{pub}},
		{Ticket: ticket, CertificateAuthorities: []ed25519.PublicKey{nil}},
	} {
		if _, err := LoadSigner(dir, "config.pem", keyID, inventory); err == nil {
			t.Fatal("incomplete or reused key inventory accepted")
		}
	}
	// Read errors do not trigger key generation or expose caller-selected paths.
	if _, err := LoadSigner(dir, "missing-sensitive-name.pem", keyID, separation); err == nil || bytes.Contains([]byte(err.Error()), []byte(dir)) || bytes.Contains([]byte(err.Error()), []byte("missing-sensitive-name")) {
		t.Fatal("missing key error unsafe", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatal("loader created a key", err)
	}
}
