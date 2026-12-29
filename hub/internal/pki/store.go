package pki

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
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

	ExpectedCertKeyUsage    = "digital_signature"
	ExpectedCertExtKeyUsage = "client_auth"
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
// allowlist verification, full identity binding, audit attribution, and
// revocation across restarts.
type NodeCertificate struct {
	ID                   uint       `gorm:"primaryKey" json:"id"`
	SerialNumber         string     `gorm:"type:varchar(64);uniqueIndex;not null" json:"serial_number"`
	NodeUUID             string     `gorm:"type:varchar(64);index;not null" json:"node_uuid"`
	TrustDomain          string     `gorm:"type:varchar(128);not null" json:"trust_domain"`
	URISAN               string     `gorm:"type:varchar(255);not null" json:"uri_san"`
	PublicKeyFingerprint string     `gorm:"type:varchar(96);index;not null" json:"public_key_fingerprint"`
	CertFingerprint      string     `gorm:"type:varchar(96);uniqueIndex;not null" json:"cert_fingerprint"`
	IssuingCAID          string     `gorm:"type:varchar(64);index;not null" json:"issuing_ca_id"`
	KeyUsage             string     `gorm:"type:varchar(48);not null" json:"key_usage"`
	ExtKeyUsage          string     `gorm:"type:varchar(48);not null" json:"ext_key_usage"`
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

// RevocationWatermark tracks the monotonic revocation sequence inside SQLite
// so comparing against the external `revocation-ledger.json` detects database
// snapshot rollbacks and missing/tampered external revocation ledgers.
type RevocationWatermark struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	LastSeq   uint64    `gorm:"not null" json:"last_seq"`
	UpdatedAt time.Time `gorm:"not null" json:"updated_at"`
}

func (RevocationWatermark) TableName() string { return "pki_revocation_watermarks" }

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
	if err := db.AutoMigrate(&NodeIdentity{}, &NodeCertificate{}, &IdentityAuditEvent{}, &RevocationWatermark{}); err != nil {
		return nil, fmt.Errorf("migrate PKI tables: %w", err)
	}
	if err := normalizeLegacyCertificateTimes(db); err != nil {
		return nil, fmt.Errorf("migrate certificate timestamp precision: %w", err)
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

func (s *Service) DB() *gorm.DB {
	if s == nil {
		return nil
	}
	return s.db
}

// IssueAndRegister validates the CSR, checks identity/key-uniqueness rules,
// signs the short-lived leaf certificate, and atomically records `NodeIdentity`,
// `NodeCertificate`, and `IdentityAuditEvent` in SQLite.
//
// Fail-closed persistence guarantee: if the database transaction fails for ANY
// reason, the signed certificate bytes in memory are discarded and NEVER
// returned to the caller.
func (s *Service) IssueAndRegister(ctx context.Context, req IssueAndRegisterRequest) (*IssuedCertificate, error) {
	if !s.Enabled() {
		return nil, ErrDisabled
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	var result *IssuedCertificate
	txErr := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		issued, err := s.IssueAndRegisterTx(tx, req)
		if err != nil {
			return err
		}
		result = issued
		return nil
	})
	if txErr != nil {
		result = nil
		return nil, txErr
	}
	return result, nil
}

