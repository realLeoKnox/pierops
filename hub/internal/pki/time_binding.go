package pki

import (
	"fmt"
	"time"

	"gorm.io/gorm"
)

// Older issuance stored pre-encoding nanoseconds, although ASN.1 X.509 time
// encodes seconds. Repair only that exact precision loss, after full DER and
// serial binding. Other metadata mismatches remain rejected by verification.
func normalizeLegacyCertificateTimes(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var records []NodeCertificate
		return tx.Model(&NodeCertificate{}).FindInBatches(&records, 100, func(batch *gorm.DB, _ int) error {
			for _, rec := range records {
				if rec.NotBefore.Nanosecond() == 0 && rec.NotAfter.Nanosecond() == 0 {
					continue
				}
				cert, err := ParseSingleCertificatePEM([]byte(rec.CertificatePEM))
				if err != nil || CertDERFingerprint(cert) != rec.CertFingerprint || CanonicalSerialHex(cert.SerialNumber) != rec.SerialNumber || !rec.NotBefore.UTC().Truncate(time.Second).Equal(cert.NotBefore) || !rec.NotAfter.UTC().Truncate(time.Second).Equal(cert.NotAfter) {
					continue
				}
				result := tx.Model(&NodeCertificate{}).Where("id = ? AND cert_fingerprint = ? AND not_before = ? AND not_after = ?", rec.ID, rec.CertFingerprint, rec.NotBefore, rec.NotAfter).Updates(map[string]any{"not_before": cert.NotBefore, "not_after": cert.NotAfter})
				if result.Error != nil {
					return result.Error
				}
				if result.RowsAffected != 1 {
					return fmt.Errorf("certificate timestamp migration raced with another update")
				}
				if err := tx.Create(&IdentityAuditEvent{AuditRef: fmt.Sprintf("pki-time-migration-%d", rec.ID), Actor: "internal:migration", EventType: "cert.metadata_precision", NodeUUID: rec.NodeUUID, SerialNumber: rec.SerialNumber, IssuingCAID: rec.IssuingCAID, Outcome: "ok", Detail: "normalized X.509 encoded timestamp precision; certificate DER unchanged", CreatedAt: time.Now().UTC()}).Error; err != nil {
					return err
				}
			}
			return nil
		}).Error
	})
}
