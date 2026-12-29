// Package enrollment implements P10.3 PierOps Node Enrollment:
//   - Admin-created Enrollment Grants with 256-bit single-use random tokens
//     (only SHA-256 digest persisted; raw token shown once and never logged).
//   - Server-assigned immutable node UUID and trust domain.
//   - Atomic single-transaction Grant consumption + PKI certificate issuance
//     and registration (`IssueAndRegisterTx`).
//   - Short-lived lost-response recovery bound to original Grant, request_id,
//     CSR fingerprint, public key, and single-use Ed25519 challenge signature.
package enrollment

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/komari-monitor/komari/internal/pki"
	"gorm.io/gorm"
)

const (
	DefaultGrantTTL      = 15 * time.Minute
	MinGrantTTL          = 1 * time.Minute
	MaxGrantTTL          = 24 * time.Hour
	DefaultRecoveryTTL   = 5 * time.Minute
	DefaultChallengeTTL  = 60 * time.Second
	RecoverySignDomain   = "pierops-enroll-recover-v1\x00"
	TokenPrefix          = "pierops_enroll_v1_"
	MaxRequestIDLen      = 128
	MaxNodeNameLen       = 64
	MaxEnrollmentBodyLen = 32 * 1024

	PurposeNewNode           = "new_node"
	PurposeMigrationReserved = "migration_reserved"

	GrantStatusPending  = "pending"
	GrantStatusConsumed = "consumed"
	GrantStatusExpired  = "expired"
	GrantStatusRevoked  = "revoked"
)

var (
	ErrInvalidGrantInput  = errors.New("invalid enrollment grant input")
	ErrEnrollmentRejected = errors.New("enrollment credential is invalid, expired, revoked, or already consumed")
	ErrRecoveryRejected   = errors.New("enrollment recovery request rejected")
	ErrGrantNotPending    = errors.New("enrollment grant is not in pending state")
	ErrGrantNotFound      = errors.New("enrollment grant not found")

	validRequestIDRe = regexp.MustCompile(`^[A-Za-z0-9._:-]{8,128}$`)
)

// EnrollmentGrant represents a server-created, single-use node enrollment intent.
// Raw enrollment tokens are NEVER stored; only `TokenDigest` (SHA-256) is persisted.
type EnrollmentGrant struct {
	GrantID                    string     `gorm:"primaryKey;type:varchar(64)" json:"grant_id"`
	NodeUUID                   string     `gorm:"type:varchar(64);index:idx_enrollment_node;not null" json:"node_uuid"`
	TrustDomain                string     `gorm:"type:varchar(128);not null" json:"trust_domain"`
	NodeName                   string     `gorm:"type:varchar(128);not null" json:"node_name"`
	EnrollmentPurpose          string     `gorm:"type:varchar(32);not null" json:"enrollment_purpose"`
	TokenDigest                string     `gorm:"type:varchar(96);uniqueIndex;not null" json:"-"`
	AllowedInitialCapabilities string     `gorm:"type:text;not null" json:"allowed_initial_capabilities"`
	CreatedBy                  string     `gorm:"type:varchar(128);not null" json:"created_by"`
	CreatedAt                  time.Time  `gorm:"index;not null" json:"created_at"`
	ExpiresAt                  time.Time  `gorm:"index;not null" json:"expires_at"`
	Status                     string     `gorm:"type:varchar(24);index;not null" json:"status"`
	ConsumedAt                 *time.Time `json:"consumed_at,omitempty"`
	RequestID                  string     `gorm:"type:varchar(128)" json:"request_id,omitempty"`
	CSRFingerprint             string     `gorm:"type:varchar(96)" json:"csr_fingerprint,omitempty"`
	PublicKeyFingerprint       string     `gorm:"type:varchar(96)" json:"public_key_fingerprint,omitempty"`
	IssuedCertificateSerial    string     `gorm:"type:varchar(64)" json:"issued_certificate_serial,omitempty"`
	RecoveryDeadline           *time.Time `json:"recovery_deadline,omitempty"`
	RevokedAt                  *time.Time `json:"revoked_at,omitempty"`
	RevokedBy                  string     `gorm:"type:varchar(128)" json:"revoked_by,omitempty"`
	RevokeReason               string     `gorm:"type:varchar(255)" json:"revoke_reason,omitempty"`
	UpdatedAt                  time.Time  `json:"updated_at"`
}

func (EnrollmentGrant) TableName() string { return "pki_enrollment_grants" }

// EnrollmentRecoveryChallenge binds lost-response recovery to a fresh,
// single-use cryptographic challenge signed by the Agent's local Ed25519 key.
type EnrollmentRecoveryChallenge struct {
	ChallengeID string     `gorm:"primaryKey;type:varchar(64)" json:"challenge_id"`
	GrantID     string     `gorm:"type:varchar(64);index;not null" json:"grant_id"`
	RequestID   string     `gorm:"type:varchar(128);not null" json:"request_id"`
	Nonce       string     `gorm:"type:varchar(96);not null" json:"nonce"`
	ExpiresAt   time.Time  `gorm:"index;not null" json:"expires_at"`
	ConsumedAt  *time.Time `json:"consumed_at,omitempty"`
	CreatedAt   time.Time  `gorm:"not null" json:"created_at"`
}

func (EnrollmentRecoveryChallenge) TableName() string { return "pki_enrollment_challenges" }