// IssueAndRegisterTx executes CSR validation, certificate signing, and
// NodeIdentity/NodeCertificate/IdentityAuditEvent persistence inside a
// caller-supplied SQLite transaction (used by P10.3 Enrollment to keep grant
// consumption and certificate registration strictly atomic).
func (s *Service) IssueAndRegisterTx(tx *gorm.DB, req IssueAndRegisterRequest) (*IssuedCertificate, error) {
	if !s.Enabled() {
		return nil, ErrDisabled
	}
	if tx == nil {
		return nil, errors.New("nil transaction")
	}
	now := req.Now.UTC()
	if req.Now.IsZero() {
		now = time.Now().UTC()
	}
	authority, err := s.authority.Current(now)
	if err != nil {
		return nil, err
	}
	actor := strings.TrimSpace(req.Actor)
	if actor == "" {
		actor = "internal"
	}
	auditRef := strings.TrimSpace(req.AuditRef)
	if auditRef == "" {
		auditRef = fmt.Sprintf("pki-%d", now.UnixNano())
	}

	nodeID, err := ValidateNodeUUID(req.NodeUUID)
	if err != nil {
		return nil, err
	}
	validatedCSR, err := ValidateNodeCSR(req.CSRPEM, authority.TrustDomain(), nodeID)
	if err != nil {
		return nil, err
	}

	// Refuse issuance if the external revocation ledger marks this node or issuing CA revoked.
	if authority.revocationLedgerPath != "" {
		ledger, err := checkedRevocationLedgerTx(tx, authority.revocationLedgerPath)
		if err != nil {
			return nil, err
		}
		if ledger != nil {
			if _, rev := ledger.RevokedIdentities[nodeID]; rev {
				return nil, ErrIdentityRevoked
			}
			if _, rev := ledger.RevokedIssuers[authority.IssuingCAID()]; rev {
				return nil, ErrIssuerRevoked
			}
		}
	}

	var existing NodeIdentity
	findErr := tx.Where("node_uuid = ?", nodeID).First(&existing).Error
	if findErr != nil && !errors.Is(findErr, gorm.ErrRecordNotFound) {
		return nil, findErr
	}
	if findErr == nil {
		if existing.TrustDomain != authority.TrustDomain() {
			return nil, ErrIdentityConflict
		}
		if existing.Status != IdentityStatusActive || existing.RevokedAt != nil {
			return nil, ErrIdentityRevoked
		}
	}

	// Prevent two distinct node identities from binding the same Ed25519 public key.
	var crossCount int64
	if err := tx.Model(&NodeCertificate{}).
		Where("public_key_fingerprint = ? AND node_uuid <> ?", validatedCSR.PublicKeyFingerprint, nodeID).
		Count(&crossCount).Error; err != nil {
		return nil, err
	}
	if crossCount > 0 {
		return nil, ErrCrossNodeKeyReuse
	}

	issued, iErr := authority.issueNodeCertificateSnapshot(IssueRequest{
		NodeUUID:  nodeID,
		CSRPEM:    req.CSRPEM,
		TTL:       req.TTL,
		ClampToCA: req.ClampToCA,
		Now:       now,
	})
	if iErr != nil {
		return nil, iErr
	}

	certRec := NodeCertificate{
		SerialNumber:         issued.SerialNumber,
		NodeUUID:             issued.NodeUUID,
		TrustDomain:          issued.TrustDomain,
		URISAN:               issued.URISAN,
		PublicKeyFingerprint: issued.PublicKeyFingerprint,
		CertFingerprint:      issued.CertFingerprint,
		IssuingCAID:          issued.IssuingCAID,
		KeyUsage:             ExpectedCertKeyUsage,
		ExtKeyUsage:          ExpectedCertExtKeyUsage,
		IssuedAt:             issued.IssuedAt,
		NotBefore:            issued.NotBefore,
		NotAfter:             issued.NotAfter,
		Status:               CertStatusActive,
		AuditRef:             auditRef,
		Actor:                actor,
		CertificatePEM:       string(issued.CertificatePEM),
	}
	if err := tx.Create(&certRec).Error; err != nil {
		return nil, fmt.Errorf("register node certificate: %w", err)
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
			return nil, fmt.Errorf("register node identity: %w", err)
		}
	} else {
		if err := tx.Model(&NodeIdentity{}).
			Where("node_uuid = ?", issued.NodeUUID).
			Updates(map[string]any{
				"active_serial":     issued.SerialNumber,
				"active_pub_key_fp": issued.PublicKeyFingerprint,
				"updated_at":        now,
			}).Error; err != nil {
			return nil, fmt.Errorf("update node identity: %w", err)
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
		return nil, fmt.Errorf("record PKI audit event: %w", err)
	}

	return issued, nil
}

