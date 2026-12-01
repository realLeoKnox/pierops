package provisioning

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"time"

	v2 "github.com/komari-monitor/komari/protocol/v2"
)

// Signer is an in-memory configuration signer, not a publisher. LoadSigner
// separately validates explicitly selected file material and deployment pins.
// The caller supplies an independent configuration key and the known
// CA/ticket/release keys to guard against accidental reuse.
type Signer struct {
	key       ed25519.PrivateKey
	rootID    string
	legacyPub ed25519.PublicKey
	trust     signerTrust
}

func NewSigner(key ed25519.PrivateKey, prohibitedKeys ...ed25519.PublicKey) (*Signer, error) {
	if len(key) != ed25519.PrivateKeySize || !bytes.Equal(ed25519.NewKeyFromSeed(key[:ed25519.SeedSize]), key) {
		return nil, errors.New("invalid configuration private key")
	}
	pub := key.Public().(ed25519.PublicKey)
	for _, other := range prohibitedKeys {
		if len(other) != ed25519.PublicKeySize {
			return nil, errors.New("invalid prohibited key")
		}
		if bytes.Equal(pub, other) {
			return nil, errors.New("configuration key must be independent")
		}
	}
	return &Signer{key: append(ed25519.PrivateKey{}, key...)}, nil
}

// Sign revalidates a draft. Success is not a publication or transaction commit.
func (s *Signer) Sign(node string, revision uint64, p v2.ConfigProposal, now time.Time) (v2.SignedConfig, error) {
	if s == nil || !s.CanSign() {
		return v2.SignedConfig{}, errors.New("configuration signer unavailable")
	}
	return v2.SignConfig(p, node, revision, now, s.key)
}