// EnrollmentAuditEvent records secret-free enrollment lifecycle events.
type EnrollmentAuditEvent struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	AuditRef  string    `gorm:"type:varchar(128);index;not null" json:"audit_ref"`
	Actor     string    `gorm:"type:varchar(128);not null" json:"actor"`
	GrantID   string    `gorm:"type:varchar(64);index" json:"grant_id,omitempty"`
	NodeUUID  string    `gorm:"type:varchar(64);index" json:"node_uuid,omitempty"`
	EventType string    `gorm:"type:varchar(48);index;not null" json:"event_type"`
	Outcome   string    `gorm:"type:varchar(24);not null" json:"outcome"`
	Detail    string    `gorm:"type:varchar(512)" json:"detail,omitempty"`
	SourceIP  string    `gorm:"type:varchar(64)" json:"source_ip,omitempty"`
	CreatedAt time.Time `gorm:"index;not null" json:"created_at"`
}

func (EnrollmentAuditEvent) TableName() string { return "pki_enrollment_audits" }

// CreateGrantRequest specifies admin inputs to mint an enrollment grant.
type CreateGrantRequest struct {
	NodeName                   string
	EnrollmentPurpose          string
	AllowedInitialCapabilities []string
	TTL                        time.Duration
	CreatedBy                  string
	AuditRef                   string
	Now                        time.Time `json:"-"`
}

// CreatedGrant is returned ONCE at grant creation time and carries the raw
// 256-bit one-time token for out-of-band operator delivery.
type CreatedGrant struct {
	Grant    EnrollmentGrant `json:"grant"`
	RawToken string          `json:"token"`
}

// BootstrapInfo returns server-trusted node UUID and trust domain to an Agent
// presenting a valid unconsumed token over verified HTTPS.
type BootstrapInfo struct {
	ClientCARootsPEM string    `json:"client_ca_roots_pem"`
	GrantID          string    `json:"grant_id"`
	NodeUUID         string    `json:"node_uuid"`
	TrustDomain      string    `json:"trust_domain"`
	NodeName         string    `json:"node_name"`
	ExpiresAt        time.Time `json:"expires_at"`
}

// RedeemRequest is submitted by an Agent over verified HTTPS to redeem a grant.
type RedeemRequest struct {
	Token     string    `json:"token"`
	RequestID string    `json:"request_id"`
	CSRPEM    string    `json:"csr_pem"`
	SourceIP  string    `json:"-"`
	Now       time.Time `json:"-"`
}

// EnrollmentResult is returned upon atomic grant redemption or authenticated
// lost-response recovery. It never contains any private key.
type EnrollmentResult struct {
	GrantID          string    `json:"grant_id"`
	NodeUUID         string    `json:"node_uuid"`
	TrustDomain      string    `json:"trust_domain"`
	NodeName         string    `json:"node_name"`
	SerialNumber     string    `json:"serial_number"`
	IssuingCAID      string    `json:"issuing_ca_id"`
	NotBefore        time.Time `json:"not_before"`
	NotAfter         time.Time `json:"not_after"`
	RecoveryDeadline time.Time `json:"recovery_deadline"`
	CertificatePEM   string    `json:"certificate_pem"`
	ChainPEM         string    `json:"chain_pem"`
	HubPublicKey     string    `json:"hub_public_key,omitempty"`
	HubKeyID         string    `json:"hub_key_id,omitempty"`
}

// RecoverChallengeRequest initiates lost-response recovery for a consumed grant.
type RecoverChallengeRequest struct {
	Token     string    `json:"token"`
	RequestID string    `json:"request_id"`
	CSRPEM    string    `json:"csr_pem"`
	SourceIP  string    `json:"-"`
	Now       time.Time `json:"-"`
}

// RecoveryChallengeResponse contains the one-time server nonce to sign.
type RecoveryChallengeResponse struct {
	ChallengeID string    `json:"challenge_id"`
	GrantID     string    `json:"grant_id"`
	RequestID   string    `json:"request_id"`
	Nonce       string    `json:"nonce"`
	ExpiresAt   time.Time `json:"expires_at"`
}

// RecoverCompleteRequest completes lost-response recovery with the Agent's
// Ed25519 signature over the recovery challenge.
type RecoverCompleteRequest struct {
	Token       string    `json:"token"`
	ChallengeID string    `json:"challenge_id"`
	RequestID   string    `json:"request_id"`
	CSRPEM      string    `json:"csr_pem"`
	Signature   string    `json:"signature"` // base64 Ed25519 signature over RecoverySignPayload(...)
	SourceIP    string    `json:"-"`
	Now         time.Time `json:"-"`
}

// RecoverySignPayload builds the canonical domain-separated bytes that the
// Agent signs with its local Ed25519 TLS private key during recovery.
func RecoverySignPayload(challengeID, grantID, requestID, nonce string) []byte {
	return []byte(RecoverySignDomain + challengeID + "\x00" + grantID + "\x00" + requestID + "\x00" + nonce)
}

// Service coordinates Enrollment Grant creation, atomic redemption, recovery,
// and audit logging on top of SQLite and `pki.Service`.
type LifecycleHooks struct {
	ValidateMigration func(*gorm.DB, EnrollmentGrant, time.Time) error
	RecordIssued      func(*gorm.DB, EnrollmentGrant, *pki.IssuedCertificate, time.Time) error
}

