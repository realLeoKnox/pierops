package pki

import (
	"encoding/pem"
	"time"

	"gorm.io/gorm"
)

// RegisteredCertificateMaterialTx returns the original positively registered
// leaf and its actual currently allowlisted issuer. It never issues a new
// certificate, opens a second DB connection, or starts a nested transaction.
func (s *Service) RegisteredCertificateMaterialTx(tx *gorm.DB, node, serial string, now time.Time) (*IssuedCertificate, []byte, error) {
	if !s.Enabled() || tx == nil {
		return nil, nil, ErrDisabled
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	authority, err := s.authority.Current(now)
	if err != nil {
		return nil, nil, err
	}
	var rec NodeCertificate
	if err := tx.Where("node_uuid = ? AND serial_number = ?", node, serial).First(&rec).Error; err != nil {
		return nil, nil, ErrUnregisteredCertificate
	}
	leaf, err := ParseSingleCertificatePEM([]byte(rec.CertificatePEM))
	if err != nil {
		return nil, nil, err
	}
	if CertDERFingerprint(leaf) != rec.CertFingerprint {
		return nil, nil, ErrInvalidClientCert
	}
	var issuerPEM []byte
	for _, issuer := range authority.intermediateCerts {
		if AuthorityID(issuer) != rec.IssuingCAID || leaf.CheckSignatureFrom(issuer) != nil {
			continue
		}
		if _, ok := authority.allowedIssuingDERs[CertDERFingerprint(issuer)]; !ok {
			continue
		}
		issuerPEM = pem.EncodeToMemory(&pem.Block{Type: pemTypeCertificate, Bytes: issuer.Raw})
		break
	}
	if len(issuerPEM) == 0 {
		return nil, nil, ErrIssuerRevoked
	}
	chain := append([]byte(rec.CertificatePEM), issuerPEM...)
	verified, err := s.verifyRegisteredSnapshotTx(tx, authority, chain, now)
	if err != nil {
		return nil, nil, err
	}
	return &IssuedCertificate{NodeUUID: verified.NodeUUID, TrustDomain: verified.TrustDomain, URISAN: verified.URISAN, SerialNumber: verified.SerialNumber, PublicKeyFingerprint: verified.PublicKeyFingerprint, CertFingerprint: verified.CertFingerprint, IssuingCAID: verified.IssuingCAID, IssuedAt: rec.IssuedAt, NotBefore: verified.NotBefore, NotAfter: verified.NotAfter, CertificatePEM: []byte(rec.CertificatePEM), ChainPEM: chain}, authority.ClientTrustRootsPEM(), nil
}
