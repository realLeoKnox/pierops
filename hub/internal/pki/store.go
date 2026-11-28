package pki

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
)

const (
	IdentityStatusActive    = "active"
	IdentityStatusSuspended = "suspended"
	IdentityStatusRevoked   = "revoked"

	CertStatusActive  = "active"
	CertStatusRevoked = "revoked"
	CertStatusExpired = "expired"
)

// NodeIdentity persists the immutable machine identity binding in SQLite.
// No private keys, enrollment secrets, or tokens are ever stored here.
type NodeIdentity struct {
	NodeUUID       string     `gorm:"primaryKey;type:varchar(64)" json:"node_uuid"`
	TrustDomain    string     `gorm:"type:varchar(128);not null" json:"trust_domain"`
	Status         string     `gorm:"type:varchar(24);index;not null" json:"status"`
	ActiveSerial   string     `gorm:"type:varchar(64);index" json:"active_serial,omitempty"`
	ActivePubKeyFP string     `gorm:"type:varchar(96)" json:"active_public_key_fingerprint,omitempty"`
	RevokedAt      *time.Time `json:"revoked_at,omitempty"`
	RevokeReason   string     `gorm:"type:varchar(255)" json:"revoke_reason,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

func (NodeIdentity) TableName() string { return "pki_node_identities" }

// NodeCertificate records every issued X.509 client certificate for positive
// allowlist verification, audit attribution, and revocation across restarts.
type NodeCertificate struct {
	ID                   uint       `gorm:"primaryKey" json:"id"`
	SerialNumber         string     `gorm:"type:varchar(64);uniqueIndex;not null" json:"serial_number"`
	NodeUUID             string     `gorm:"type:varchar(64);index;not null" json:"node_uuid"`
	TrustDomain          string     `gorm:"type:varchar(128);not null" json:"trust_domain"`
	URISAN               string     `gorm:"type:varchar(255);not null" json:"uri_san"`
	PublicKeyFingerprint string     `gorm:"type:varchar(96);index;not null" json:"public_key_fingerprint"`
	IssuingCAID          string     `gorm:"type:varchar(64);index;not null" json:"issuing_ca_id"`
	IssuedAt             time.Time  `gorm:"not null" json:"issued_at"`
	NotBefore            time.Time  `gorm:"not null" json:"not_before"`
	NotAfter             time.Time  `gorm:"index;not null" json:"not_after"`
	Status               string     `gorm:"type:varchar(24);index;not null" json:"status"`
	RevokedAt            *time.Time `json:"revoked_at,omitempty"`
	RevokeReason         string     `gorm:"type:varchar(255)" json:"revoke_reason,omitempty"`
	AuditRef             string     `gorm:"type:varchar(128);index" json:"audit_ref,omitempty"`
	Actor                string     `gorm:"type:varchar(128)" json:"actor,omitempty"`
	CertificatePEM       string     `gorm:"type:text;not null" json:"certificate_pem"`
	CreatedAt            time.Time  `json:"created_at"`
	UpdatedAt            time.Time  `json:"updated_at"`
}

func (NodeCertificate) TableName() string { return "pki_node_certificates" }

// IdentityAuditEvent stores secret-free PKI issuance and revocation events.
type IdentityAuditEvent struct {
	ID           uint      `gorm:"primaryKey" json:"id"`
	AuditRef     string    `gorm:"type:varchar(128);index;not null" json:"audit_ref"`
	Actor        string    `gorm:"type:varchar(128);not null" json:"actor"`
	EventType    string    `gorm:"type:varchar(48);index;not null" json:"event_type"`
	NodeUUID     string    `gorm:"type:varchar(64);index" json:"node_uuid,omitempty"`
	SerialNumber string    `gorm:"type:varchar(64);index" json:"serial_number,omitempty"`
	IssuingCAID  string    `gorm:"type:varchar(64)" json:"issuing_ca_id,omitempty"`
	Outcome      string    `gorm:"type:varchar(24);not null" json:"outcome"`
	Detail       string    `gorm:"type:varchar(512)" json:"detail,omitempty"`
	CreatedAt    time.Time `gorm:"index;not null" json:"created_at"`
}

func (IdentityAuditEvent) TableName() string { return "pki_identity_audits" }

// IssueAndRegisterRequest specifies an internal controlled issuance transaction.
type IssueAndRegisterRequest struct {
	NodeUUID  string
	CSRPEM    []byte
	TTL       time.Duration
	ClampToCA bool
	Actor     string
	AuditRef  string
	Now       time.Time
}

// Service coordinates SQLite persistence and optional online IssuingAuthority.
// When `authority == nil`, PKI is safely disabled without affecting Hub startup.
type Service struct {
	db        *gorm.DB
	authority *IssuingAuthority
	mu        sync.Mutex
}

// NewService migrates PKI registry tables and binds the optional IssuingAuthority.
func NewService(db *gorm.DB, authority *IssuingAuthority) (*Service, error) {
	if db == nil {
		return nil, errors.New("nil database for PKI service")
	}
	if err := db.AutoMigrate(&NodeIdentity{}, &NodeCertificate{}, &IdentityAuditEvent{}); err != nil {
		return nil, fmt.Errorf("migrate PKI tables: %w", err)
	}
	return &Service{
		db:        db,
		authority: authority,
	}, nil
}

// InitFromEnv initializes the Hub PKI Service from environment variables.
//   - Unconfigured: returns a disabled `*Service` (`svc.Enabled() == false`) and `nil` error;
//     Hub never auto-generates a Root CA or Issuing CA.
//   - Configured: validates Issuing CA files, `0600` permissions, symlink safety,
//     Root CA online exclusion, and separation from `forbiddenTicketPubKey`;
//     any error fails closed and aborts startup.
func InitFromEnv(db *gorm.DB, forbiddenTicketPubKey ed25519.PublicKey) (*Service, error) {
	cfg, configured, err := ConfigFromEnv(forbiddenTicketPubKey)
	if err != nil {
		return nil, err
	}
	if !configured {
		svc, sErr := NewService(db, nil)
		if sErr != nil {
			return nil, sErr
		}
		setDefaultService(svc)
		return svc, nil
	}
	auth, err := LoadIssuingAuthority(cfg, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	svc, err := NewService(db, auth)
	if err != nil {
		return nil, err
	}
	setDefaultService(svc)
	return svc, nil
}

func (s *Service) Enabled() bool {
	return s != nil && s.authority != nil
}

func (s *Service) Authority() *IssuingAuthority {
	if s == nil {
		return nil
	}
	return s.authority
}

// IssueAndRegister validates the CSR, checks identity/key-uniqueness rules,
// signs the short-lived leaf certificate, and atomically records `NodeIdentity`,
// `NodeCertificate`, and `IdentityAuditEvent` in SQLite.
//
// Fail-closed persistence guarantee: if the database transaction fails for ANY
// reason (e.g. duplicate serial, identity conflict, or I/O failure), the signed
// certificate bytes in memory are discarded and NEVER returned to the caller.
func (s *Service) IssueAndRegister(ctx context.Context, req IssueAndRegisterRequest) (*IssuedCertificate, error) {
	if !s.Enabled() {
		return nil, ErrDisabled
	}
	now := req.Now.UTC()
	if req.Now.IsZero() {
		now = time.Now().UTC()
	}
	actor := strings.TrimSpace(req.Actor)
	if actor == "" {
		actor = "internal"
	}
	auditRef := strings.TrimSpace(req.AuditRef)
	if auditRef == "" {
		auditRef = fmt.Sprintf("pki-%d", now.UnixNano())
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	nodeID, err := ValidateNodeUUID(req.NodeUUID)
	if err != nil {
		s.recordRejectedAudit(ctx, auditRef, actor, "cert.issue_failed", req.NodeUUID, "", err.Error(), now)
		return nil, err
	}
	validatedCSR, err := ValidateNodeCSR(req.CSRPEM, s.authority.TrustDomain(), nodeID)
	if err != nil {
		s.recordRejectedAudit(ctx, auditRef, actor, "cert.issue_failed", nodeID, "", err.Error(), now)
		return nil, err
	}

	var result *IssuedCertificate
	txErr := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing NodeIdentity
		findErr := tx.Where("node_uuid = ?", nodeID).First(&existing).Error
		if findErr != nil && !errors.Is(findErr, gorm.ErrRecordNotFound) {
			return findErr
		}
		if findErr == nil {
			if existing.TrustDomain != s.authority.TrustDomain() {
				return ErrIdentityConflict
			}
			if existing.Status != IdentityStatusActive || existing.RevokedAt != nil {
				return ErrIdentityRevoked
			}
		}

		// Prevent two distinct node identities from binding the same Ed25519 public key.
		var crossCount int64
		if err := tx.Model(&NodeCertificate{}).
			Where("public_key_fingerprint = ? AND node_uuid <> ?", validatedCSR.PublicKeyFingerprint, nodeID).
			Count(&crossCount).Error; err != nil {
			return err
		}
		if crossCount > 0 {
			return ErrCrossNodeKeyReuse
		}

		issued, iErr := s.authority.IssueNodeCertificate(IssueRequest{
			NodeUUID:  nodeID,
			CSRPEM:    req.CSRPEM,
			TTL:       req.TTL,
			ClampToCA: req.ClampToCA,
			Now:       now,
		})
		if iErr != nil {
			return iErr
		}

		certRec := NodeCertificate{
			SerialNumber:         issued.SerialNumber,
			NodeUUID:             issued.NodeUUID,
			TrustDomain:          issued.TrustDomain,
			URISAN:               issued.URISAN,
			PublicKeyFingerprint: issued.PublicKeyFingerprint,
			IssuingCAID:          issued.IssuingCAID,
			IssuedAt:             issued.IssuedAt,
			NotBefore:            issued.NotBefore,
			NotAfter:             issued.NotAfter,
			Status:               CertStatusActive,
			AuditRef:             auditRef,
			Actor:                actor,
			CertificatePEM:       string(issued.CertificatePEM),
		}
		if err := tx.Create(&certRec).Error; err != nil {
			return fmt.Errorf("register node certificate: %w", err)
		}

		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			idRec := NodeIdentity{
				NodeUUID:       issued.NodeUUID,
				TrustDomain:    issued.TrustDomain,
				Status:         IdentityStatusActive,
				ActiveSerial:   issued.SerialNumber,
				ActivePubKeyFP: issued.PublicKeyFingerprint,
			}
			if err := tx.Create(&idRec).Error; err != nil {
				return fmt.Errorf("register node identity: %w", err)
			}
		} else {
			if err := tx.Model(&NodeIdentity{}).
				Where("node_uuid = ?", issued.NodeUUID).
				Updates(map[string]any{
					"active_serial":     issued.SerialNumber,
					"active_pub_key_fp": issued.PublicKeyFingerprint,
					"updated_at":        now,
				}).Error; err != nil {
				return fmt.Errorf("update node identity: %w", err)
			}
		}

		auditRec := IdentityAuditEvent{
			AuditRef:     auditRef,
			Actor:        actor,
			EventType:    "cert.issue",
			NodeUUID:     issued.NodeUUID,
			SerialNumber: issued.SerialNumber,
			IssuingCAID:  issued.IssuingCAID,
			Outcome:      "ok",
			Detail:       fmt.Sprintf("uri=%s not_after=%s", issued.URISAN, issued.NotAfter.Format(time.RFC3339)),
			CreatedAt:    now,
		}
		if err := tx.Create(&auditRec).Error; err != nil {
			return fmt.Errorf("record PKI audit event: %w", err)
		}

		result = issued
		return nil
	})
	if txErr != nil {
		// Never return an unrecorded certificate if DB registration failed!
		result = nil
		return nil, txErr
	}
	return result, nil
}

// RevokeCertificate revokes a specific certificate serial number and records an audit event.
func (s *Service) RevokeCertificate(ctx context.Context, serialNumber, actor, reason, auditRef string, now time.Time) error {
	if s == nil || s.db == nil {
		return ErrDisabled
	}
	serial := strings.ToLower(strings.TrimSpace(serialNumber))
	if serial == "" {
		return errors.New("serial_number is required")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	if strings.TrimSpace(actor) == "" {
		actor = "internal"
	}
	if strings.TrimSpace(reason) == "" {
		reason = "unspecified"
	}
	if strings.TrimSpace(auditRef) == "" {
		auditRef = fmt.Sprintf("pki-rev-%d", now.UnixNano())
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var cert NodeCertificate
		if err := tx.Where("serial_number = ?", serial).First(&cert).Error; err != nil {
			return err
		}
		if cert.Status != CertStatusRevoked {
			if err := tx.Model(&NodeCertificate{}).
				Where("serial_number = ?", serial).
				Updates(map[string]any{
					"status":        CertStatusRevoked,
					"revoked_at":    &now,
					"revoke_reason": reason,
					"updated_at":    now,
				}).Error; err != nil {
				return err
			}
		}
		return tx.Create(&IdentityAuditEvent{
			AuditRef:     auditRef,
			Actor:        actor,
			EventType:    "cert.revoke",
			NodeUUID:     cert.NodeUUID,
			SerialNumber: cert.SerialNumber,
			IssuingCAID:  cert.IssuingCAID,
			Outcome:      "ok",
			Detail:       reason,
			CreatedAt:    now,
		}).Error
	})
}

// RevokeNodeIdentity permanently revokes a node identity and all of its active
// certificates so neither renewal nor existing leaf certs are accepted.
func (s *Service) RevokeNodeIdentity(ctx context.Context, nodeUUID, actor, reason, auditRef string, now time.Time) error {
	if s == nil || s.db == nil {
		return ErrDisabled
	}
	nodeID, err := ValidateNodeUUID(nodeUUID)
	if err != nil {
		return err
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	if strings.TrimSpace(actor) == "" {
		actor = "internal"
	}
	if strings.TrimSpace(reason) == "" {
		reason = "identity_revoked"
	}
	if strings.TrimSpace(auditRef) == "" {
		auditRef = fmt.Sprintf("pki-idrev-%d", now.UnixNano())
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var idRec NodeIdentity
		if err := tx.Where("node_uuid = ?", nodeID).First(&idRec).Error; err != nil {
			return err
		}
		if err := tx.Model(&NodeIdentity{}).
			Where("node_uuid = ?", nodeID).
			Updates(map[string]any{
				"status":        IdentityStatusRevoked,
				"revoked_at":    &now,
				"revoke_reason": reason,
				"updated_at":    now,
			}).Error; err != nil {
			return err
		}
		if err := tx.Model(&NodeCertificate{}).
			Where("node_uuid = ? AND status <> ?", nodeID, CertStatusRevoked).
			Updates(map[string]any{
				"status":        CertStatusRevoked,
				"revoked_at":    &now,
				"revoke_reason": reason,
				"updated_at":    now,
			}).Error; err != nil {
			return err
		}
		return tx.Create(&IdentityAuditEvent{
			AuditRef:  auditRef,
			Actor:     actor,
			EventType: "identity.revoke",
			NodeUUID:  nodeID,
			Outcome:   "ok",
			Detail:    reason,
			CreatedAt: now,
		}).Error
	})
}

// VerifyRegisteredClientCertificate combines cryptographic X.509 chain/SAN/EKU
// validation with positive SQLite allowlist & revocation verification.
// Any certificate missing from SQLite (e.g. after restoring an older backup)
// or marked revoked/suspended fails closed immediately.
func (s *Service) VerifyRegisteredClientCertificate(ctx context.Context, chainPEM []byte, now time.Time) (*VerifiedIdentity, error) {
	if !s.Enabled() {
		return nil, ErrDisabled
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	verified, err := s.authority.VerifyClientCertificatePEM(chainPEM, now)
	if err != nil {
		return nil, err
	}

	var certRec NodeCertificate
	if err := s.db.WithContext(ctx).Where("serial_number = ?", verified.SerialNumber).First(&certRec).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrUnregisteredCertificate
		}
		return nil, err
	}
	if certRec.Status == CertStatusRevoked || certRec.RevokedAt != nil {
		return nil, ErrCertificateRevoked
	}
	if certRec.Status != CertStatusActive {
		return nil, ErrCertificateRevoked
	}
	if certRec.NodeUUID != verified.NodeUUID || certRec.TrustDomain != verified.TrustDomain || certRec.PublicKeyFingerprint != verified.PublicKeyFingerprint {
		return nil, ErrCSRIdentityMismatch
	}

	var idRec NodeIdentity
	if err := s.db.WithContext(ctx).Where("node_uuid = ?", verified.NodeUUID).First(&idRec).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrUnregisteredCertificate
		}
		return nil, err
	}
	if idRec.Status != IdentityStatusActive || idRec.RevokedAt != nil {
		return nil, ErrIdentityRevoked
	}
	return verified, nil
}

func (s *Service) recordRejectedAudit(ctx context.Context, auditRef, actor, eventType, nodeUUID, serial, detail string, now time.Time) {
	if s == nil || s.db == nil {
		return
	}
	if len(detail) > 500 {
		detail = detail[:500]
	}
	_ = s.db.WithContext(ctx).Create(&IdentityAuditEvent{
		AuditRef:     auditRef,
		Actor:        actor,
		EventType:    eventType,
		NodeUUID:     strings.TrimSpace(nodeUUID),
		SerialNumber: serial,
		Outcome:      "rejected",
		Detail:       detail,
		CreatedAt:    now,
	}).Error
}