type Service struct {
	hooks          atomic.Pointer[LifecycleHooks]
	db             *gorm.DB
	pki            *pki.Service
	hubPubKeyFn    func() (string, string, bool)
	recoveryWindow time.Duration
	mu             sync.Mutex
	auditMu        sync.Mutex
	auditPrunedAt  time.Time
}

// NewService migrates enrollment tables and binds `pkiSvc`.
func NewService(db *gorm.DB, pkiSvc *pki.Service, hubPubKeyFn func() (string, string, bool)) (*Service, error) {
	if db == nil {
		return nil, errors.New("nil database for enrollment service")
	}
	if err := db.AutoMigrate(&EnrollmentGrant{}, &EnrollmentRecoveryChallenge{}, &EnrollmentAuditEvent{}); err != nil {
		return nil, fmt.Errorf("migrate enrollment tables: %w", err)
	}
	// Multiple historical grants may bind one immutable UUID during controlled
	// migration retries. Grant IDs and credential digests remain unique.
	if db.Migrator().HasIndex(&EnrollmentGrant{}, "idx_pki_enrollment_grants_node_uuid") {
		if err := db.Migrator().DropIndex(&EnrollmentGrant{}, "idx_pki_enrollment_grants_node_uuid"); err != nil {
			return nil, err
		}
	}
	return &Service{
		db:             db,
		pki:            pkiSvc,
		hubPubKeyFn:    hubPubKeyFn,
		recoveryWindow: DefaultRecoveryTTL,
	}, nil
}

func (s *Service) Enabled() bool {
	return s != nil && s.pki != nil && s.pki.Enabled() && s.pki.Authority().Managed()
}

// CreateGrant creates a new server-assigned node identity intent and mints a
// 256-bit one-time enrollment token (only SHA-256 digest stored in SQLite).
func (s *Service) SetLifecycleHooks(hooks *LifecycleHooks) { s.hooks.Store(hooks) }
func (s *Service) CreateGrant(ctx context.Context, req CreateGrantRequest) (*CreatedGrant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	created, err := s.buildGrant(req, "")
	if err != nil {
		return nil, err
	}
	if err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error { return s.createGrantTx(tx, created, req.AuditRef) }); err != nil {
		return nil, err
	}
	return created, nil
}
func (s *Service) buildGrant(req CreateGrantRequest, boundNode string) (*CreatedGrant, error) {
	if !s.Enabled() {
		return nil, pki.ErrDisabled
	}
	now := req.Now.UTC()
	if req.Now.IsZero() {
		now = time.Now().UTC()
	}
	nodeName := strings.TrimSpace(req.NodeName)
	if nodeName == "" || len(nodeName) > MaxNodeNameLen || strings.ContainsAny(nodeName, "\r\n\x00") {
		return nil, fmt.Errorf("%w: node_name must be 1..%d characters", ErrInvalidGrantInput, MaxNodeNameLen)
	}
	purpose := strings.TrimSpace(req.EnrollmentPurpose)
	if purpose == "" {
		purpose = PurposeNewNode
	}
	if purpose != PurposeNewNode && purpose != PurposeMigrationReserved {
		return nil, fmt.Errorf("%w: unsupported enrollment_purpose %q", ErrInvalidGrantInput, purpose)
	}
	ttl := req.TTL
	if ttl == 0 {
		ttl = DefaultGrantTTL
	}
	if ttl < MinGrantTTL || ttl > MaxGrantTTL {
		return nil, fmt.Errorf("%w: grant TTL must be between %s and %s", ErrInvalidGrantInput, MinGrantTTL, MaxGrantTTL)
	}
	caps, err := normalizeCapabilities(req.AllowedInitialCapabilities)
	if err != nil {
		return nil, err
	}
	capsJSON, _ := json.Marshal(caps)

	actor := strings.TrimSpace(req.CreatedBy)
	if actor == "" {
		actor = "admin"
	}

	grantID, err := randomPrefixedHex("grant-", 12)
	if err != nil {
		return nil, err
	}
	nodeUUID := boundNode
	if nodeUUID == "" {
		nodeUUID, err = newRandomUUIDv4()
		if err != nil {
			return nil, err
		}
	}

	rawToken, tokenDigest, err := generateEnrollmentToken()
	if err != nil {
		return nil, err
	}

	grant := EnrollmentGrant{
		GrantID:                    grantID,
		NodeUUID:                   nodeUUID,
		TrustDomain:                s.pki.Authority().TrustDomain(),
		NodeName:                   nodeName,
		EnrollmentPurpose:          purpose,
		TokenDigest:                tokenDigest,
		AllowedInitialCapabilities: string(capsJSON),
		CreatedBy:                  actor,
		CreatedAt:                  now,
		ExpiresAt:                  now.Add(ttl),
		Status:                     GrantStatusPending,
		UpdatedAt:                  now,
	}

	return &CreatedGrant{Grant: grant, RawToken: rawToken}, nil
}
func (s *Service) createGrantTx(tx *gorm.DB, created *CreatedGrant, auditRef string) error {
	// Ordinary and migration grants share this transaction. Issuance still
	// rechecks the ledger when the credential is redeemed.
	if err := s.pki.CheckRevocationWatermarkTx(tx); err != nil {
		return err
	}
	grant := created.Grant
	if auditRef == "" {
		auditRef = "enroll-create-" + grant.GrantID
	}
	if err := tx.Create(&created.Grant).Error; err != nil {
		return err
	}
	return tx.Create(&EnrollmentAuditEvent{AuditRef: auditRef, Actor: grant.CreatedBy, GrantID: grant.GrantID, NodeUUID: grant.NodeUUID, EventType: "enrollment.grant_create", Outcome: "ok", Detail: fmt.Sprintf("purpose=%s name=%s expires_at=%s", grant.EnrollmentPurpose, grant.NodeName, grant.ExpiresAt.Format(time.RFC3339)), CreatedAt: grant.CreatedAt}).Error
}

