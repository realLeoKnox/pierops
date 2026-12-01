package pki

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"time"
)

// ProvisioningKeys enumerates actual managed roots and every registered issuer,
// including retired/revoked slots. Missing history is not silently ignored.
func (a *IssuingAuthority) ProvisioningKeys(now time.Time) ([]ed25519.PublicKey, error) {
	if !a.Managed() {
		return nil, ErrInvalidConfig
	}
	current, err := a.Current(now)
	if err != nil {
		return nil, err
	}
	keys := []ed25519.PublicKey{}
	appendCert := func(raw []byte) error {
		for len(raw) > 0 {
			block, rest := pem.Decode(raw)
			if block == nil {
				return ErrInvalidConfig
			}
			raw = rest
			cert, e := x509.ParseCertificate(block.Bytes)
			if e != nil {
				return e
			}
			pub, ok := cert.PublicKey.(ed25519.PublicKey)
			if !ok {
				return ErrInvalidConfig
			}
			keys = append(keys, pub)
		}
		return nil
	}
	if err = appendCert(current.ClientTrustRootsPEM()); err != nil {
		return nil, err
	}
	// Retired roots may remain only in immutable historical generations.
	entries, e := os.ReadDir(filepath.Join(a.sourceConfig.PKIDir, "generations"))
	if e != nil || len(entries) > 4096 {
		return nil, ErrInvalidConfig
	}
	for _, entry := range entries {
		if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			return nil, ErrInvalidConfig
		}
		raw, e := readRegularFileNoSymlink(filepath.Join(a.sourceConfig.PKIDir, "generations", entry.Name(), "root-bundle.crt"))
		if e != nil {
			return nil, e
		}
		if e = appendCert(raw); e != nil {
			return nil, e
		}
	}
	registry, err := loadDirectoryRegistry(a.sourceConfig.PKIDir)
	if err != nil {
		return nil, err
	}
	for slot, record := range registry.Issuers {
		raw, e := readRegularFileNoSymlink(filepath.Join(a.sourceConfig.PKIDir, "issuers", slot, "issuing.crt"))
		if e != nil {
			return nil, e
		}
		cert, e := ParseSingleCertificatePEM(raw)
		if e != nil || CertDERFingerprint(cert) != record.CertSHA256 {
			return nil, ErrInvalidConfig
		}
		if err = appendCert(raw); err != nil {
			return nil, err
		}
	}
	if len(keys) < 2 {
		return nil, ErrInvalidConfig
	}
	return keys, nil
}

// WithProvisioningInventory holds the managed PKI shared gate across an offline
// configuration trust decision. Issuer/root changes use the exclusive gate.
func (a *IssuingAuthority) WithProvisioningInventory(fn func() error) error {
	if !a.Managed() {
		return ErrInvalidConfig
	}
	release, err := lockPKIDirectoryShared(a.sourceConfig.PKIDir)
	if err != nil {
		return err
	}
	defer release()
	return fn()
}