// RevokeCertificate revokes a specific certificate serial number, updates the
// monotonic SQLite watermark, and persists the revocation to the external
// `revocation-ledger.json` outside SQLite.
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
	release, err := s.lockManagedRevocationMutation()
	if err != nil {
		return err
	}
	defer release()

	var nodeUUID string
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var cert NodeCertificate
		if err := tx.Where("serial_number = ?", serial).First(&cert).Error; err != nil {
			return err
		}
		nodeUUID = cert.NodeUUID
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
		if _, err := bumpDBWatermarkTx(tx, now); err != nil {
			return err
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
	}); err != nil {
		return err
	}

	return s.appendLedgerRevocation(func(l *RevocationLedger) {
		l.RevokedSerials[serial] = RevokedEntry{
			NodeUUID:  nodeUUID,
			RevokedAt: now,
			Reason:    reason,
		}
	}, now)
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
	release, err := s.lockManagedRevocationMutation()
	if err != nil {
		return err
	}
	defer release()

	var revokedSerials []string
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var idRec NodeIdentity
		if err := tx.Where("node_uuid = ?", nodeID).First(&idRec).Error; err != nil {
			return err
		}
		var certs []NodeCertificate
		if err := tx.Where("node_uuid = ?", nodeID).Find(&certs).Error; err != nil {
			return err
		}
		for _, c := range certs {
			revokedSerials = append(revokedSerials, c.SerialNumber)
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
		if _, err := bumpDBWatermarkTx(tx, now); err != nil {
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
	}); err != nil {
		return err
	}

	return s.appendLedgerRevocation(func(l *RevocationLedger) {
		l.RevokedIdentities[nodeID] = RevokedEntry{
			NodeUUID:  nodeID,
			RevokedAt: now,
			Reason:    reason,
		}
		for _, ser := range revokedSerials {
			l.RevokedSerials[ser] = RevokedEntry{
				NodeUUID:  nodeID,
				RevokedAt: now,
				Reason:    reason,
			}
		}
	}, now)
}

// VerifyRegisteredClientCertificate combines cryptographic X.509 chain/SAN/EKU
// validation, external revocation-ledger anti-rollback checks, and complete
// SQLite certificate identity binding (`SerialNumber`, `NodeUUID`, `TrustDomain`,
// `PublicKeyFingerprint`, `IssuingCAID`, `CertFingerprint`, `NotBefore`,
// `NotAfter`, `KeyUsage`, `ExtKeyUsage`).
func (s *Service) VerifyRegisteredClientCertificate(ctx context.Context, chainPEM []byte, now time.Time) (*VerifiedIdentity, error) {
	if s == nil || s.db == nil {
		return nil, ErrDisabled
	}
	return s.VerifyRegisteredClientCertificateTx(s.db.WithContext(ctx), chainPEM, now)
}