// RevokeGrant revokes a still-pending enrollment grant so it can no longer be redeemed.
func (s *Service) RevokeGrant(ctx context.Context, grantID, actor, reason, auditRef string, now time.Time) error {
	if s == nil || s.db == nil {
		return pki.ErrDisabled
	}
	grantID = strings.TrimSpace(grantID)
	if grantID == "" {
		return ErrGrantNotFound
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
		reason = "revoked_by_admin"
	}
	if strings.TrimSpace(auditRef) == "" {
		auditRef = fmt.Sprintf("enroll-rev-%d", now.UnixNano())
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var g EnrollmentGrant
		if err := tx.Where("grant_id = ?", grantID).First(&g).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrGrantNotFound
			}
			return err
		}
		if g.Status != GrantStatusPending {
			return ErrGrantNotPending
		}
		res := tx.Model(&EnrollmentGrant{}).
			Where("grant_id = ? AND status = ?", grantID, GrantStatusPending).
			Updates(map[string]any{
				"status":        GrantStatusRevoked,
				"revoked_at":    &now,
				"revoked_by":    actor,
				"revoke_reason": reason,
				"updated_at":    now,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrGrantNotPending
		}
		return tx.Create(&EnrollmentAuditEvent{
			AuditRef:  auditRef,
			Actor:     actor,
			GrantID:   g.GrantID,
			NodeUUID:  g.NodeUUID,
			EventType: "enrollment.grant_revoke",
			Outcome:   "ok",
			Detail:    reason,
			CreatedAt: now,
		}).Error
	})
}

