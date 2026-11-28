package enrollment

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIdentityStoreRejectsUnsafePathsAndConcurrentRegistration(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "identity")
	store, err := openIdentityStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if second, err := openIdentityStore(dir); err == nil {
		second.close()
		t.Fatal("concurrent registration lock bypassed")
	}
	if err := store.write("safe", []byte("private test state")); err != nil {
		t.Fatal(err)
	}
	external := filepath.Join(t.TempDir(), "external")
	if err := os.WriteFile(external, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := store.root.Symlink(external, "link"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.read("link"); err == nil {
		t.Fatal("symlink read accepted")
	}
	if err := store.write("link", []byte("overwrite")); err == nil {
		t.Fatal("symlink write accepted")
	}
	if err := store.root.Chmod("safe", 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.read("safe"); err == nil {
		t.Fatal("permissive state accepted")
	}
	store.close()
	raw, err := os.ReadFile(external)
	if err != nil || string(raw) != "original" {
		t.Fatal("external path modified")
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(dir, alias); err != nil {
		t.Fatal(err)
	}
	if s, err := openIdentityStore(alias); err == nil {
		s.close()
		t.Fatal("state directory symlink accepted")
	}
	if s, err := openIdentityStore(filepath.Join(alias, "child")); err == nil {
		s.close()
		t.Fatal("ancestor symlink accepted")
	}
}
func TestMissingActiveIdentityPointerCannotStartNewEnrollment(t *testing.T) {
	store, err := openIdentityStore(filepath.Join(t.TempDir(), "identity"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.close()
	if err := store.write("identity-layout-v1", []byte("1\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := store.active(); err == nil {
		t.Fatal("lost pointer downgraded to new identity")
	}
}
