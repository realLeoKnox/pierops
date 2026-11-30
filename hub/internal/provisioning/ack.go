package provisioning

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/komari-monitor/komari/database/models"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	"gorm.io/gorm"
)

var ErrAckConflict = errors.New("configuration acknowledgement conflict")

// Immutable per-node/revision receipts, migrated only by explicit Store.Migrate.
// Original transport attribution is retained on identical retries, including
// retries after certificate rotation; no receipt claims that a config applied.
type configReceipt struct {
	NodeUUID           string `gorm:"primaryKey;type:varchar(36)"`
	Revision           uint64 `gorm:"primaryKey;autoIncrement:false"`
	Digest             string `gorm:"not null"`
	Serial             string `gorm:"not null"`
	Fingerprint        string `gorm:"not null"`
	ReceivedAt         int64  `gorm:"not null"`
	PublicationAuditID uint64 `gorm:"not null"`
	AuditID            uint64 `gorm:"not null;uniqueIndex"`
}

func (configReceipt) TableName() string { return "provisioning_config_receipts" }
func receiptDetails(row configReceipt) string {
	return fmt.Sprintf("revision=%d digest=%s publication_audit_id=%d serial=%s fingerprint=%s", row.Revision, row.Digest, row.PublicationAuditID, row.Serial, row.Fingerprint)
}
func receiptResult(row configReceipt) v2.ConfigReceipt {
	return v2.ConfigReceipt{Version: v2.ConfigAckVersion, NodeUUID: row.NodeUUID, Mode: v2.ConfigCandidateAccepted, Revision: row.Revision, Digest: row.Digest, ReceivedAt: row.ReceivedAt, PublicationAuditID: row.PublicationAuditID, AuditID: row.AuditID}
}
func lowerHex(value string, size int) bool {
	if len(value) != size {
		return false
	}
	for _, c := range value {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}

// A receipt head prevents isolated record deletion from silently rewinding the
// reported watermark. Whole-database rollback still needs an external fence.
func checkReceiptHead(tx *gorm.DB, head configHead) error {
	var max struct{ Revision uint64 }
	if err := tx.Model(&configReceipt{}).Select("COALESCE(MAX(revision),0) AS revision").Where("node_uuid = ?", head.NodeUUID).Scan(&max).Error; err != nil {
		return err
	}
	if max.Revision != head.ReceiptRevision || head.ReceiptRevision > head.Revision {
		return ErrStoreIntegrity
	}
	return nil
}

// Preserve PKI's full certificate fingerprint domain instead of accepting an
// untyped bare digest or silently rewriting verified identity metadata.
func certificateFingerprint(value string) bool {
	return strings.HasPrefix(value, "sha256:") && lowerHex(strings.TrimPrefix(value, "sha256:"), 64)
}

func (s *Store) checkReceipt(tx *gorm.DB, row configReceipt) error {
	ack := v2.ConfigAck{Version: v2.ConfigAckVersion, Mode: v2.ConfigCandidateAccepted, Revision: row.Revision, Digest: row.Digest}
	if receiptResult(row).ValidateFor(row.NodeUUID, ack) != nil || !lowerHex(row.Serial, 32) || !certificateFingerprint(row.Fingerprint) {
		return ErrStoreIntegrity
	}
	var publication configRevision
	if tx.Where("node_uuid = ? AND revision = ?", row.NodeUUID, row.Revision).First(&publication).Error != nil {
		return ErrStoreIntegrity
	}
	if _, err := s.checkRow(tx, publication); err != nil {
		return err
	}
	if publication.EnvelopeDigest != row.Digest || publication.AuditID != row.PublicationAuditID {
		return ErrStoreIntegrity
	}
	var audit models.OperationAudit
	if tx.Where("id = ?", row.AuditID).First(&audit).Error != nil {
		return ErrStoreIntegrity
	}
	if audit.Actor != row.NodeUUID || audit.ClientUUID != row.NodeUUID || audit.Action != "config.ack" || audit.Outcome != "ok" || audit.Reason != "candidate_reported" || audit.Details != receiptDetails(row) || audit.Time.Unix() != row.ReceivedAt {
		return ErrStoreIntegrity
	}
	return nil
}

// Acknowledge is internal: node/serial/fingerprint must come from the current
// verified machine context under WithIdentity. Expired published candidates can
// still be reported; this records receipt, not permission to apply them now.
func (s *Store) acknowledge(ctx context.Context, node, serial, fingerprint string, ack v2.ConfigAck) (v2.ConfigReceipt, error) {
	if ack.Validate() != nil || !lowerHex(serial, 32) || !certificateFingerprint(fingerprint) {
		return v2.ConfigReceipt{}, ErrInvalidPublish
	}
	var result v2.ConfigReceipt
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Acquire SQLite writer lock before any read, including across Store instances.
		locked := tx.Model(&configHead{}).Where("node_uuid = ?", node).UpdateColumn("revision", gorm.Expr("revision"))
		if locked.Error != nil {
			return locked.Error
		}
		if err := s.admit(tx); err != nil {
			return err
		}
		if locked.RowsAffected != 1 {
			if err := checkHead(tx, configHead{NodeUUID: node}); err != nil {
				return err
			}
			if err := checkReceiptHead(tx, configHead{NodeUUID: node}); err != nil {
				return err
			}
			return ErrNoConfiguration
		}
		var head configHead
		if err := tx.Where("node_uuid = ?", node).First(&head).Error; err != nil {
			return err
		}
		if err := checkHead(tx, head); err != nil {
			return err
		}
		if err := checkReceiptHead(tx, head); err != nil {
			return err
		}
		if ack.Revision > head.Revision {
			return ErrAckConflict
		}
		var current configRevision
		if tx.Where("node_uuid = ? AND revision = ?", node, head.Revision).First(&current).Error != nil {
			return ErrStoreIntegrity
		}
		if _, err := s.checkRow(tx, current); err != nil {
			return err
		}

		var latest configReceipt
		err := tx.Where("node_uuid = ?", node).Order("revision DESC").First(&latest).Error
		if err == nil {
			if latest.Revision > head.Revision {
				return ErrStoreIntegrity
			}
			if err = s.checkReceipt(tx, latest); err != nil {
				return err
			}
			if ack.Revision < latest.Revision {
				return ErrAckConflict
			}
			if ack.Revision == latest.Revision {
				if ack.Digest != latest.Digest {
					return ErrAckConflict
				}
				result = receiptResult(latest)
				return nil
			}
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		var publication configRevision
		if err = tx.Where("node_uuid = ? AND revision = ?", node, ack.Revision).First(&publication).Error; err != nil {
			return ErrStoreIntegrity
		}
		if _, err = s.checkRow(tx, publication); err != nil {
			return err
		}
		if publication.EnvelopeDigest != ack.Digest {
			return ErrAckConflict
		}
		now := s.clock().UTC()
		if now.Unix() <= 0 || latest.ReceivedAt > now.Unix() {
			return ErrStoreIntegrity
		}
		row := configReceipt{NodeUUID: node, Revision: ack.Revision, Digest: ack.Digest, Serial: serial, Fingerprint: fingerprint, ReceivedAt: now.Unix(), PublicationAuditID: publication.AuditID}
		audit := models.OperationAudit{Actor: node, ClientUUID: node, Action: "config.ack", Outcome: "ok", Reason: "candidate_reported", Details: receiptDetails(row), Time: now}
		if err = tx.Create(&audit).Error; err != nil {
			return err
		}
		row.AuditID = audit.ID
		if err = tx.Create(&row).Error; err != nil {
			return err
		}

		updated := tx.Model(&configHead{}).Where("node_uuid = ? AND receipt_revision = ?", node, head.ReceiptRevision).Update("receipt_revision", row.Revision)
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return ErrStoreIntegrity
		}
		result = receiptResult(row)
		return nil
	})
	if err != nil {
		return v2.ConfigReceipt{}, err
	}
	return result, nil
}