// Bootstrap validates an unconsumed token and returns the server-assigned
// `(node_uuid, trust_domain)` without consuming the grant.
func (s *Service) Bootstrap(ctx context.Context, rawToken, sourceIP string, now time.Time) (*BootstrapInfo, error) {
	if !s.Enabled() {
		return nil, pki.ErrDisabled
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	digest, ok := digestEnrollmentToken(rawToken)
	if !ok {
		s.recordAudit(ctx, "", "", "", "enrollment.bootstrap", "rejected", "invalid token format", sourceIP, now)
		return nil, ErrEnrollmentRejected
	}
	var grant EnrollmentGrant
	if err := s.db.WithContext(ctx).Where("token_digest = ?", digest).First(&grant).Error; err != nil {
		s.recordAudit(ctx, "", "", "", "enrollment.bootstrap", "rejected", "grant unavailable", sourceIP, now)
		return nil, ErrEnrollmentRejected
	}
	if grant.Status != GrantStatusPending || !now.Before(grant.ExpiresAt) || grant.RevokedAt != nil {
		s.recordAudit(ctx, grant.GrantID, grant.NodeUUID, "agent", "enrollment.bootstrap", "rejected", "grant not pending or expired", sourceIP, now)
		return nil, ErrEnrollmentRejected
	}
	if grant.EnrollmentPurpose == PurposeMigrationReserved {
		hooks := s.hooks.Load()
		if hooks == nil || hooks.ValidateMigration == nil || hooks.ValidateMigration(s.db.WithContext(ctx), grant, now) != nil {
			return nil, ErrEnrollmentRejected
		}
	}
	authority, err := s.pki.Authority().Current(now)
	if err != nil {
		return nil, ErrEnrollmentRejected
	}
	return &BootstrapInfo{
		ClientCARootsPEM: string(authority.ClientTrustRootsPEM()),
		GrantID:          grant.GrantID,
		NodeUUID:         grant.NodeUUID,
		TrustDomain:      grant.TrustDomain,
		NodeName:         grant.NodeName,
		ExpiresAt:        grant.ExpiresAt.UTC(),
	}, nil
}

// Redeem atomically verifies and consumes the one-time grant, validates the CSR,
// mints the short-lived ClientAuth leaf certificate, registers NodeIdentity +
// NodeCertificate, and records the recovery window in a single SQLite transaction.
func (s *Service) Redeem(ctx context.Context, req RedeemRequest) (*EnrollmentResult, error) {
	if !s.Enabled() {
		return nil, pki.ErrDisabled
	}
	now := req.Now.UTC()
	if req.Now.IsZero() {
		now = time.Now().UTC()
	}
	reqID := strings.TrimSpace(req.RequestID)
	if !validRequestIDRe.MatchString(reqID) {
		s.recordAudit(ctx, "", "", "agent", "enrollment.redeem", "rejected", "invalid request_id", req.SourceIP, now)
		return nil, ErrEnrollmentRejected
	}
	digest, ok := digestEnrollmentToken(req.Token)
	if !ok {
		s.recordAudit(ctx, "", "", "agent", "enrollment.redeem", "rejected", "invalid token format", req.SourceIP, now)
		return nil, ErrEnrollmentRejected
	}
	csrFP, err := computeCSRFingerprint([]byte(req.CSRPEM))
	if err != nil {
		s.recordAudit(ctx, "", "", "agent", "enrollment.redeem", "rejected", "malformed CSR", req.SourceIP, now)
		return nil, ErrEnrollmentRejected
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var (
		out         *EnrollmentResult
		auditGrant  string
		auditNode   string
		rejectCause string
	)
	txErr := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var grant EnrollmentGrant
		if err := tx.Where("token_digest = ?", digest).First(&grant).Error; err != nil {
			rejectCause = "grant not found"
			return ErrEnrollmentRejected
		}
		auditGrant = grant.GrantID
		auditNode = grant.NodeUUID

		if grant.Status != GrantStatusPending || grant.RevokedAt != nil || !now.Before(grant.ExpiresAt) {
			if grant.Status == GrantStatusPending && !now.Before(grant.ExpiresAt) {
				_ = tx.Model(&EnrollmentGrant{}).Where("grant_id = ? AND status = ?", grant.GrantID, GrantStatusPending).
					Updates(map[string]any{"status": GrantStatusExpired, "updated_at": now}).Error
			}
			rejectCause = "grant not pending or expired"
			return ErrEnrollmentRejected
		}
		if grant.EnrollmentPurpose == PurposeMigrationReserved {
			hooks := s.hooks.Load()
			if hooks == nil || hooks.ValidateMigration == nil || hooks.ValidateMigration(tx, grant, now) != nil {
				rejectCause = "migration intent unavailable"
				return ErrEnrollmentRejected
			}
		}

		issued, iErr := s.pki.IssueAndRegisterTx(tx, pki.IssueAndRegisterRequest{
			NodeUUID: grant.NodeUUID,
			CSRPEM:   []byte(req.CSRPEM),
			Actor:    "enrollment:" + grant.GrantID,
			AuditRef: "enroll-" + reqID,
			Now:      now,
		})
		if iErr != nil {
			rejectCause = "csr or issuance rejected"
			return ErrEnrollmentRejected
		}

		recoveryDeadline := now.Add(s.recoveryWindow)
		upd := tx.Model(&EnrollmentGrant{}).
			Where("grant_id = ? AND status = ?", grant.GrantID, GrantStatusPending).
			Updates(map[string]any{
				"status":                    GrantStatusConsumed,
				"consumed_at":               &now,
				"request_id":                reqID,
				"csr_fingerprint":           csrFP,
				"public_key_fingerprint":    issued.PublicKeyFingerprint,
				"issued_certificate_serial": issued.SerialNumber,
				"recovery_deadline":         &recoveryDeadline,
				"updated_at":                now,
			})
		if upd.Error != nil {
			return upd.Error
		}
		if upd.RowsAffected != 1 {
			rejectCause = "concurrent grant consumption"
			return ErrEnrollmentRejected
		}

		if err := tx.Create(&EnrollmentAuditEvent{
			AuditRef:  "enroll-" + reqID,
			Actor:     "agent:" + grant.NodeUUID,
			GrantID:   grant.GrantID,
			NodeUUID:  grant.NodeUUID,
			EventType: "enrollment.redeem",
			Outcome:   "ok",
			Detail:    fmt.Sprintf("serial=%s request_id=%s", issued.SerialNumber, reqID),
			SourceIP:  req.SourceIP,
			CreatedAt: now,
		}).Error; err != nil {
			return err
		}

		if hooks := s.hooks.Load(); hooks != nil && hooks.RecordIssued != nil {
			if err := hooks.RecordIssued(tx, grant, issued, now); err != nil {
				rejectCause = "machine enrollment state rejected"
				return ErrEnrollmentRejected
			}
		}
		res := &EnrollmentResult{
			GrantID:          grant.GrantID,
			NodeUUID:         issued.NodeUUID,
			TrustDomain:      issued.TrustDomain,
			NodeName:         grant.NodeName,
			SerialNumber:     issued.SerialNumber,
			IssuingCAID:      issued.IssuingCAID,
			NotBefore:        issued.NotBefore,
			NotAfter:         issued.NotAfter,
			RecoveryDeadline: recoveryDeadline,
			CertificatePEM:   string(issued.CertificatePEM),
			ChainPEM:         string(issued.ChainPEM),
		}
		if s.hubPubKeyFn != nil {
			if pub, keyID, ok := s.hubPubKeyFn(); ok {
				res.HubPublicKey = pub
				res.HubKeyID = keyID
			}
		}
		out = res
		return nil
	})
	if txErr != nil {
		out = nil
		if rejectCause == "" {
			rejectCause = "transaction aborted"
		}
		s.recordAudit(ctx, auditGrant, auditNode, "agent", "enrollment.redeem", "rejected", rejectCause, req.SourceIP, now)
		if errors.Is(txErr, ErrEnrollmentRejected) {
			return nil, ErrEnrollmentRejected
		}
		return nil, ErrEnrollmentRejected
	}
	return out, nil
}

