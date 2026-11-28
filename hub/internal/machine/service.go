// Package machine binds live PKI identities, persistent transport modes and
// anti-downgrade state. It does not grant user operations or change Fabric peers.
package machine

import (
	"context"
	"errors"
	"os"
	"sync"
	"time"

	"github.com/komari-monitor/komari/database/models"
	enroll "github.com/komari-monitor/komari/internal/enrollment"
	"github.com/komari-monitor/komari/internal/pki"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	ModeLegacy           = "legacy"
	ModeMigrationPending = "migration_pending"
	ModeMTLSOnly         = "mtls_only"
	ModeSuspended        = "suspended"
	ModeRevoked          = "revoked"
)

var ErrDenied = errors.New("machine identity is unavailable or transport is not authorized")

type NodeMode struct {
	NodeUUID       string     `gorm:"primaryKey;type:varchar(64)" json:"node_uuid"`
	Mode           string     `gorm:"not null" json:"mode"`
	PendingGrantID string     `json:"pending_grant_id,omitempty"`
	FenceSequence  uint64     `gorm:"not null" json:"fence_sequence"`
	ConfirmedAt    *time.Time `json:"confirmed_at,omitempty"`
	LastRenewedAt  *time.Time `json:"last_renewed_at,omitempty"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

func (NodeMode) TableName() string { return "pki_node_auth_modes" }

type Audit struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	NodeUUID  string    `gorm:"index" json:"node_uuid"`
	Actor     string    `json:"actor"`
	Event     string    `json:"event"`
	Detail    string    `json:"detail"`
	CreatedAt time.Time `json:"created_at"`
}

func (Audit) TableName() string { return "pki_machine_audits" }

type Service struct {
	db            *gorm.DB
	pki           *pki.Service
	fence         *fenceStore
	gate          sync.RWMutex
	authorization sync.RWMutex
	renewalMu     sync.Mutex
	runtime       *connectionRuntime
	lease         func()
	closeOnce     sync.Once
	closeErr      error
	onChange      func(string, string)
	enrollment    *enroll.Service
	publicKey     func() (string, string, bool)
}

var defaultMu sync.RWMutex
var defaultService *Service

func Default() *Service     { defaultMu.RLock(); defer defaultMu.RUnlock(); return defaultService }
func SetDefault(s *Service) { defaultMu.Lock(); defaultService = s; defaultMu.Unlock() }
func New(db *gorm.DB, pk *pki.Service, stateDir string) (*Service, error) {
	if db == nil {
		return nil, errors.New("nil machine database")
	}
	if err := db.AutoMigrate(&NodeMode{}, &Audit{}, &Renewal{}); err != nil {
		return nil, err
	}
	fence, err := openFence(stateDir)
	if err != nil {
		return nil, err
	}
	service := &Service{db: db, pki: pk, fence: fence}
	service.runtime = newConnectionRuntime(service)
	return service, nil
}
func (s *Service) Close() error {
	s.closeOnce.Do(func() {
		s.runtime.close()
		s.gate.Lock()
		defer s.gate.Unlock()
		if s.lease != nil {
			s.lease()
			s.lease = nil
		}
		s.closeErr = s.fence.root.Close()
	})
	return s.closeErr
}
func (s *Service) SetOnChange(fn func(string, string)) {
	s.gate.Lock()
	s.onChange = fn
	s.gate.Unlock()
}
func (s *Service) auditTx(tx *gorm.DB, node, actor, event, detail string, now time.Time) error {
	return tx.Create(&Audit{NodeUUID: node, Actor: actor, Event: event, Detail: detail, CreatedAt: now}).Error
}
func (s *Service) modeTx(tx *gorm.DB, node string) (NodeMode, error) {
	var mode NodeMode
	err := tx.Where("node_uuid = ?", node).First(&mode).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return NodeMode{NodeUUID: node, Mode: ModeLegacy}, nil
	}
	if err != nil {
		return mode, err
	}
	switch mode.Mode {
	case ModeLegacy, ModeMigrationPending, ModeMTLSOnly, ModeSuspended, ModeRevoked:
	default:
		return mode, ErrIntegrity
	}
	return mode, nil
}
func (s *Service) modeAndFenceTx(tx *gorm.DB, node string) (NodeMode, error) {
	mode, err := s.modeTx(tx, node)
	if err != nil {
		return mode, err
	}
	fence, err := s.fence.read()
	if err != nil {
		return mode, ErrIntegrity
	}
	entry, ok := fence.Nodes[node]
	if ok {
		if mode.FenceSequence != entry.Sequence || mode.Mode != entry.Mode {
			return mode, ErrIntegrity
		}
	} else if mode.FenceSequence != 0 || mode.Mode == ModeMTLSOnly || mode.Mode == ModeSuspended || mode.Mode == ModeRevoked {
		return mode, ErrIntegrity
	}
	return mode, nil
}
func (s *Service) AllowLegacy(ctx context.Context, node string) bool {
	if s == nil || node == "" {
		return false
	}
	s.gate.RLock()
	defer s.gate.RUnlock()
	mode, err := s.modeAndFenceTx(s.db.WithContext(ctx), node)
	if err == nil && s.pki != nil {
		err = s.pki.CheckNodeIdentityStateTx(s.db.WithContext(ctx), node)
	}
	return err == nil && (mode.Mode == ModeLegacy || mode.Mode == ModeMigrationPending)
}
func (s *Service) Mode(ctx context.Context, node string) (NodeMode, error) {
	s.gate.RLock()
	defer s.gate.RUnlock()
	return s.modeAndFenceTx(s.db.WithContext(ctx), node)
}

// transitionTx persists the restrictive fence BEFORE the DB commit. A failed
// transaction can only make access stricter; it cannot revive the old token.
// Caller owns gate.Lock and the cross-process fence lock.
func (s *Service) transitionTx(tx *gorm.DB, mode NodeMode, next, actor, reason string, now time.Time) error {
	doc, err := s.fence.read()
	if err != nil {
		return ErrIntegrity
	}
	old, has := doc.Nodes[mode.NodeUUID]
	if has && old.Mode == ModeRevoked && next != ModeRevoked {
		return ErrDenied
	}
	if next != ModeMTLSOnly && next != ModeSuspended && next != ModeRevoked {
		return ErrDenied
	}
	doc.Sequence++
	entry := fenceEntry{Sequence: doc.Sequence, Mode: next, UpdatedAt: now}
	doc.Nodes[mode.NodeUUID] = entry
	if err = s.fence.save(doc); err != nil {
		return err
	}
	mode.Mode = next
	mode.FenceSequence = entry.Sequence
	mode.UpdatedAt = now
	if next == ModeMTLSOnly && mode.ConfirmedAt == nil {
		mode.ConfirmedAt = &now
	}
	if err = tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&mode).Error; err != nil {
		return err
	}
	return s.auditTx(tx, mode.NodeUUID, actor, "auth."+next, reason, now)
}

func (s *Service) SetMode(ctx context.Context, node, next, actor, reason string, now time.Time) error {
	if next != ModeSuspended && next != ModeRevoked {
		return ErrDenied
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	s.authorization.Lock()
	s.gate.Lock()
	hook := s.onChange
	defer func() {
		s.gate.Unlock()
		s.authorization.Unlock()
		if hook != nil {
			hook(node, "")
		}
	}()
	release, err := lockFile(s.fence.root)
	if err != nil {
		return err
	}
	defer release()
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		mode, err := s.modeAndFenceTx(tx, node)
		if err != nil {
			return err
		}
		var client models.Client
		if e := tx.Select("uuid").Where("uuid = ?", node).First(&client).Error; e != nil {
			var identity pki.NodeIdentity
			if e = tx.Where("node_uuid = ?", node).First(&identity).Error; e != nil {
				return ErrDenied
			}
		}
		return s.transitionTx(tx, mode, next, actor, reason, now)
	})
	return err
}

// ReconcileMode is explicit administrator recovery after an interrupted commit
// or SQLite restore. It copies only the external restrictive state into SQLite.
func (s *Service) ReconcileMode(ctx context.Context, node, actor string, now time.Time) error {
	s.authorization.Lock()
	defer s.authorization.Unlock()
	s.gate.Lock()
	defer s.gate.Unlock()
	release, err := lockFile(s.fence.root)
	if err != nil {
		return err
	}
	defer release()
	doc, err := s.fence.read()
	if err != nil {
		return ErrIntegrity
	}
	entry, ok := doc.Nodes[node]
	if !ok {
		return ErrDenied
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		mode, err := s.modeTx(tx, node)
		if err != nil {
			return err
		}
		mode.Mode = entry.Mode
		mode.FenceSequence = entry.Sequence
		mode.UpdatedAt = now
		if err = tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&mode).Error; err != nil {
			return err
		}
		return s.auditTx(tx, node, actor, "auth.reconcile", "restored restrictive external fence; legacy remains disabled", now)
	})
}

// Verify rechecks both positive PKI registration and transport mode. The
// certificate bytes, never a UUID parameter, define the machine identity.
func (s *Service) Verify(ctx context.Context, chain []byte, allowPending bool, now time.Time) (*pki.VerifiedIdentity, error) {
	if s == nil || s.pki == nil || !s.pki.Enabled() || !s.pki.Authority().Managed() {
		return nil, ErrDenied
	}
	var verified *pki.VerifiedIdentity
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		verified, err = s.pki.VerifyRegisteredClientCertificateTx(tx, chain, now)
		if err != nil {
			return err
		}
		if err = s.checkRetirement(verified.NodeUUID, verified.SerialNumber, now); err != nil {
			return err
		}
		mode, err := s.modeAndFenceTx(tx, verified.NodeUUID)
		if err != nil {
			return err
		}
		if mode.Mode == ModeMTLSOnly {
			return nil
		}
		if !allowPending {
			return ErrDenied
		}
		var grant enroll.EnrollmentGrant
		if err := tx.Where("node_uuid = ? AND issued_certificate_serial = ? AND status = ?", verified.NodeUUID, verified.SerialNumber, enroll.GrantStatusConsumed).First(&grant).Error; err != nil {
			return ErrDenied
		}
		if mode.Mode == ModeMigrationPending && mode.PendingGrantID == grant.GrantID {
			return nil
		}
		// P10.3 enrolled new identities predate the mode table. They may confirm
		// only when no pre-existing monitoring node would be taken over.
		if mode.Mode == ModeLegacy && grant.EnrollmentPurpose == enroll.PurposeNewNode {
			var count int64
			if err := tx.Model(&models.Client{}).Where("uuid = ?", verified.NodeUUID).Count(&count).Error; err != nil {
				return err
			}
			if count == 0 {
				return nil
			}
		}
		return ErrDenied
	})
	if err != nil {
		return nil, err
	}
	return verified, nil
}
func (s *Service) WithNode(ctx context.Context, node string, fn func() error) error {
	s.gate.RLock()
	defer s.gate.RUnlock()
	mode, err := s.modeAndFenceTx(s.db.WithContext(ctx), node)
	if err != nil || mode.Mode != ModeMTLSOnly {
		return ErrDenied
	}
	return fn()
}
func StateDirectory() string {
	if value := os.Getenv("PIEROPS_IDENTITY_STATE_DIR"); value != "" {
		return value
	}
	return "./data/pierops-identity"
}

func (s *Service) AcquireRuntimeLease() error {
	s.gate.Lock()
	defer s.gate.Unlock()
	if s.lease != nil {
		return nil
	}
	release, err := runtimeLease(s.fence.root)
	if err != nil {
		return err
	}
	s.lease = release
	return nil
}