// ReceiptState separates the latest publication from the latest node report.
// Neither absence nor an old receipt is rendered as successful application.
type ReceiptState struct {
	PublishedRevision uint64            `json:"published_revision"`
	Receipt           *v2.ConfigReceipt `json:"receipt"`
}

func (s *Store) receipt(ctx context.Context, node string) (ReceiptState, error) {
	var result ReceiptState
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := s.admit(tx); err != nil {
			return err
		}
		var head configHead
		if err := tx.Where("node_uuid = ?", node).First(&head).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				if e := checkHead(tx, configHead{NodeUUID: node}); e != nil {
					return e
				}
				if e := checkReceiptHead(tx, configHead{NodeUUID: node}); e != nil {
					return e
				}
				return ErrNoConfiguration
			}
			return err
		}
		if err := checkHead(tx, head); err != nil {
			return err
		}
		if err := checkReceiptHead(tx, head); err != nil {
			return err
		}
		if head.Revision == 0 {
			return ErrNoConfiguration
		}
		var publication configRevision
		if tx.Where("node_uuid = ? AND revision = ?", node, head.Revision).First(&publication).Error != nil {
			return ErrStoreIntegrity
		}
		if _, err := s.checkRow(tx, publication); err != nil {
			return err
		}
		result.PublishedRevision = head.Revision
		var row configReceipt
		err := tx.Where("node_uuid = ?", node).Order("revision DESC").First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if row.Revision > head.Revision {
			return ErrStoreIntegrity
		}
		if err = s.checkReceipt(tx, row); err != nil {
			return err
		}
		receipt := receiptResult(row)
		result.Receipt = &receipt
		return nil
	})
	if err != nil {
		return ReceiptState{}, err
	}
	return result, nil
}