// IssueRecoveryChallenge verifies that a consumed grant is eligible for
// lost-response recovery (matching Grant, request_id, CSR fingerprint, and
// within RecoveryDeadline) and issues a fresh single-use nonce challenge.
func (s *Service) IssueRecoveryChallenge(ctx context.Context, req RecoverChallengeRequest) (*RecoveryChallengeResponse, error) {
	if !s.Enabled() {
		return nil, pki.ErrDisabled
	}
	now := req.Now.UTC()
	if req.Now.IsZero() {
		now = time.Now().UTC()
	}
	reqID := strings.TrimSpace(req.RequestID)
	digest, ok := digestEnrollmentToken(req.Token)
	csrFP, csrErr := computeCSRFingerprint([]byte(req.CSRPEM))
	if !ok || !validRequestIDRe.MatchString(reqID) || csrErr != nil {
		s.recordAudit(ctx, "", "", "agent", "enrollment.recover_challenge", "rejected", "invalid parameters", req.SourceIP, now)
		return nil, ErrRecoveryRejected
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var grant EnrollmentGrant
	if err := s.db.WithContext(ctx).Where("token_digest = ?", digest).First(&grant).Error; err != nil {
		s.recordAudit(ctx, "", "", "agent", "enrollment.recover_challenge", "rejected", "grant unavailable", req.SourceIP, now)
		return nil, ErrRecoveryRejected
	}
	if grant.Status != GrantStatusConsumed ||
		grant.RecoveryDeadline == nil ||
		now.After(*grant.RecoveryDeadline) ||
		grant.RequestID != reqID ||
		subtle.ConstantTimeCompare([]byte(grant.CSRFingerprint), []byte(csrFP)) != 1 {
		s.recordAudit(ctx, grant.GrantID, grant.NodeUUID, "agent", "enrollment.recover_challenge", "rejected", "recovery eligibility check failed", req.SourceIP, now)
		return nil, ErrRecoveryRejected
	}

	challengeID, err := randomPrefixedHex("rch-", 12)
	if err != nil {
		return nil, err
	}
	nonce, err := randomPrefixedHex("", 32)
	if err != nil {
		return nil, err
	}
	ch := EnrollmentRecoveryChallenge{
		ChallengeID: challengeID,
		GrantID:     grant.GrantID,
		RequestID:   reqID,
		Nonce:       nonce,
		ExpiresAt:   now.Add(DefaultChallengeTTL),
		CreatedAt:   now,
	}
	if err := s.db.WithContext(ctx).Create(&ch).Error; err != nil {
		return nil, err
	}
	return &RecoveryChallengeResponse{
		ChallengeID: ch.ChallengeID,
		GrantID:     ch.GrantID,
		RequestID:   ch.RequestID,
		Nonce:       ch.Nonce,
		ExpiresAt:   ch.ExpiresAt,
	}, nil
}

// CompleteRecovery verifies the Agent's Ed25519 signature over the single-use
// recovery challenge using the originally registered public key, and returns
// the exact previously issued certificate without minting a new certificate.
func (s *Service) CompleteRecovery(ctx context.Context, req RecoverCompleteRequest) (*EnrollmentResult, error) {
	if !s.Enabled() {
		return nil, pki.ErrDisabled
	}
	now := req.Now.UTC()
	if req.Now.IsZero() {
		now = time.Now().UTC()
	}
	reqID := strings.TrimSpace(req.RequestID)
	challengeID := strings.TrimSpace(req.ChallengeID)
	digest, ok := digestEnrollmentToken(req.Token)
	csrFP, csrErr := computeCSRFingerprint([]byte(req.CSRPEM))
	sigBytes, sigErr := base64.StdEncoding.DecodeString(strings.TrimSpace(req.Signature))
	if !ok || !validRequestIDRe.MatchString(reqID) || challengeID == "" || csrErr != nil || sigErr != nil || len(sigBytes) != ed25519.SignatureSize {
		s.recordAudit(ctx, "", "", "agent", "enrollment.recover_complete", "rejected", "invalid recovery parameters", req.SourceIP, now)
		return nil, ErrRecoveryRejected
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var (
		out        *EnrollmentResult
		auditGrant string
		auditNode  string
		failReason string
	)
	txErr := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var grant EnrollmentGrant
		if err := tx.Where("token_digest = ?", digest).First(&grant).Error; err != nil {
			failReason = "grant unavailable"
			return ErrRecoveryRejected
		}
		auditGrant = grant.GrantID
		auditNode = grant.NodeUUID

		if grant.Status != GrantStatusConsumed ||
			grant.RecoveryDeadline == nil ||
			now.After(*grant.RecoveryDeadline) ||
			grant.RequestID != reqID ||
			subtle.ConstantTimeCompare([]byte(grant.CSRFingerprint), []byte(csrFP)) != 1 {
			failReason = "grant recovery window or binding mismatch"
			return ErrRecoveryRejected
		}

		// Consume challenge atomically (single-use, unexpired).
		var ch EnrollmentRecoveryChallenge
		if err := tx.Where("challenge_id = ? AND grant_id = ?", challengeID, grant.GrantID).First(&ch).Error; err != nil {
			failReason = "challenge not found"
			return ErrRecoveryRejected
		}
		if ch.ConsumedAt != nil || ch.RequestID != reqID || !now.Before(ch.ExpiresAt) {
			failReason = "challenge expired or already consumed"
			return ErrRecoveryRejected
		}
		upd := tx.Model(&EnrollmentRecoveryChallenge{}).
			Where("challenge_id = ? AND consumed_at IS NULL", challengeID).
			Update("consumed_at", &now)
		if upd.Error != nil {
			return upd.Error
		}
		if upd.RowsAffected != 1 {
			failReason = "challenge replay detected"
			return ErrRecoveryRejected
		}

		// Load originally registered NodeCertificate & NodeIdentity.
		var certRec pki.NodeCertificate
		if err := tx.Where("serial_number = ? AND node_uuid = ?", grant.IssuedCertificateSerial, grant.NodeUUID).First(&certRec).Error; err != nil {
			failReason = "registered certificate not found"
			return ErrRecoveryRejected
		}
		var idRec pki.NodeIdentity
		if err := tx.Where("node_uuid = ?", grant.NodeUUID).First(&idRec).Error; err != nil {
			failReason = "node identity not found"
			return ErrRecoveryRejected
		}
		if certRec.Status != pki.CertStatusActive || certRec.RevokedAt != nil ||
			idRec.Status != pki.IdentityStatusActive || idRec.RevokedAt != nil ||
			!now.Before(certRec.NotAfter) {
			failReason = "identity or certificate no longer active"
			return ErrRecoveryRejected
		}

		// Verify proof-of-possession against the originally registered Ed25519 public key!
		leafCert, err := pki.ParseSingleCertificatePEM([]byte(certRec.CertificatePEM))
		if err != nil {
			failReason = "corrupted registered certificate"
			return ErrRecoveryRejected
		}
		leafPub, ok := leafCert.PublicKey.(ed25519.PublicKey)
		if !ok {
			failReason = "invalid registered public key"
			return ErrRecoveryRejected
		}
		leafPubFP, err := pki.PublicKeyFingerprint(leafPub)
		if err != nil || leafPubFP != grant.PublicKeyFingerprint {
			failReason = "public key fingerprint mismatch"
			return ErrRecoveryRejected
		}
		// Also verify the submitted CSR's public key matches the registered key.
		validatedCSR, csrValErr := pki.ValidateNodeCSR([]byte(req.CSRPEM), grant.TrustDomain, grant.NodeUUID)
		if csrValErr != nil || validatedCSR.PublicKeyFingerprint != grant.PublicKeyFingerprint {
			failReason = "CSR public key does not match original enrollment"
			return ErrRecoveryRejected
		}

		payload := RecoverySignPayload(ch.ChallengeID, grant.GrantID, reqID, ch.Nonce)
		if !ed25519.Verify(leafPub, payload, sigBytes) {
			failReason = "invalid recovery challenge signature"
			return ErrRecoveryRejected
		}

		material, _, verifyErr := s.pki.RegisteredCertificateMaterialTx(tx, grant.NodeUUID, grant.IssuedCertificateSerial, now)
		if verifyErr != nil {
			failReason = "registered certificate, live issuer, or revocation integrity rejected"
			return ErrRecoveryRejected
		}
		chainPEM := string(material.ChainPEM)

		if err := tx.Create(&EnrollmentAuditEvent{
			AuditRef:  "recover-" + challengeID,
			Actor:     "agent:" + grant.NodeUUID,
			GrantID:   grant.GrantID,
			NodeUUID:  grant.NodeUUID,
			EventType: "enrollment.recover_complete",
			Outcome:   "ok",
			Detail:    fmt.Sprintf("serial=%s challenge=%s", certRec.SerialNumber, challengeID),
			SourceIP:  req.SourceIP,
			CreatedAt: now,
		}).Error; err != nil {
			return err
		}

		res := &EnrollmentResult{
			GrantID:          grant.GrantID,
			NodeUUID:         grant.NodeUUID,
			TrustDomain:      grant.TrustDomain,
			NodeName:         grant.NodeName,
			SerialNumber:     certRec.SerialNumber,
			IssuingCAID:      certRec.IssuingCAID,
			NotBefore:        certRec.NotBefore,
			NotAfter:         certRec.NotAfter,
			RecoveryDeadline: *grant.RecoveryDeadline,
			CertificatePEM:   certRec.CertificatePEM,
			ChainPEM:         chainPEM,
		}
		if s.hubPubKeyFn != nil {
			if pub, keyID, ok := s.hubPubKeyFn(); ok {
				res.HubPublicKey = pub
				res.HubKeyID = keyID
			}
		}
		out = res
		return nil
	})
	if txErr != nil {
		out = nil
		if failReason == "" {
			failReason = "recovery transaction failed"
		}
		s.recordAudit(ctx, auditGrant, auditNode, "agent", "enrollment.recover_complete", "rejected", failReason, req.SourceIP, now)
		return nil, ErrRecoveryRejected
	}
	return out, nil
}

