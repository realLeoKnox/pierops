package machine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"regexp"
	"strings"
	"time"

	enroll "github.com/komari-monitor/komari/internal/enrollment"
	"github.com/komari-monitor/komari/internal/pki"
	"gorm.io/gorm"
)

const RenewalOverlap = 5 * time.Minute
const renewalIssued = "issued"
const renewalConfirmed = "confirmed"
const renewalRetired = "retired"

var ErrRenewal = errors.New("certificate renewal request rejected")
var renewalIDRE = regexp.MustCompile(`^[A-Za-z0-9._:-]{8,128}$`)

type Renewal struct {
	ID             uint       `gorm:"primaryKey" json:"id"`
	NodeUUID       string     `gorm:"uniqueIndex:idx_machine_renewal_request;index" json:"node_uuid"`
	RequestID      string     `gorm:"uniqueIndex:idx_machine_renewal_request" json:"request_id"`
	CSRFP          string     `json:"csr_fingerprint"`
	PreviousSerial string     `gorm:"index" json:"previous_serial"`
	NewSerial      string     `gorm:"uniqueIndex" json:"new_serial"`
	State          string     `gorm:"index" json:"state"`
	CreatedAt      time.Time  `json:"created_at"`
	RecoveryUntil  time.Time  `json:"recovery_until"`
	ConfirmedAt    *time.Time `json:"confirmed_at,omitempty"`
	RetireAt       *time.Time `gorm:"index" json:"retire_at,omitempty"`
	RetiredAt      *time.Time `json:"retired_at,omitempty"`
}

func (Renewal) TableName() string { return "pki_machine_renewals" }

type RenewalRequest struct {
	RequestID string `json:"request_id"`
	CSRPEM    string `json:"csr_pem"`
}

