package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInitSigningKeyGeneratesAndReloads(t *testing.T) {
	keyPath := filepath.Join(t.TempDir(), "nested", "pierops-ticket-ed25519.key")

	pub1, id1, gen1, err := InitSigningKey(keyPath)
	if err != nil {
		t.Fatalf("first init failed: %v", err)
	}
	if !gen1 || pub1 == "" || len(id1) != 16 {
		t.Fatalf("unexpected first init result: gen=%v pub=%q id=%q", gen1, pub1, id1)
	}
	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatalf("stat key file: %v", err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("expected 0600 key file permissions, got %o", info.Mode().Perm())
	}

	pub2, id2, gen2, err := InitSigningKey(keyPath)
	if err != nil {
		t.Fatalf("second init failed: %v", err)
	}
	if gen2 || pub2 != pub1 || id2 != id1 {
		t.Fatalf("expected reload of identical key, got gen=%v pub=%q id=%q", gen2, pub2, id2)
	}
}