func (s *Service) ListGrants(ctx context.Context, limit int) ([]EnrollmentGrant, error) {
	if s == nil || s.db == nil {
		return nil, pki.ErrDisabled
	}
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	var grants []EnrollmentGrant
	if err := s.db.WithContext(ctx).Order("created_at desc").Limit(limit).Find(&grants).Error; err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	for i := range grants {
		if grants[i].Status == GrantStatusPending && !now.Before(grants[i].ExpiresAt) {
			grants[i].Status = GrantStatusExpired
		}
	}
	return grants, nil
}

func (s *Service) ListIdentities(ctx context.Context, limit int) ([]pki.NodeIdentity, []pki.NodeCertificate, error) {
	if s == nil || s.db == nil {
		return nil, nil, pki.ErrDisabled
	}
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	var ids []pki.NodeIdentity
	if err := s.db.WithContext(ctx).Order("created_at desc").Limit(limit).Find(&ids).Error; err != nil {
		return nil, nil, err
	}
	var certs []pki.NodeCertificate
	if err := s.db.WithContext(ctx).
		Select("id, serial_number, node_uuid, trust_domain, uri_san, public_key_fingerprint, cert_fingerprint, issuing_ca_id, key_usage, ext_key_usage, issued_at, not_before, not_after, status, revoked_at, revoke_reason, audit_ref, actor, created_at, updated_at").
		Order("issued_at desc").Limit(limit).Find(&certs).Error; err != nil {
		return nil, nil, err
	}
	return ids, certs, nil
}

