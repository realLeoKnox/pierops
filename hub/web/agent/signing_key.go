package agent

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	v2 "github.com/komari-monitor/komari/protocol/v2"
)

const (
	DefaultTicketKeyFile = "./data/pierops-ticket-ed25519.key"
	TicketKeyFileEnv     = "PIEROPS_TICKET_KEY_FILE"
)

var (
	signingKeyMu  sync.RWMutex
	signingKey    ed25519.PrivateKey
	signingPubKey ed25519.PublicKey
	signingKeyID  string
	signingPubStr string
)

// SigningKeyFilePath resolves the Hub Ed25519 ticket private key location.
// It lives on disk (outside SQLite) so a database leak of node tokens cannot
// forge operation tickets.
func SigningKeyFilePath() string {
	if p := strings.TrimSpace(os.Getenv(TicketKeyFileEnv)); p != "" {
		return p
	}
	return DefaultTicketKeyFile
}

// InitSigningKey loads an existing Ed25519 private key from path, or generates
// and persists a new PKCS#8 PEM key with mode 0600 on first boot.
func InitSigningKey(path string) (pubEncoded string, keyID string, generated bool, err error) {
	if strings.TrimSpace(path) == "" {
		path = SigningKeyFilePath()
	}
	raw, readErr := os.ReadFile(path)
	if readErr == nil {
		priv, parseErr := parseEd25519PrivateKeyPEM(raw)
		if parseErr != nil {
			return "", "", false, fmt.Errorf("parse ticket signing key %s: %w", path, parseErr)
		}
		pub, id, setErr := setSigningKey(priv)
		return pub, id, false, setErr
	}
	if !errors.Is(readErr, os.ErrNotExist) {
		return "", "", false, fmt.Errorf("read ticket signing key %s: %w", path, readErr)
	}

	_, priv, genErr := ed25519.GenerateKey(rand.Reader)
	if genErr != nil {
		return "", "", false, fmt.Errorf("generate Ed25519 ticket signing key: %w", genErr)
	}
	encodedPEM, marshalErr := marshalEd25519PrivateKeyPEM(priv)
	if marshalErr != nil {
		return "", "", false, marshalErr
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if mkErr := os.MkdirAll(dir, 0700); mkErr != nil {
			return "", "", false, fmt.Errorf("create ticket key directory %s: %w", dir, mkErr)
		}
	}
	if writeErr := writeFileAtomic0600(path, encodedPEM); writeErr != nil {
		return "", "", false, fmt.Errorf("persist ticket signing key %s: %w", path, writeErr)
	}
	pub, id, setErr := setSigningKey(priv)
	return pub, id, true, setErr
}

// SetSigningKey replaces the active in-memory Ed25519 signing key (used by tests
// and key rotation flows).
func SetSigningKey(priv ed25519.PrivateKey) error {
	_, _, err := setSigningKey(priv)
	return err
}

func setSigningKey(priv ed25519.PrivateKey) (string, string, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return "", "", errors.New("invalid Ed25519 private key length")
	}
	privCopy := make(ed25519.PrivateKey, ed25519.PrivateKeySize)
	copy(privCopy, priv)
	pub := privCopy.Public().(ed25519.PublicKey)
	pubStr, err := v2.FormatPublicKey(pub)
	if err != nil {
		return "", "", err
	}
	keyID := v2.PublicKeyID(pub)

	signingKeyMu.Lock()
	signingKey = privCopy
	signingPubKey = pub
	signingKeyID = keyID
	signingPubStr = pubStr
	signingKeyMu.Unlock()
	return pubStr, keyID, nil
}

// SigningPublicKeyInfo returns the Hub's formatted Ed25519 public key and 16-hex key ID.
func SigningPublicKeyInfo() (pubEncoded string, keyID string, ok bool) {
	signingKeyMu.RLock()
	defer signingKeyMu.RUnlock()
	if len(signingPubKey) != ed25519.PublicKeySize {
		return "", "", false
	}
	return signingPubStr, signingKeyID, true
}

func currentSigningKey() (ed25519.PrivateKey, ed25519.PublicKey, string, bool) {
	signingKeyMu.RLock()
	defer signingKeyMu.RUnlock()
	if len(signingKey) != ed25519.PrivateKeySize || len(signingPubKey) != ed25519.PublicKeySize {
		return nil, nil, "", false
	}
	return signingKey, signingPubKey, signingKeyID, true
}

func marshalEd25519PrivateKeyPEM(priv ed25519.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

func parseEd25519PrivateKeyPEM(raw []byte) (ed25519.PrivateKey, error) {
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, errors.New("expected PEM-encoded PKCS#8 private key")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	priv, ok := parsed.(ed25519.PrivateKey)
	if !ok || len(priv) != ed25519.PrivateKeySize {
		return nil, errors.New("key file does not contain an Ed25519 private key")
	}
	return priv, nil
}

func writeFileAtomic0600(path string, data []byte) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, 0600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}