// VerifyRegisteredClientCertificateTx uses the caller's existing transaction.
// In particular recovery never waits for a second SQLite connection while
// holding the sole connection in an issuance/recovery transaction.
func (s *Service) VerifyRegisteredClientCertificateTx(tx *gorm.DB, chainPEM []byte, now time.Time) (*VerifiedIdentity, error) {
	if tx == nil {
		return nil, ErrInvalidConfig
	}

	if !s.Enabled() {
		return nil, ErrDisabled
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	authority, err := s.authority.Current(now)
	if err != nil {
		return nil, err
	}
	return s.verifyRegisteredSnapshotTx(tx, authority, chainPEM, now)
}
func (s *Service) verifyRegisteredSnapshotTx(tx *gorm.DB, authority *IssuingAuthority, chainPEM []byte, now time.Time) (*VerifiedIdentity, error) {
	certs, err := ParseCertificateBundlePEM(chainPEM)
	if err != nil {
		return nil, err
	}
	raw := make([][]byte, len(certs))
	for i, cert := range certs {
		raw[i] = cert.Raw
	}
	verified, err := authority.verifyClientCertificateChainSnapshot(raw, now)
	if err != nil {
		return nil, err
	}

	// Check external revocation ledger and DB rollback watermark FIRST.
	var ledger *RevocationLedger
	if authority.revocationLedgerPath != "" {
		l, lErr := loadRevocationLedger(authority.revocationLedgerPath)
		if lErr != nil && !errors.Is(lErr, os.ErrNotExist) {
			return nil, lErr
		}
		ledger = l
		if ledger != nil {
			if _, rev := ledger.RevokedIssuers[verified.IssuingCAID]; rev {
				return nil, ErrIssuerRevoked
			}
			if _, rev := ledger.RevokedIdentities[verified.NodeUUID]; rev {
				return nil, ErrIdentityRevoked
			}
			if _, rev := ledger.RevokedSerials[verified.SerialNumber]; rev {
				return nil, ErrCertificateRevoked
			}
		}
	}

	dbSeq, wErr := readDBWatermark(tx)
	if wErr != nil {
		return nil, wErr
	}
	if authority.revocationLedgerPath != "" {
		if dbSeq > 0 && ledger == nil {
			// External ledger disappeared while SQLite records prior revocations.
			return nil, fmt.Errorf("%w: external revocation ledger missing", ErrRevocationIntegrityLost)
		}
		if ledger != nil && ledger.LastSeq != dbSeq {
			// SQLite was rolled back to an older snapshot behind the external ledger.
			return nil, fmt.Errorf("%w: database revocation watermark (%d) does not match ledger (%d)", ErrRevocationIntegrityLost, dbSeq, ledger.LastSeq)
		}
	}

	var certRec NodeCertificate
	if err := tx.Where("serial_number = ?", verified.SerialNumber).First(&certRec).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrUnregisteredCertificate
		}
		return nil, err
	}
	if certRec.Status == CertStatusRevoked || certRec.RevokedAt != nil || certRec.Status != CertStatusActive {
		return nil, ErrCertificateRevoked
	}
	if certRec.NodeUUID != verified.NodeUUID ||
		certRec.TrustDomain != verified.TrustDomain ||
		certRec.PublicKeyFingerprint != verified.PublicKeyFingerprint ||
		certRec.IssuingCAID != verified.IssuingCAID ||
		certRec.CertFingerprint != verified.CertFingerprint ||
		!certRec.NotBefore.UTC().Equal(verified.NotBefore.UTC()) ||
		!certRec.NotAfter.UTC().Equal(verified.NotAfter.UTC()) ||
		certRec.KeyUsage != ExpectedCertKeyUsage ||
		certRec.ExtKeyUsage != ExpectedCertExtKeyUsage {
		return nil, fmt.Errorf("%w: registered certificate metadata mismatch", ErrInvalidClientCert)
	}

	var idRec NodeIdentity
	if err := tx.Where("node_uuid = ?", verified.NodeUUID).First(&idRec).Error; err != nil {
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

// ReconcileRevocationsFromLedger replays revocations recorded in the external
// `revocation-ledger.json` into a restored SQLite database and advances the
// SQLite watermark so valid unrevoked certificates can resume cleanly.
func (s *Service) ReconcileRevocationsFromLedger(ctx context.Context, actor, auditRef string, now time.Time) error {
	if !s.Enabled() || s.authority.revocationLedgerPath == "" {
		return ErrDisabled
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	if strings.TrimSpace(actor) == "" {
		actor = "admin"
	}
	if strings.TrimSpace(auditRef) == "" {
		auditRef = fmt.Sprintf("pki-reconcile-%d", now.UnixNano())
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	release, err := s.lockManagedRevocationMutation()
	if err != nil {
		return err
	}
	defer release()

	ledger, err := loadRevocationLedger(s.authority.revocationLedgerPath)
	if err != nil {
		return err
	}
	if ledger == nil {
		return nil
	}

	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for serial, entry := range ledger.RevokedSerials {
			revAt := entry.RevokedAt
			if err := tx.Model(&NodeCertificate{}).
				Where("serial_number = ? AND status <> ?", serial, CertStatusRevoked).
				Updates(map[string]any{
					"status":        CertStatusRevoked,
					"revoked_at":    &revAt,
					"revoke_reason": entry.Reason,
					"updated_at":    now,
				}).Error; err != nil {
				return err
			}
		}
		for nodeID, entry := range ledger.RevokedIdentities {
			revAt := entry.RevokedAt
			if err := tx.Model(&NodeIdentity{}).
				Where("node_uuid = ? AND status <> ?", nodeID, IdentityStatusRevoked).
				Updates(map[string]any{
					"status":        IdentityStatusRevoked,
					"revoked_at":    &revAt,
					"revoke_reason": entry.Reason,
					"updated_at":    now,
				}).Error; err != nil {
				return err
			}
			if err := tx.Model(&NodeCertificate{}).
				Where("node_uuid = ? AND status <> ?", nodeID, CertStatusRevoked).
				Updates(map[string]any{
					"status":        CertStatusRevoked,
					"revoked_at":    &revAt,
					"revoke_reason": entry.Reason,
					"updated_at":    now,
				}).Error; err != nil {
				return err
			}
		}
		if err := setDBWatermarkTx(tx, ledger.LastSeq, now); err != nil {
			return err
		}
		return tx.Create(&IdentityAuditEvent{
			AuditRef:  auditRef,
			Actor:     actor,
			EventType: "revocation.reconcile",
			Outcome:   "ok",
			Detail:    fmt.Sprintf("reconciled ledger seq=%d", ledger.LastSeq),
			CreatedAt: now,
		}).Error
	})
}

// ReestablishRevocationTrust is the explicit admin recovery workflow when the
// external revocation ledger was lost/corrupted and integrity cannot be proven.
// Operators must first rotate/revoke any potentially compromised Issuing CAs
// out-of-band before calling this to rebuild a consistent ledger baseline.
func (s *Service) ReestablishRevocationTrust(ctx context.Context, actor, reason, auditRef string, now time.Time) error {
	if !s.Enabled() || s.authority.revocationLedgerPath == "" {
		return ErrDisabled
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	if strings.TrimSpace(actor) == "" {
		actor = "admin"
	}
	if strings.TrimSpace(reason) == "" {
		reason = "admin_trust_reestablished"
	}
	if strings.TrimSpace(auditRef) == "" {
		auditRef = fmt.Sprintf("pki-reestablish-%d", now.UnixNano())
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	release, err := s.lockManagedRevocationMutation()
	if err != nil {
		return err
	}
	defer release()

	ledger := newEmptyLedger()
	var certs []NodeCertificate
	if err := s.db.WithContext(ctx).Where("status = ?", CertStatusRevoked).Find(&certs).Error; err != nil {
		return err
	}
	for _, c := range certs {
		revAt := now
		if c.RevokedAt != nil {
			revAt = *c.RevokedAt
		}
		ledger.RevokedSerials[c.SerialNumber] = RevokedEntry{
			NodeUUID:  c.NodeUUID,
			RevokedAt: revAt,
			Reason:    c.RevokeReason,
		}
	}
	var ids []NodeIdentity
	if err := s.db.WithContext(ctx).Where("status = ?", IdentityStatusRevoked).Find(&ids).Error; err != nil {
		return err
	}
	for _, id := range ids {
		revAt := now
		if id.RevokedAt != nil {
			revAt = *id.RevokedAt
		}
		ledger.RevokedIdentities[id.NodeUUID] = RevokedEntry{
			NodeUUID:  id.NodeUUID,
			RevokedAt: revAt,
			Reason:    id.RevokeReason,
		}
	}

	dbSeq, err := readDBWatermark(s.db.WithContext(ctx))
	if err != nil {
		return err
	}
	newSeq := dbSeq + 1
	ledger.LastSeq = newSeq
	ledger.UpdatedAt = now
	if err := saveRevocationLedger(s.authority.revocationLedgerPath, ledger); err != nil {
		return err
	}

	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := setDBWatermarkTx(tx, newSeq, now); err != nil {
			return err
		}
		return tx.Create(&IdentityAuditEvent{
			AuditRef:  auditRef,
			Actor:     actor,
			EventType: "revocation.trust_reestablished",
			Outcome:   "ok",
			Detail:    fmt.Sprintf("seq=%d reason=%s", newSeq, reason),
			CreatedAt: now,
		}).Error
	})
}

func (s *Service) appendLedgerRevocation(mutate func(*RevocationLedger), now time.Time) error {
	if s.authority == nil || strings.TrimSpace(s.authority.revocationLedgerPath) == "" {
		return nil
	}
	path := s.authority.revocationLedgerPath
	ledger, err := loadRevocationLedger(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		ledger = newEmptyLedger()
	}
	mutate(ledger)
	ledger.LastSeq++
	ledger.UpdatedAt = now
	return saveRevocationLedger(path, ledger)
}

// CheckRevocationWatermarkTx checks the shared revocation state independently
// of certificate validity and machine mode. Never expose ledger I/O details.
func (s *Service) CheckRevocationWatermarkTx(tx *gorm.DB) error {
	if !s.Enabled() || tx == nil || s.authority.revocationLedgerPath == "" {
		return ErrDisabled
	}
	if _, err := checkedRevocationLedgerTx(tx, s.authority.revocationLedgerPath); err != nil {
		return ErrRevocationIntegrityLost
	}
	return nil
}

func checkedRevocationLedgerTx(tx *gorm.DB, path string) (*RevocationLedger, error) {
	ledger, err := loadRevocationLedger(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	seq, err := readDBWatermark(tx)
	if err != nil {
		return nil, err
	}
	if (ledger == nil && seq != 0) || (ledger != nil && ledger.LastSeq != seq) {
		return nil, ErrRevocationIntegrityLost
	}
	return ledger, nil
}

func readDBWatermark(db *gorm.DB) (uint64, error) {
	var wm RevocationWatermark
	err := db.Where("id = ?", 1).First(&wm).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, nil
		}
		return 0, err
	}
	return wm.LastSeq, nil
}