func (s *Service) ListAudits(ctx context.Context, limit int) ([]EnrollmentAuditEvent, error) {
	if s == nil || s.db == nil {
		return nil, pki.ErrDisabled
	}
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	var events []EnrollmentAuditEvent
	if err := s.db.WithContext(ctx).Order("created_at desc").Limit(limit).Find(&events).Error; err != nil {
		return nil, err
	}
	return events, nil
}

func (s *Service) recordAudit(ctx context.Context, grantID, nodeUUID, actor, eventType, outcome, detail, sourceIP string, now time.Time) {
	if s == nil || s.db == nil {
		return
	}
	if actor == "" {
		actor = "anonymous"
	}
	if len(detail) > 500 {
		detail = detail[:500]
	}
	// Public rejection traffic has finite retention. Successful lifecycle events
	// remain intact; pruning is serialized separately from issuance transactions.
	s.auditMu.Lock()
	prune := s.auditPrunedAt.IsZero() || !now.Before(s.auditPrunedAt.Add(time.Minute))
	if prune {
		s.auditPrunedAt = now
	}
	s.auditMu.Unlock()
	if prune {
		var boundary EnrollmentAuditEvent
		query := s.db.WithContext(ctx).Model(&EnrollmentAuditEvent{}).Where("outcome = ?", "rejected").Order("id DESC").Offset(9998).Limit(1).Select("id").Find(&boundary)
		if query.Error == nil && boundary.ID > 0 {
			_ = s.db.WithContext(ctx).Where("outcome = ? AND id < ?", "rejected", boundary.ID).Delete(&EnrollmentAuditEvent{}).Error
		}
		_ = s.db.WithContext(ctx).Where("expires_at < ?", now.Add(-24*time.Hour)).Delete(&EnrollmentRecoveryChallenge{}).Error
	}
	_ = s.db.WithContext(ctx).Create(&EnrollmentAuditEvent{
		AuditRef:  fmt.Sprintf("enr-%d", now.UnixNano()),
		Actor:     actor,
		GrantID:   grantID,
		NodeUUID:  nodeUUID,
		EventType: eventType,
		Outcome:   outcome,
		Detail:    detail,
		SourceIP:  sourceIP,
		CreatedAt: now,
	}).Error
}

func generateEnrollmentToken() (rawToken, digestHex string, err error) {
	var raw [32]byte // 256-bit cryptographic random token
	if _, err := rand.Read(raw[:]); err != nil {
		return "", "", err
	}
	rawToken = TokenPrefix + base64.RawURLEncoding.EncodeToString(raw[:])
	sum := sha256.Sum256([]byte(rawToken))
	return rawToken, hex.EncodeToString(sum[:]), nil
}

func digestEnrollmentToken(rawToken string) (string, bool) {
	tok := strings.TrimSpace(rawToken)
	if !strings.HasPrefix(tok, TokenPrefix) {
		return "", false
	}
	encoded := strings.TrimPrefix(tok, TokenPrefix)
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || len(raw) != 32 {
		return "", false
	}
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:]), true
}

func computeCSRFingerprint(csrPEM []byte) (string, error) {
	if len(csrPEM) == 0 || len(csrPEM) > pki.MaxCSRBytes {
		return "", errors.New("invalid CSR size")
	}
	block, rest := pem.Decode(csrPEM)
	if block == nil || block.Type != "CERTIFICATE REQUEST" || len(strings.TrimSpace(string(rest))) > 0 {
		return "", errors.New("malformed CSR PEM")
	}
	if _, err := x509.ParseCertificateRequest(block.Bytes); err != nil {
		return "", err
	}
	sum := sha256.Sum256(block.Bytes)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

func normalizeCapabilities(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return []string{"monitoring"}, nil
	}
	if len(raw) > 16 {
		return nil, fmt.Errorf("%w: too many initial capabilities", ErrInvalidGrantInput)
	}
	allowed := map[string]struct{}{
		"monitoring": {}, "file.read": {}, "file.write": {},
		"terminal.open": {}, "command.exec": {},
		"docker.read": {}, "docker.write": {},
		"network.read": {}, "network.interface.write": {}, "network.key.rotate": {},
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, c := range raw {
		c = strings.TrimSpace(c)
		if _, ok := allowed[c]; !ok {
			return nil, fmt.Errorf("%w: unsupported initial capability %q", ErrInvalidGrantInput, c)
		}
		if _, dup := seen[c]; !dup {
			seen[c] = struct{}{}
			out = append(out, c)
		}
	}
	return out, nil
}

func randomPrefixedHex(prefix string, byteLen int) (string, error) {
	b := make([]byte, byteLen)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(b), nil
}

func newRandomUUIDv4() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
