package nethelper

import (
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// KeyInfo contains ONLY public key metadata. Private keys are never placed in
// any returned struct, JSON response, log, or error string.
type KeyInfo struct {
	Interface string `json:"interface"`
	PublicKey string `json:"public_key"`
	KeyID     string `json:"key_id"`
	Created   bool   `json:"created"`
}

func keyFilePath(stateDir, iface string) (string, error) {
	if !validManagedIface.MatchString(strings.TrimSpace(iface)) {
		return "", errors.New("invalid managed interface name for key path")
	}
	return filepath.Join(stateDir, "keys", iface+".key"), nil
}

// EnsureKeypair loads an existing WireGuard X25519 keypair from stateDir or
// generates a new one locally with strict 0600 permissions. It returns only
// the public key metadata.
func EnsureKeypair(stateDir, iface string) (KeyInfo, error) {
	keyPath, err := keyFilePath(stateDir, iface)
	if err != nil {
		return KeyInfo{}, err
	}
	if raw, err := os.ReadFile(keyPath); err == nil {
		privBytes, decErr := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
		if decErr != nil || len(privBytes) != 32 {
			return KeyInfo{}, errors.New("stored WireGuard key file is corrupted")
		}
		priv, keyErr := ecdh.X25519().NewPrivateKey(privBytes)
		if keyErr != nil {
			return KeyInfo{}, errors.New("stored WireGuard key file is invalid")
		}
		return buildKeyInfo(iface, priv.PublicKey().Bytes(), false), nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return KeyInfo{}, errors.New("failed to access local key store")
	}

	if err := os.MkdirAll(filepath.Dir(keyPath), 0o700); err != nil {
		return KeyInfo{}, errors.New("failed to create local key directory")
	}
	_ = os.Chmod(stateDir, 0o700)
	_ = os.Chmod(filepath.Dir(keyPath), 0o700)

	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return KeyInfo{}, errors.New("failed to generate local X25519 keypair")
	}
	encodedPriv := base64.StdEncoding.EncodeToString(priv.Bytes()) + "\n"

	tmpPath := keyPath + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return KeyInfo{}, errors.New("failed to write local key file")
	}
	if _, err := f.WriteString(encodedPriv); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return KeyInfo{}, errors.New("failed to write local key file")
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return KeyInfo{}, errors.New("failed to enforce 0600 permissions on key file")
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return KeyInfo{}, errors.New("failed to sync local key file")
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return KeyInfo{}, errors.New("failed to close local key file")
	}
	if err := os.Rename(tmpPath, keyPath); err != nil {
		_ = os.Remove(tmpPath)
		return KeyInfo{}, errors.New("failed to commit local key file")
	}
	return buildKeyInfo(iface, priv.PublicKey().Bytes(), true), nil
}

func hasLocalKeypair(stateDir, iface string) bool {
	keyPath, err := keyFilePath(stateDir, iface)
	if err != nil {
		return false
	}
	info, err := os.Stat(keyPath)
	return err == nil && !info.IsDir()
}

func buildKeyInfo(iface string, pubBytes []byte, created bool) KeyInfo {
	sum := sha256.Sum256(pubBytes)
	return KeyInfo{
		Interface: iface,
		PublicKey: base64.StdEncoding.EncodeToString(pubBytes),
		KeyID:     hex.EncodeToString(sum[:8]),
		Created:   created,
	}
}
