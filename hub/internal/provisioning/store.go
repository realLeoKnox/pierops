package provisioning

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/komari-monitor/komari/database/models"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrStoreIntegrity  = errors.New("configuration store integrity check failed")
	ErrRequestConflict = errors.New("configuration request id already used for different input")
	ErrNoConfiguration = errors.New("no published configuration")
	ErrInvalidPublish  = errors.New("invalid configuration publication metadata")
	ErrNodeNotFound    = errors.New("configuration target does not exist")
)

var publicationID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@-]{0,63}$`)

// These tables are migrated only by explicit Migrate calls. Hub startup does
// not create or expose the store yet.
type configHead struct {
	NodeUUID        string `gorm:"primaryKey;type:varchar(36)"`
	Revision        uint64 `gorm:"not null"`
	ReceiptRevision uint64 `gorm:"not null;default:0"`
}

func (configHead) TableName() string { return "provisioning_config_heads" }

type configRevision struct {
	NodeUUID       string `gorm:"primaryKey;type:varchar(36);uniqueIndex:idx_config_request,priority:1"`
	Revision       uint64 `gorm:"primaryKey;autoIncrement:false"`
	RequestID      string `gorm:"not null;uniqueIndex:idx_config_request,priority:2"`
	Actor          string `gorm:"not null"`
	ProposalDigest string `gorm:"not null"`
	EnvelopeDigest string `gorm:"not null"`
	Envelope       string `gorm:"not null;type:text"`
	IssuedAt       int64  `gorm:"not null"`
	AuditID        uint64 `gorm:"not null;uniqueIndex"`
}

func (configRevision) TableName() string { return "provisioning_config_revisions" }

// Publication is returned only after transaction commit. It is neither Agent
// acknowledgement nor permission to apply; no private key is stored here.
type Publication struct {
	NodeUUID  string          `json:"node_uuid"`
	Revision  uint64          `json:"revision"`
	RequestID string          `json:"request_id"`
	Digest    string          `json:"digest"`
	AuditID   uint64          `json:"audit_id"`
	Signed    v2.SignedConfig `json:"signed"`
}

type Store struct {
	db             *gorm.DB
	signer         *Signer
	clock          func() time.Time
	fence          *storeFence
	administrative bool
	reviewDeadline int64
	insideFence    bool
	inventory      func() ([]ed25519.PublicKey, error)
}

// NewStore does not migrate or start anything. Only SQLite is supported. The
// owner/step-up/CSRF and mTLS admission adapters are future independent gates;
// trusted internal callers must perform those checks before using this store.
func NewStore(db *gorm.DB, signer *Signer, clock func() time.Time) (*Store, error) {
	if db == nil || db.Dialector.Name() != "sqlite" || signer == nil || len(signer.key) != ed25519.PrivateKeySize {
		return nil, errors.New("configuration store requires SQLite and a signer")
	}
	if clock == nil {
		clock = time.Now
	}
	return &Store{db: db, signer: signer, clock: clock}, nil
}

func (s *Store) Migrate(ctx context.Context) error {
	if err := s.admit(s.db.WithContext(ctx)); err != nil {
		return err
	}
	return s.db.WithContext(ctx).AutoMigrate(&configHead{}, &configRevision{}, &configReceipt{}, &fenceMarker{}, &models.OperationAudit{})
}

func configDigest(b []byte) string { sum := sha256.Sum256(b); return hex.EncodeToString(sum[:]) }

func auditDetails(row configRevision) string {
	return fmt.Sprintf("revision=%d request_id=%s digest=%s", row.Revision, row.RequestID, row.EnvelopeDigest)
}

// Detect a missing/rewound head when newer history still exists. This cannot
// detect an internally consistent restore of the entire database.
func checkHead(tx *gorm.DB, head configHead) error {
	var latest struct{ Revision uint64 }
	if err := tx.Model(&configRevision{}).Select("COALESCE(MAX(revision), 0) AS revision").Where("node_uuid = ?", head.NodeUUID).Scan(&latest).Error; err != nil {
		return err
	}
	if head.Revision > math.MaxInt64 || latest.Revision != head.Revision {
		return ErrStoreIntegrity
	}
	return nil
}

// checkRow verifies at original issue time so an expired previous revision
// does not block a fresh publication. Current adds a live validity check.
func (s *Store) checkRow(tx *gorm.DB, row configRevision) (Publication, error) {
	if row.Revision == 0 || row.Revision > math.MaxInt64 || row.AuditID == 0 || !publicationID.MatchString(row.Actor) || !publicationID.MatchString(row.RequestID) || len(row.Envelope) > v2.MaxSignedConfigBytes || configDigest([]byte(row.Envelope)) != row.EnvelopeDigest {
		return Publication{}, ErrStoreIntegrity
	}
	e, err := v2.DecodeSignedConfig(strings.NewReader(row.Envelope))
	if err != nil {
		return Publication{}, ErrStoreIntegrity
	}
	p, err := s.signer.verify(e, row.NodeUUID, row.Revision-1, time.Unix(row.IssuedAt, 0), true)
	if err != nil {
		return Publication{}, ErrStoreIntegrity
	}
	if p.IssuedAt != row.IssuedAt {
		return Publication{}, ErrStoreIntegrity
	}
	b, err := v2.CanonicalConfigProposal(p, row.NodeUUID, row.Revision-1, time.Unix(row.IssuedAt, 0))
	if err != nil || configDigest(b) != row.ProposalDigest {
		return Publication{}, ErrStoreIntegrity
	}
	var audit models.OperationAudit
	if err = tx.Where("id = ?", row.AuditID).First(&audit).Error; err != nil {
		return Publication{}, ErrStoreIntegrity
	}
	if audit.Actor != row.Actor || audit.ClientUUID != row.NodeUUID || audit.Action != "config.publish" || audit.Outcome != "ok" || audit.Reason != "revision_published" || audit.Details != auditDetails(row) {
		return Publication{}, ErrStoreIntegrity
	}
	return Publication{NodeUUID: row.NodeUUID, Revision: row.Revision, RequestID: row.RequestID, Digest: row.EnvelopeDigest, AuditID: row.AuditID, Signed: e}, nil
}

// Publish is a trusted internal persistence boundary, not an authorization
// API. Actor must come from authenticated server context, never an Agent DTO.
// No signed result escapes a failed transaction. SQLite write acquisition plus
// conditional head update and unique revision/request indexes protect CAS
// across independent Store instances, without relying on a process mutex.
func (s *Store) publish(ctx context.Context, node, actor, requestID string, proposal v2.ConfigProposal) (Publication, error) {
	if !publicationID.MatchString(actor) || !publicationID.MatchString(requestID) || len(requestID) < 8 || proposal.Revision > math.MaxInt64 {
		return Publication{}, ErrInvalidPublish
	}
	now := s.clock().UTC()
	canonical, err := v2.CanonicalConfigProposal(proposal, node, proposal.BaseRevision, now)
	if err != nil {
		return Publication{}, err
	}
	// Canonical roundtrip makes an owned snapshot before entering the transaction.
	proposal, err = v2.DecodeConfigProposal(bytes.NewReader(canonical))
	if err != nil {
		return Publication{}, err
	}
	var result Publication
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// INSERT ... DO NOTHING obtains SQLite's writer lock before reading the
		// head, avoiding deferred read-to-write promotion races.
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&configHead{NodeUUID: node}).Error; err != nil {
			return err
		}
		if err := s.admit(tx); err != nil {
			return err
		}
		var count int64
		if err := tx.Model(&models.Client{}).Where("uuid = ?", node).Count(&count).Error; err != nil {
			return err
		}
		if count != 1 {
			return ErrNodeNotFound
		}
		var head configHead
		if err := tx.Where("node_uuid = ?", node).First(&head).Error; err != nil {
			return err
		}
		if err := checkHead(tx, head); err != nil {
			return err
		}
		if head.Revision > 0 {
			var previous configRevision
			if tx.Where("node_uuid = ? AND revision = ?", node, head.Revision).First(&previous).Error != nil {
				return ErrStoreIntegrity
			}
			if _, err := s.checkRow(tx, previous); err != nil {
				return err
			}
		} else {
			if err := tx.Model(&configRevision{}).Where("node_uuid = ?", node).Count(&count).Error; err != nil {
				return err
			}
			if count != 0 {
				return ErrStoreIntegrity
			}
		}
		var prior configRevision
		err := tx.Where("node_uuid = ? AND request_id = ?", node, requestID).First(&prior).Error
		if err == nil {
			if prior.Actor != actor || prior.ProposalDigest != configDigest(canonical) {
				return ErrRequestConflict
			}
			if prior.Revision > head.Revision {
				return ErrStoreIntegrity
			}
			var err error
			result, err = s.checkRow(tx, prior)
			return err
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if proposal.BaseRevision != head.Revision {
			return v2.ErrConfigRevision
		}
		now = s.clock().UTC()
		if s.reviewDeadline != 0 && now.Unix() >= s.reviewDeadline {
			return v2.ErrConfigRevision
		}
		signed, err := s.signer.Sign(node, head.Revision, proposal, now)
		if err != nil {
			return err
		}
		encoded, err := json.Marshal(signed)
		if err != nil {
			return err
		}
		row := configRevision{NodeUUID: node, Revision: proposal.Revision, RequestID: requestID, Actor: actor, ProposalDigest: configDigest(canonical), EnvelopeDigest: configDigest(encoded), Envelope: string(encoded), IssuedAt: proposal.IssuedAt}
		audit := models.OperationAudit{Actor: actor, Action: "config.publish", ClientUUID: node, Outcome: "ok", Reason: "revision_published", Details: auditDetails(row), Time: now}
		if err = tx.Create(&audit).Error; err != nil {
			return err
		}
		row.AuditID = audit.ID
		if err = tx.Create(&row).Error; err != nil {
			return err
		}
		updated := tx.Model(&configHead{}).Where("node_uuid = ? AND revision = ?", node, head.Revision).Update("revision", row.Revision)
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return v2.ErrConfigRevision
		}
		result = Publication{NodeUUID: node, Revision: row.Revision, RequestID: requestID, Digest: row.EnvelopeDigest, AuditID: row.AuditID, Signed: signed}
		return nil
	})
	if err != nil {
		return Publication{}, err
	}
	return result, nil
}

// Current is an internal snapshot read, not a machine endpoint. Callers must
// bind node to verified mTLS identity before exposing it. It never falls back
// to an older revision when the latest is invalid or expired.
func (s *Store) current(ctx context.Context, node string) (Publication, error) {
	var result Publication
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := s.admit(tx); err != nil {
			return err
		}
		var head configHead
		if err := tx.Where("node_uuid = ?", node).First(&head).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				if err := checkHead(tx, configHead{NodeUUID: node}); err != nil {
					return err
				}
				return ErrNoConfiguration
			}
			return err
		}
		if err := checkHead(tx, head); err != nil {
			return err
		}
		if head.Revision == 0 {
			return ErrNoConfiguration
		}
		var row configRevision
		if err := tx.Where("node_uuid = ? AND revision = ?", node, head.Revision).First(&row).Error; err != nil {
			return ErrStoreIntegrity
		}
		var err error
		result, err = s.checkRow(tx, row)
		if err != nil {
			return err
		}
		_, err = s.signer.verify(result.Signed, node, head.Revision-1, s.clock().UTC(), false)
		return err
	})
	if err != nil {
		return Publication{}, err
	}
	return result, nil
}
