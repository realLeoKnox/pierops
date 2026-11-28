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

func ensureNoSymlinkPath(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return errors.New("symlink rejected in protected key store")
	}
	return nil
}

func ensureKeyDir(stateDir, keyPath string) error {
	keysDir := filepath.Dir(keyPath)
	if err := os.MkdirAll(keysDir, 0o700); err != nil {
		return errors.New("failed to create local key directory")
	}
	if err := ensureNoSymlinkPath(stateDir); err != nil {
		return err
	}
	if err := ensureNoSymlinkPath(keysDir); err != nil {
		return err
	}
	if err := os.Chmod(stateDir, 0o700); err != nil {
		return errors.New("failed to enforce 0700 permissions on state directory")
	}
	if err := os.Chmod(keysDir, 0o700); err != nil {
		return errors.New("failed to enforce 0700 permissions on key directory")
	}
	return nil
}

// writeFileAtomic0600 writes sensitive key/state bytes via a newly created
// exclusive temp file (0600), fsyncs it, refuses symlinks, and atomically
// renames it into place.
func writeFileAtomic0600(targetPath string, data []byte) error {
	if err := ensureNoSymlinkPath(targetPath); err != nil {
		return err
	}
	var suffix [6]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return errors.New("failed to allocate temp filename")
	}
	tmpPath := targetPath + "." + hex.EncodeToString(suffix[:]) + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return errors.New("failed to create temp file")
	}
	cleanup := func() {
		_ = f.Close()
		_ = os.Remove(tmpPath)
	}
	if _, err := f.Write(data); err != nil {
		cleanup()
		return errors.New("failed to write file")
	}
	if err := f.Chmod(0o600); err != nil {
		cleanup()
		return errors.New("failed to enforce 0600 permissions")
	}
	if err := f.Sync(); err != nil {
		cleanup()
		return errors.New("failed to sync file")
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return errors.New("failed to close file")
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		_ = os.Remove(tmpPath)
		return errors.New("failed to atomically replace file")
	}
	return nil
}

// EnsureKeypair loads an existing WireGuard X25519 keypair from stateDir or
// generates a new one locally with strict 0600 permissions. It returns only
// the public key metadata.
func EnsureKeypair(stateDir, iface string) (KeyInfo, error) {
	keyPath, err := keyFilePath(stateDir, iface)
	if err != nil {
		return KeyInfo{}, err
	}
	if err := ensureNoSymlinkPath(keyPath); err != nil {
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

	if err := ensureKeyDir(stateDir, keyPath); err != nil {
		return KeyInfo{}, err
	}

	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return KeyInfo{}, errors.New("failed to generate local X25519 keypair")
	}
	encodedPriv := []byte(base64.StdEncoding.EncodeToString(priv.Bytes()) + "\n")
	if err := writeFileAtomic0600(keyPath, encodedPriv); err != nil {
		return KeyInfo{}, err
	}
	return buildKeyInfo(iface, priv.PublicKey().Bytes(), true), nil
}

// RotateKeyResult returns ONLY the newly generated public key metadata and
// explicit cutover window guidance. Private keys are never exported.
type RotateKeyResult struct {
	Interface     string `json:"interface"`
	PublicKey     string `json:"public_key"`
	KeyID         string `json:"key_id"`
	PreviousKeyID string `json:"previous_key_id,omitempty"`
	CutoverNote   string `json:"cutover_note"`
}

// RotateKeypair generates a fresh WireGuard X25519 private key locally (0600),
// atomically backing up any previous key to `<iface>.key.prev` (0600) before
// atomic replacement. Because a single WireGuard interface holds only one local
// private key, callers must re-apply the network plan to distribute the new
// public key to peers (brief cutover window).
func RotateKeypair(stateDir, iface string) (RotateKeyResult, error) {
	keyPath, err := keyFilePath(stateDir, iface)
	if err != nil {
		return RotateKeyResult{}, err
	}
	if err := ensureKeyDir(stateDir, keyPath); err != nil {
		return RotateKeyResult{}, err
	}
	if err := ensureNoSymlinkPath(keyPath); err != nil {
		return RotateKeyResult{}, err
	}

	var prevKeyID string
	if raw, err := os.ReadFile(keyPath); err == nil {
		if prevBytes, decErr := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw))); decErr == nil && len(prevBytes) == 32 {
			if prevPriv, keyErr := ecdh.X25519().NewPrivateKey(prevBytes); keyErr == nil {
				prevKeyID = buildKeyInfo(iface, prevPriv.PublicKey().Bytes(), false).KeyID
			}
		}
		// Keep an atomic 0600 local backup of the previous key for emergency out-of-band recovery.
		prevPath := keyPath + ".prev"
		if err := writeFileAtomic0600(prevPath, raw); err != nil {
			return RotateKeyResult{}, errors.New("failed to atomically write previous key backup")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return RotateKeyResult{}, errors.New("failed to access local key store")
	}

	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return RotateKeyResult{}, errors.New("failed to generate rotated X25519 keypair")
	}
	encodedPriv := []byte(base64.StdEncoding.EncodeToString(priv.Bytes()) + "\n")
	if err := writeFileAtomic0600(keyPath, encodedPriv); err != nil {
		return RotateKeyResult{}, err
	}

	info := buildKeyInfo(iface, priv.PublicKey().Bytes(), true)
	return RotateKeyResult{
		Interface:     iface,
		PublicKey:     info.PublicKey,
		KeyID:         info.KeyID,
		PreviousKeyID: prevKeyID,
		CutoverNote:   "WireGuard single-key interface constraint: re-apply the network plan to distribute the new public key to peers; brief tunnel cutover interruption is expected.",
	}, nil
}

func hasLocalKeypair(stateDir, iface string) bool {
	keyPath, err := keyFilePath(stateDir, iface)
	if err != nil {
		return false
	}
	info, err := os.Lstat(keyPath)
	return err == nil && !info.IsDir() && info.Mode()&os.ModeSymlink == 0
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
