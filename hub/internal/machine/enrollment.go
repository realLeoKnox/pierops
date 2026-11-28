package machine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"time"

	"github.com/komari-monitor/komari/database/models"
	enroll "github.com/komari-monitor/komari/internal/enrollment"
	"github.com/komari-monitor/komari/internal/pki"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ConfigureEnrollment is called during bootstrap, before serving requests.
func (s *Service) ConfigureEnrollment(publicKey func() (string, string, bool)) error {
	service, err := enroll.NewService(s.db, s.pki, publicKey)
	if err != nil {
		return err
	}
	service.SetLifecycleHooks(&enroll.LifecycleHooks{ValidateMigration: s.validateMigrationTx, RecordIssued: s.recordEnrollmentTx})
	s.gate.Lock()
	s.enrollment = service
	s.publicKey = publicKey
	s.gate.Unlock()
	return nil
}
func (s *Service) Enrollment() *enroll.Service {
	s.gate.RLock()
	defer s.gate.RUnlock()
	return s.enrollment
}
func (s *Service) validateMigrationTx(tx *gorm.DB, grant enroll.EnrollmentGrant, now time.Time) error {
	mode, err := s.modeAndFenceTx(tx, grant.NodeUUID)
	if err != nil {
		return err
	}
	if mode.Mode != ModeMigrationPending || mode.PendingGrantID != grant.GrantID {
		return ErrDenied
	}
	var client models.Client
	if err = tx.Select("uuid").Where("uuid = ?", grant.NodeUUID).First(&client).Error; err != nil {
		return ErrDenied
	}
	return nil
}
func (s *Service) recordEnrollmentTx(tx *gorm.DB, grant enroll.EnrollmentGrant, issued *pki.IssuedCertificate, now time.Time) error {
	mode, err := s.modeAndFenceTx(tx, grant.NodeUUID)
	if err != nil {
		return err
	}
	if issued.NodeUUID != grant.NodeUUID {
		return ErrDenied
	}
	if grant.EnrollmentPurpose == enroll.PurposeMigrationReserved {
		if err = s.validateMigrationTx(tx, grant, now); err != nil {
			return err
		}
	} else {
		if mode.Mode != ModeLegacy {
			return ErrDenied
		}
		var count int64
		if err = tx.Model(&models.Client{}).Where("uuid = ?", grant.NodeUUID).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return ErrDenied
		}
	}
	mode.Mode = ModeMigrationPending
	mode.PendingGrantID = grant.GrantID
	mode.UpdatedAt = now
	if err = tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&mode).Error; err != nil {
		return err
	}
	return s.auditTx(tx, grant.NodeUUID, "agent:"+grant.NodeUUID, "enrollment.awaiting_mtls", issued.SerialNumber, now)
}
func (s *Service) StartMigration(ctx context.Context, node, actor string, now time.Time) (*enroll.CreatedGrant, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	s.authorization.Lock()
	defer s.authorization.Unlock()
	s.gate.Lock()
	defer s.gate.Unlock()
	if s.enrollment == nil || !s.enrollment.Enabled() {
		return nil, ErrDenied
	}
	release, err := lockFile(s.fence.root)
	if err != nil {
		return nil, err
	}
	defer release()
	var created *enroll.CreatedGrant
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		mode, err := s.modeAndFenceTx(tx, node)
		if err != nil {
			return err
		}
		if mode.Mode != ModeLegacy && mode.Mode != ModeMigrationPending {
			return ErrDenied
		}
		if mode.PendingGrantID != "" {
			var previous enroll.EnrollmentGrant
			if err = tx.Where("grant_id = ?", mode.PendingGrantID).First(&previous).Error; err != nil {
				return ErrDenied
			}
			switch previous.Status {
			case enroll.GrantStatusPending:
				if now.Before(previous.ExpiresAt) {
					return ErrDenied
				}
				if err = tx.Model(&previous).Update("status", enroll.GrantStatusExpired).Error; err != nil {
					return err
				}
			case enroll.GrantStatusConsumed:
				// Explicitly revoke a consumed certificate before authorizing a new
				// migration key. A lost response is normally recovered with its old key.
				var cert pki.NodeCertificate
				if err = tx.Where("serial_number = ?", previous.IssuedCertificateSerial).First(&cert).Error; err != nil || cert.Status != pki.CertStatusRevoked {
					return ErrDenied
				}
			case enroll.GrantStatusExpired, enroll.GrantStatusRevoked:
			default:
				return ErrDenied
			}
		}
		created, err = s.enrollment.CreateMigrationGrantTx(tx, node, enroll.CreateGrantRequest{CreatedBy: actor, Now: now})
		if err != nil {
			return err
		}
		mode.Mode = ModeMigrationPending
		mode.PendingGrantID = created.Grant.GrantID
		mode.UpdatedAt = now
		if err = tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&mode).Error; err != nil {
			return err
		}
		return s.auditTx(tx, node, actor, "migration.start", created.Grant.GrantID, now)
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}
func (s *Service) ensureClientTx(tx *gorm.DB, node string) error {
	var client models.Client
	err := tx.Select("uuid").Where("uuid = ?", node).First(&client).Error
	if err == nil {
		return nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	var grant enroll.EnrollmentGrant
	if err = tx.Where("node_uuid = ? AND enrollment_purpose = ? AND status = ?", node, enroll.PurposeNewNode, enroll.GrantStatusConsumed).First(&grant).Error; err != nil {
		return ErrDenied
	}
	var entropy [32]byte
	if _, err = rand.Read(entropy[:]); err != nil {
		return err
	}
	// The schema retains its unique non-null legacy token column. This random
	// tombstone is never returned or accepted: the durable mode is mtls_only.
	return tx.Create(&models.Client{UUID: node, Name: grant.NodeName, Token: "mtls-disabled-" + hex.EncodeToString(entropy[:]), CreatedAt: time.Now().UTC()}).Error
}
func (s *Service) Confirm(ctx context.Context, chain []byte, now time.Time) (*pki.VerifiedIdentity, error) {
	if s.pki == nil || !s.pki.Enabled() {
		return nil, ErrDenied
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	s.authorization.Lock()
	s.gate.Lock()
	changed := false
	node, serial := "", ""
	hook := s.onChange
	defer func() {
		s.gate.Unlock()
		s.authorization.Unlock()
		if changed && hook != nil {
			hook(node, serial)
		}
	}()
	release, err := lockFile(s.fence.root)
	if err != nil {
		return nil, err
	}
	defer release()
	var verified *pki.VerifiedIdentity
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		verified, err = s.pki.VerifyRegisteredClientCertificateTx(tx, chain, now)
		if err != nil {
			return err
		}
		node, serial = verified.NodeUUID, verified.SerialNumber
		mode, err := s.modeAndFenceTx(tx, node)
		if err != nil {
			return err
		}
		if err = s.checkRetirement(node, serial, now); err != nil {
			return err
		}
		if mode.Mode == ModeMTLSOnly {
			if err = s.confirmRenewalTx(tx, verified, now); err != nil {
				return err
			}
			return s.ensureClientTx(tx, node)
		}
		var grant enroll.EnrollmentGrant
		if err = tx.Where("node_uuid = ? AND issued_certificate_serial = ? AND status = ?", node, serial, enroll.GrantStatusConsumed).First(&grant).Error; err != nil {
			return ErrDenied
		}
		if mode.Mode == ModeMigrationPending {
			if mode.PendingGrantID != grant.GrantID {
				return ErrDenied
			}
		} else if mode.Mode == ModeLegacy && grant.EnrollmentPurpose == enroll.PurposeNewNode {
			var count int64
			if err = tx.Model(&models.Client{}).Where("uuid = ?", node).Count(&count).Error; err != nil {
				return err
			}
			if count != 0 {
				return ErrDenied
			}
		} else {
			return ErrDenied
		}
		if err = s.ensureClientTx(tx, node); err != nil {
			return err
		}
		// Mark changed before the fence write: even an indeterminate DB failure
		// triggers connection cleanup because a restrictive fence may be durable.
		changed = true
		return s.transitionTx(tx, mode, ModeMTLSOnly, "agent:"+node, "first authenticated mTLS confirmation", now)
	})
	if err != nil {
		return nil, err
	}
	return verified, nil
}
