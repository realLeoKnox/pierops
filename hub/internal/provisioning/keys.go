package provisioning

import (
	"crypto/ed25519"
	"errors"

	"github.com/komari-monitor/komari/internal/configkey"
	v2 "github.com/komari-monitor/komari/protocol/v2"
)

// KeySeparation must be assembled from independently trusted deployment state.
// CertificateAuthorities includes root/issuing/history slots; Releases may be
// empty only when no release signing keys exist. The loader cannot discover or
// prove completeness of this caller-supplied inventory.
type KeySeparation struct {
	Ticket                 ed25519.PublicKey
	CertificateAuthorities []ed25519.PublicKey
	Releases               []ed25519.PublicKey
}

// LoadSigner is opt-in and read-only. It never initializes trust, keys, tables
// or runtime adapters. expectedID is an out-of-band full configuration KeyID.
func LoadSigner(dir, name, expectedID string, separation KeySeparation) (*Signer, error) {
	if expectedID == "" || len(separation.Ticket) != ed25519.PublicKeySize || len(separation.CertificateAuthorities) == 0 {
		return nil, errors.New("configuration key trust inventory required")
	}
	prohibited := []ed25519.PublicKey{separation.Ticket}
	prohibited = append(prohibited, separation.CertificateAuthorities...)
	prohibited = append(prohibited, separation.Releases...)
	for _, key := range prohibited {
		if len(key) != ed25519.PublicKeySize {
			return nil, errors.New("invalid configuration key trust inventory")
		}
	}
	key, err := configkey.Private(dir, name)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	if v2.ConfigSigningKeyID(key.Public().(ed25519.PublicKey)) != expectedID {
		return nil, errors.New("configuration signing key pin mismatch")
	}
	return NewSigner(key, prohibited...)
}