func bumpDBWatermarkTx(tx *gorm.DB, now time.Time) (uint64, error) {
	seq, err := readDBWatermark(tx)
	if err != nil {
		return 0, err
	}
	seq++
	if err := setDBWatermarkTx(tx, seq, now); err != nil {
		return 0, err
	}
	return seq, nil
}

func setDBWatermarkTx(tx *gorm.DB, seq uint64, now time.Time) error {
	var wm RevocationWatermark
	err := tx.Where("id = ?", 1).First(&wm).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return tx.Create(&RevocationWatermark{ID: 1, LastSeq: seq, UpdatedAt: now}).Error
	}
	if err != nil {
		return err
	}
	return tx.Model(&RevocationWatermark{}).Where("id = ?", 1).Updates(map[string]any{
		"last_seq":   seq,
		"updated_at": now,
	}).Error
}

// Managed ledger mutations share the generation lock with CA tooling and
// operation authorization. Read-verification can hold a shared lock through a
// bounded dispatch, giving revocation a defined commit/dispatch boundary.
func (s *Service) lockManagedRevocationMutation() (func(), error) {
	if s.authority == nil || s.authority.sourceConfig.PKIDir == "" {
		return func() {}, nil
	}
	return lockPKIDirectory(s.authority.sourceConfig.PKIDir)
}
func (s *Service) WithVerifiedClient(ctx context.Context, chain []byte, now time.Time, fn func(*VerifiedIdentity) error) error {
	if !s.Enabled() || !s.authority.Managed() {
		return ErrDisabled
	}
	release, err := lockPKIDirectoryShared(s.authority.sourceConfig.PKIDir)
	if err != nil {
		return err
	}
	defer release()
	verified, err := s.VerifyRegisteredClientCertificate(ctx, chain, now)
	if err != nil {
		return err
	}
	return fn(verified)
}