func (s *Service) checkRetirement(node, serial string, now time.Time) error {
	doc, err := s.fence.read()
	if err != nil {
		return ErrIntegrity
	}
	if entry, ok := doc.Retiring[serial]; ok {
		if entry.NodeUUID != node {
			return ErrIntegrity
		}
		if !now.Before(entry.Deadline) {
			return ErrDenied
		}
	}
	return nil
}
func (s *Service) renewalResultTx(tx *gorm.DB, record Renewal, now time.Time) (*enroll.EnrollmentResult, error) {
	material, _, err := s.pki.RegisteredCertificateMaterialTx(tx, record.NodeUUID, record.NewSerial, now)
	if err != nil {
		return nil, err
	}
	pub, keyID, ok := s.enrollmentPublicKey()
	if !ok {
		return nil, ErrRenewal
	}
	return &enroll.EnrollmentResult{GrantID: "renewal:" + record.RequestID, NodeUUID: material.NodeUUID, TrustDomain: material.TrustDomain, SerialNumber: material.SerialNumber, IssuingCAID: material.IssuingCAID, NotBefore: material.NotBefore, NotAfter: material.NotAfter, RecoveryDeadline: record.RecoveryUntil, CertificatePEM: string(material.CertificatePEM), ChainPEM: string(material.ChainPEM), HubPublicKey: pub, HubKeyID: keyID}, nil
}
func (s *Service) Renew(ctx context.Context, chain []byte, request RenewalRequest, now time.Time) (*enroll.EnrollmentResult, error) {
	if s.pki == nil || !s.pki.Enabled() || !renewalIDRE.MatchString(request.RequestID) {
		return nil, ErrRenewal
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	block, rest := pem.Decode([]byte(request.CSRPEM))
	if block == nil || block.Type != "CERTIFICATE REQUEST" || strings.TrimSpace(string(rest)) != "" || len(request.CSRPEM) > pki.MaxCSRBytes {
		return nil, ErrRenewal
	}
	digest := sha256.Sum256(block.Bytes)
	csrFP := "sha256:" + hex.EncodeToString(digest[:])
	s.renewalMu.Lock()
	defer s.renewalMu.Unlock()
	s.authorization.RLock()
	defer s.authorization.RUnlock()
	var result *enroll.EnrollmentResult
	err := s.pki.WithVerifiedClient(ctx, chain, now, func(verified *pki.VerifiedIdentity) error {
		if err := s.checkRetirement(verified.NodeUUID, verified.SerialNumber, now); err != nil {
			return err
		}
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			mode, err := s.modeAndFenceTx(tx, verified.NodeUUID)
			if err != nil || mode.Mode != ModeMTLSOnly {
				return ErrRenewal
			}
			var previous Renewal
			err = tx.Where("node_uuid = ? AND request_id = ?", verified.NodeUUID, request.RequestID).First(&previous).Error
			if err == nil {
				if previous.PreviousSerial != verified.SerialNumber || previous.CSRFP != csrFP || !now.Before(previous.RecoveryUntil) {
					return ErrRenewal
				}
				result, err = s.renewalResultTx(tx, previous, now)
				return err
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			lifetime := verified.NotAfter.Sub(verified.NotBefore)
			if now.Before(verified.NotBefore.Add(lifetime * 4 / 10)) {
				return ErrRenewal
			}

			// A revoked/expired candidate must not permanently consume the
			// node's issuance slot after an explicit owner recovery. Never
			// discard an unconfirmed candidate that is still valid.
			var waiting []Renewal
			if err = tx.Where("node_uuid = ? AND state IN ?", verified.NodeUUID, []string{renewalIssued, renewalConfirmed}).Find(&waiting).Error; err != nil {
				return err
			}
			for _, candidate := range waiting {
				var cert pki.NodeCertificate
				if err = tx.Where("serial_number = ? AND node_uuid = ?", candidate.NewSerial, verified.NodeUUID).First(&cert).Error; err != nil {
					return ErrIntegrity
				}
				if cert.Status == pki.CertStatusRevoked || !now.Before(cert.NotAfter) {
					if err = tx.Model(&candidate).Update("state", "abandoned").Error; err != nil {
						return err
					}
					if err = s.auditTx(tx, verified.NodeUUID, "internal:renewal", "certificate.renewal_abandoned", candidate.NewSerial, now); err != nil {
						return err
					}
				}
			}
			var pending int64
			if err = tx.Model(&Renewal{}).Where("node_uuid = ? AND state IN ?", verified.NodeUUID, []string{renewalIssued, renewalConfirmed}).Count(&pending).Error; err != nil {
				return err
			}
			if pending != 0 {
				return ErrRenewal
			}
			doc, err := s.fence.read()
			if err != nil {
				return ErrIntegrity
			}
			for _, retiring := range doc.Retiring {
				if retiring.NodeUUID == verified.NodeUUID {
					return ErrRenewal
				}
			}
			minimum := lifetime / 4
			if minimum > 6*time.Hour {
				minimum = 6 * time.Hour
			}
			if minimum < 15*time.Second {
				minimum = 15 * time.Second
			}
			var recent int64
			if err = tx.Model(&Renewal{}).Where("node_uuid = ? AND created_at > ?", verified.NodeUUID, now.Add(-minimum)).Count(&recent).Error; err != nil {
				return err
			}
			if recent != 0 {
				return ErrRenewal
			}
			var identity pki.NodeIdentity
			if err = tx.Where("node_uuid = ?", verified.NodeUUID).First(&identity).Error; err != nil || identity.ActiveSerial != verified.SerialNumber {
				return ErrRenewal
			}
			csr, err := pki.ValidateNodeCSR([]byte(request.CSRPEM), verified.TrustDomain, verified.NodeUUID)
			if err != nil || csr.PublicKeyFingerprint == verified.PublicKeyFingerprint {
				return ErrRenewal
			}
			issued, err := s.pki.IssueAndRegisterTx(tx, pki.IssueAndRegisterRequest{NodeUUID: verified.NodeUUID, CSRPEM: []byte(request.CSRPEM), ClampToCA: true, Actor: "agent:" + verified.NodeUUID, AuditRef: "renew-" + request.RequestID, Now: now})
			if err != nil {
				return err
			}
			record := Renewal{NodeUUID: verified.NodeUUID, RequestID: request.RequestID, CSRFP: csrFP, PreviousSerial: verified.SerialNumber, NewSerial: issued.SerialNumber, State: renewalIssued, CreatedAt: now, RecoveryUntil: verified.NotAfter}
			if err = tx.Create(&record).Error; err != nil {
				return err
			}
			if err = s.auditTx(tx, verified.NodeUUID, "agent:"+verified.NodeUUID, "certificate.renewal_issue", request.RequestID, now); err != nil {
				return err
			}
			result, err = s.renewalResultTx(tx, record, now)
			return err
		})
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
func (s *Service) confirmRenewalTx(tx *gorm.DB, verified *pki.VerifiedIdentity, now time.Time) error {
	var record Renewal
	err := tx.Where("node_uuid = ? AND new_serial = ?", verified.NodeUUID, verified.SerialNumber).First(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if record.State == renewalConfirmed || record.State == renewalRetired {
		return nil
	}
	if record.State != renewalIssued {
		return ErrRenewal
	}
	var previous pki.NodeCertificate
	if err = tx.Where("serial_number = ?", record.PreviousSerial).First(&previous).Error; err != nil {
		return err
	}
	deadline := now.Add(RenewalOverlap)
	if deadline.After(previous.NotAfter) {
		deadline = previous.NotAfter
	}
	// Confirm owns both the mode gate and fence OS lock. Persist the old serial
	// deadline independently of SQLite before acknowledging the new certificate.
	doc, err := s.fence.read()
	if err != nil {
		return ErrIntegrity
	}
	if entry, ok := doc.Retiring[record.PreviousSerial]; ok {
		if entry.NodeUUID != record.NodeUUID || entry.NewSerial != record.NewSerial || entry.RequestID != record.RequestID {
			return ErrIntegrity
		}
		deadline = entry.Deadline
	} else {
		doc.Sequence++
		doc.Retiring[record.PreviousSerial] = retirementEntry{NodeUUID: record.NodeUUID, OldSerial: record.PreviousSerial, NewSerial: record.NewSerial, RequestID: record.RequestID, Deadline: deadline}
		if err = s.fence.save(doc); err != nil {
			return err
		}
	}
	if err = tx.Model(&record).Updates(map[string]any{"state": renewalConfirmed, "confirmed_at": now, "retire_at": deadline}).Error; err != nil {
		return err
	}
	if err = tx.Model(&NodeMode{}).Where("node_uuid = ?", verified.NodeUUID).Update("last_renewed_at", now).Error; err != nil {
		return err
	}
	return s.auditTx(tx, verified.NodeUUID, "agent:"+verified.NodeUUID, "certificate.renewal_confirm", record.NewSerial, now)
}
func (s *Service) RetireDueRenewals(ctx context.Context, now time.Time) error {
	if s.pki == nil || !s.pki.Enabled() {
		return nil
	}
	s.renewalMu.Lock()
	defer s.renewalMu.Unlock()
	doc, err := s.fence.read()
	if err != nil {
		return ErrIntegrity
	}
	for serial, entry := range doc.Retiring {
		if now.Before(entry.Deadline) {
			continue
		}
		if err = s.pki.RevokeCertificate(ctx, serial, "internal:renewal", "certificate rotation overlap ended", "renew-retire-"+entry.RequestID, now); err != nil {
			return err
		}
		s.CloseSerialConnections(entry.NodeUUID, serial)
		if err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := tx.Model(&Renewal{}).Where("node_uuid = ? AND previous_serial = ?", entry.NodeUUID, serial).Updates(map[string]any{"state": renewalRetired, "retired_at": now}).Error; err != nil {
				return err
			}
			return s.auditTx(tx, entry.NodeUUID, "internal:renewal", "certificate.renewal_retire", serial, now)
		}); err != nil {
			return err
		}
		release, err := lockFile(s.fence.root)
		if err != nil {
			return err
		}
		latest, err := s.fence.read()
		if err == nil {
			delete(latest.Retiring, serial)
			err = s.fence.save(latest)
		}
		release()
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) enrollmentPublicKey() (string, string, bool) {
	if s.publicKey == nil {
		return "", "", false
	}
	return s.publicKey()
}
