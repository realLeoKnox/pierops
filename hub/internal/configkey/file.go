// Package configkey reads independently provisioned configuration key files.
// It never generates keys, writes files, or establishes trust from a network.
package configkey

import (
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
)

const maxKeyBytes = 4096

var ErrKeyFile = errors.New("configuration key file unavailable or unsafe")
var keyName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// Document reads a small protected deployment manifest without interpreting it.
// It uses the same owner-only and no-link boundary as private key material.
func Document(dir, name string) ([]byte, error) { return read(dir, name, true) }

// TrustDocument retains the same private no-link boundary with an explicit
// eight MiB cap for offline trust/history evidence, not key PEM input.
func TrustDocument(dir, name string) ([]byte, error) {
	return readBounded(dir, name, true, 8*1024*1024)
}

// Private requires a single canonical, unencrypted PKCS#8 Ed25519 PEM block.
func Private(dir, name string) (ed25519.PrivateKey, error) {
	b, err := read(dir, name, true)
	if err != nil {
		return nil, ErrKeyFile
	}
	defer clear(b)
	block, rest := pem.Decode(b)
	if block == nil || block.Type != "PRIVATE KEY" || len(block.Headers) != 0 || len(rest) != 0 || !bytes.Equal(pem.EncodeToMemory(block), b) {
		return nil, ErrKeyFile
	}
	defer clear(block.Bytes)
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, ErrKeyFile
	}
	key, ok := parsed.(ed25519.PrivateKey)
	if !ok || len(key) != ed25519.PrivateKeySize {
		return nil, ErrKeyFile
	}
	canonical, err := x509.MarshalPKCS8PrivateKey(key)
	defer clear(canonical)
	if err != nil || !bytes.Equal(canonical, block.Bytes) {
		clear(key)
		return nil, ErrKeyFile
	}
	return key, nil
}

// Public requires a single canonical PKIX Ed25519 public PEM block. The caller
// must independently compare its full configuration KeyID before trusting it.
func Public(dir, name string) (ed25519.PublicKey, error) {
	b, err := read(dir, name, false)
	if err != nil {
		return nil, ErrKeyFile
	}
	block, rest := pem.Decode(b)
	if block == nil || block.Type != "PUBLIC KEY" || len(block.Headers) != 0 || len(rest) != 0 || !bytes.Equal(pem.EncodeToMemory(block), b) {
		return nil, ErrKeyFile
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, ErrKeyFile
	}
	key, ok := parsed.(ed25519.PublicKey)
	if !ok || len(key) != ed25519.PublicKeySize {
		return nil, ErrKeyFile
	}
	canonical, err := x509.MarshalPKIXPublicKey(key)
	if err != nil || !bytes.Equal(canonical, block.Bytes) {
		return nil, ErrKeyFile
	}
	return append(ed25519.PublicKey{}, key...), nil
}

func read(dir, name string, private bool) ([]byte, error) {
	return readBounded(dir, name, private, maxKeyBytes)
}
func readBounded(dir, name string, private bool, limit int64) ([]byte, error) {
	if dir == "" || !keyName.MatchString(name) {
		return nil, ErrKeyFile
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, ErrKeyFile
	}
	// Permit only macOS system aliases /tmp and /var, and only when root-owned.
	for path := abs; ; path = filepath.Dir(path) {
		info, err := os.Lstat(path)
		if err != nil {
			return nil, ErrKeyFile
		}
		if info.Mode()&os.ModeSymlink != 0 && ((path != "/tmp" && path != "/var") || !rootOwned(info)) {
			return nil, ErrKeyFile
		}
		if path == filepath.Dir(path) {
			break
		}
	}
	canonical, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, ErrKeyFile
	}
	for path := canonical; ; path = filepath.Dir(path) {
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || !trustedOwner(info) || info.Mode().Perm()&0022 != 0 && info.Mode()&os.ModeSticky == 0 {
			return nil, ErrKeyFile
		}
		if path == filepath.Dir(path) {
			break
		}
	}
	root, err := os.OpenRoot(canonical)
	if err != nil {
		return nil, ErrKeyFile
	}
	defer root.Close()
	info, err := root.Stat(".")
	if err != nil || !info.IsDir() || !trustedOwner(info) || info.Mode().Perm()&0077 != 0 {
		return nil, ErrKeyFile
	}
	before, err := root.Lstat(name)
	if err != nil || !validFileBounded(before, private, limit) {
		return nil, ErrKeyFile
	}
	f, err := root.OpenFile(name, keyReadFlags, 0)
	if err != nil {
		return nil, ErrKeyFile
	}
	defer f.Close()
	after, err := f.Stat()
	if err != nil || !os.SameFile(before, after) || !validFileBounded(after, private, limit) {
		return nil, ErrKeyFile
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(b)) > limit {
		clear(b)
		return nil, ErrKeyFile
	}
	return b, nil
}

func validFile(info os.FileInfo, private bool) bool {
	return validFileBounded(info, private, maxKeyBytes)
}
func validFileBounded(info os.FileInfo, private bool, limit int64) bool {
	if !info.Mode().IsRegular() || !trustedOwner(info) || !singleLink(info) || info.Size() <= 0 || info.Size() > limit || info.Mode().Perm()&0400 == 0 {
		return false
	}
	mask := os.FileMode(0133) // no execute bits, group/other writes
	if private {
		mask = 0177
	} // owner read/write only
	return info.Mode().Perm()&mask == 0 && info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) == 0
}
