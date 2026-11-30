//go:build unix

package configkey

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func keyFixture(t *testing.T) (string, ed25519.PrivateKey, []byte, []byte) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{71}, 32))
	private, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	public, err := x509.MarshalPKIXPublicKey(key.Public())
	if err != nil {
		t.Fatal(err)
	}
	a := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private})
	b := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: public})
	for name, data := range map[string][]byte{"config-private.pem": a, "config-public.pem": b} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir, key, a, b
}

func TestReadKeysStrictAndReadOnly(t *testing.T) {
	dir, key, private, public := keyFixture(t)
	got, err := Private(dir, "config-private.pem")
	if err != nil || !bytes.Equal(got, key) {
		t.Fatal("private key mismatch", err)
	}
	pin, err := Public(dir, "config-public.pem")
	if err != nil || !bytes.Equal(pin, key.Public().(ed25519.PublicKey)) {
		t.Fatal("public key mismatch", err)
	}
	if err := os.Chmod(filepath.Join(dir, "config-private.pem"), 0400); err != nil {
		t.Fatal(err)
	}
	if _, err := Private(dir, "config-private.pem"); err != nil {
		t.Fatal("read-only private rejected", err)
	}
	if err := os.Chmod(filepath.Join(dir, "config-public.pem"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := Public(dir, "config-public.pem"); err != nil {
		t.Fatal("nonsecret public read permission rejected", err)
	}
	for name, expected := range map[string][]byte{"config-private.pem": private, "config-public.pem": public} {
		actual, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || !bytes.Equal(actual, expected) {
			t.Fatal("loader mutated source")
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Fatal("loader created state", err)
	}
}

func TestKeyFilesRejectUnsafePathsPermissionsAndLinks(t *testing.T) {
	dir, _, _, _ := keyFixture(t)
	for _, name := range []string{"", "..", "../config-private.pem", "sub/config-private.pem", "/config-private.pem", "C:config-private.pem"} {
		if _, err := Private(dir, name); !errors.Is(err, ErrKeyFile) {
			t.Fatal("unsafe name", name, err)
		}
	}
	path := filepath.Join(dir, "config-private.pem")
	for _, mode := range []os.FileMode{0644, 0660, 0700, 0200, os.ModeSetuid | 0600} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		if _, err := Private(dir, "config-private.pem"); !errors.Is(err, ErrKeyFile) {
			t.Fatal("unsafe private mode", mode, err)
		}
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, "config-public.pem"), 0666); err != nil {
		t.Fatal(err)
	}
	if _, err := Public(dir, "config-public.pem"); !errors.Is(err, ErrKeyFile) {
		t.Fatal("writable public key accepted", err)
	}
	link := filepath.Join(dir, "linked.pem")
	if err := os.Link(path, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Private(dir, "config-private.pem"); !errors.Is(err, ErrKeyFile) {
		t.Fatal("hardlink key accepted", err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Private(dir, "linked.pem"); !errors.Is(err, ErrKeyFile) {
		t.Fatal("symlink file accepted", err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(dir, alias); err != nil {
		t.Fatal(err)
	}
	if _, err := Private(alias, "config-private.pem"); !errors.Is(err, ErrKeyFile) {
		t.Fatal("symlink directory accepted", err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "fifo.pem"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Private(dir, "fifo.pem"); !errors.Is(err, ErrKeyFile) {
		t.Fatal("FIFO accepted", err)
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := Private(dir, "config-private.pem"); !errors.Is(err, ErrKeyFile) {
		t.Fatal("public directory accepted", err)
	}
	if _, err := Private(filepath.Join(dir, "absent"), "new.pem"); !errors.Is(err, ErrKeyFile) {
		t.Fatal("missing path initialized", err)
	}
}

func TestKeyFilesRejectAmbiguousAndWrongTypePEM(t *testing.T) {
	dir, _, private, public := keyFixture(t)
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(ec)
	if err != nil {
		t.Fatal(err)
	}
	wrong := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	for _, data := range [][]byte{nil, bytes.Repeat([]byte{'x'}, maxKeyBytes+1), append([]byte("junk\n"), private...), append(append([]byte{}, private...), private...), append(append([]byte{}, private...), '\n'), bytes.ReplaceAll(private, []byte("\n"), []byte("\r\n")), public, wrong} {
		if err := os.WriteFile(filepath.Join(dir, "bad.pem"), data, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Private(dir, "bad.pem"); !errors.Is(err, ErrKeyFile) {
			t.Fatal("ambiguous/wrong private format accepted", err)
		}
	}
	ecPub, err := x509.MarshalPKIXPublicKey(&ec.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	for _, data := range [][]byte{private, append([]byte("junk"), public...), append(append([]byte{}, public...), public...), pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: ecPub})} {
		if err := os.WriteFile(filepath.Join(dir, "bad-public.pem"), data, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Public(dir, "bad-public.pem"); !errors.Is(err, ErrKeyFile) {
			t.Fatal("wrong public format accepted", err)
		}
	}
}

type ownerInfo struct {
	os.FileInfo
	uid uint32
}

func (i ownerInfo) Sys() any { return &syscall.Stat_t{Uid: i.uid, Nlink: 1} }
func TestOnlyCurrentUserAndRootOwnTrustedKeys(t *testing.T) {
	dir, _, _, _ := keyFixture(t)
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !trustedOwner(ownerInfo{info, 0}) || !trustedOwner(ownerInfo{info, uint32(os.Geteuid())}) || trustedOwner(ownerInfo{info, uint32(os.Geteuid() + 10001)}) {
		t.Fatal("incorrect owner boundary")
	}
}

func TestKeyDirectoryRejectsWritableAncestor(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "keys")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{72}, 32))
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.pem"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(parent, 0777); err != nil {
		t.Fatal(err)
	}
	if _, err := Private(dir, "config.pem"); !errors.Is(err, ErrKeyFile) {
		t.Fatal("untrusted writable ancestor accepted", err)
	}
}
