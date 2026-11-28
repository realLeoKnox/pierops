package pki

import (
	"errors"
	"os"

	"gorm.io/gorm"
)

// CheckNodeIdentityStateTx also protects pre-migration monitoring connections
// when an administrator revokes/freezes an already registered PKI identity.
// An absent identity does not manufacture PKI enrollment for a legacy node.
func (s *Service) CheckNodeIdentityStateTx(tx *gorm.DB, node string) error {
	if s == nil || tx == nil {
		return ErrDisabled
	}
	var record NodeIdentity
	err := tx.Where("node_uuid = ?", node).First(&record).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if err == nil && (record.Status != IdentityStatusActive || record.RevokedAt != nil) {
		return ErrIdentityRevoked
	}
	if s.authority != nil && s.authority.revocationLedgerPath != "" {
		ledger, err := loadRevocationLedger(s.authority.revocationLedgerPath)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if ledger != nil {
			if _, revoked := ledger.RevokedIdentities[node]; revoked {
				return ErrIdentityRevoked
			}
		} else {
			seq, err := readDBWatermark(tx)
			if err != nil {
				return err
			}
			if seq != 0 {
				return ErrRevocationIntegrityLost
			}
		}
	}
	return nil
}
