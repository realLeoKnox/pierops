package provisioning

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"time"

	"github.com/komari-monitor/komari/internal/configkey"
	"github.com/komari-monitor/komari/internal/pki"
)

var ErrKeyPurpose = errors.New("configuration key-purpose inventory rejected")

// LiveInventory reads public material afresh. Runtime calls execute under the
// existing machine/PKI authorization gate; no private CA material is returned.
func LiveInventory(authority *pki.IssuingAuthority, ticket ed25519.PublicKey, certPath, rootPath string, refs []PublicKeyFile) ([]ed25519.PublicKey, error) {
	if len(ticket) != ed25519.PublicKeySize || rootPath == "" || certPath == "" {
		return nil, ErrKeyPurpose
	}
	known, e := authority.ProvisioningKeys(time.Now().UTC())
	if e != nil {
		return nil, ErrKeyPurpose
	}
	known = append(known, ticket)
	for _, path := range []string{certPath, rootPath} {
		raw, e := pki.ReadTransportBundle(path)
		if e != nil {
			return nil, ErrKeyPurpose
		}
		for len(raw) > 0 {
			block, rest := pem.Decode(raw)
			if block == nil {
				return nil, ErrKeyPurpose
			}
			raw = rest
			cert, e := x509.ParseCertificate(block.Bytes)
			if e != nil {
				return nil, ErrKeyPurpose
			}
			if pub, ok := cert.PublicKey.(ed25519.PublicKey); ok {
				known = append(known, pub)
			}
		}
	}
	for _, ref := range refs {
		pub, e := configkey.Public(ref.Directory, ref.Name)
		if e != nil {
			return nil, ErrKeyPurpose
		}
		known = append(known, pub)
	}
	return known, nil
}

// SetKeyInventory is wired once by the formal bootstrap, never by HTTP or an
// environment bypass. Ordinary offline unit stores remain explicit test callers.
func (s *Store) SetKeyInventory(source func() ([]ed25519.PublicKey, error)) error {
	if source == nil || s.inventory != nil {
		return ErrKeyPurpose
	}
	s.inventory = source
	return s.checkKeyInventory()
}
func (s *Store) checkKeyInventory() error {
	if s.inventory == nil {
		return nil
	}
	keys, e := s.inventory()
	if e != nil {
		return ErrKeyPurpose
	}
	for _, ours := range s.signer.publicKeys() {
		for _, other := range keys {
			if len(other) != ed25519.PublicKeySize || ours.Equal(other) {
				return ErrKeyPurpose
			}
		}
	}
	return nil
}
func (s *Signer) publicKeys() []ed25519.PublicKey {
	return []ed25519.PublicKey{s.key.Public().(ed25519.PublicKey)}
}
