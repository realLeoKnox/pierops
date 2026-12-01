package provisioning

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/komari-monitor/komari/database/models"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	"gorm.io/gorm"
)

// Activity is a separately audited machine claim. The candidate receipt is
// unchanged. Heartbeat freshness is volatile transport metadata, not audit.
type Activity struct {
	NodeUUID          string                `json:"node_uuid"`
	Report            v2.ConfigActiveReport `json:"report"`
	ReceivedAt        int64                 `json:"received_at"`
	Serial            string                `json:"serial_number"`
	Fingerprint       string                `json:"certificate_fingerprint"`
	AuditID           uint64                `json:"audit_id"`
	AcceptedExpiresAt int64                 `json:"accepted_expires_at"`
	ActiveExpiresAt   int64                 `json:"active_expires_at"`
}
type activityPayload struct {
	Report      v2.ConfigActiveReport `json:"report"`
	Serial      string                `json:"serial_number"`
	Fingerprint string                `json:"certificate_fingerprint"`
}
type ActivityState struct {
	TrustGeneration   uint64    `json:"trust_generation"`
	TrustKeyID        string    `json:"trust_key_id"`
	ActiveKeyAllowed  bool      `json:"active_key_allowed"`
	PublishedRevision uint64    `json:"published_revision"`
	Activity          *Activity `json:"activity"`
}

func (s *Store) validateActiveClaim(tx *gorm.DB, node string, r v2.ConfigActiveReport, at time.Time) (int64, error) {
	if r.Validate() != nil {
		return 0, ErrAckConflict
	}
	var receipt configReceipt
	if tx.Where("node_uuid = ? AND revision = ?", node, r.AcceptedRevision).First(&receipt).Error != nil {
		return 0, ErrAckConflict
	}
	if e := s.checkReceipt(tx, receipt); e != nil {
		return 0, e
	}
	if r.ActiveRevision == 0 {
		return 0, nil
	}
	var row configRevision
	if tx.Where("node_uuid = ? AND revision = ?", node, r.ActiveRevision).First(&row).Error != nil {
		return 0, ErrAckConflict
	}
	p, e := s.checkRow(tx, row)
	if e != nil {
		return 0, e
	}
	if row.EnvelopeDigest != r.ActiveDigest {
		return 0, ErrAckConflict
	}
	// Historical claim validation uses the server's original receipt time.
	proposal, e := s.signer.verify(p.Signed, node, r.ActiveRevision-1, time.Unix(row.IssuedAt, 0), true)
	if e != nil {
		return 0, e
	}
	if r.ApplyStatus == "active" {
		if at.Unix() < proposal.IssuedAt || at.Unix() >= proposal.ExpiresAt || r.Effective.ReportSeconds != float64(proposal.Monitoring.ReportIntervalSeconds) || r.Effective.BasicMinutes != proposal.Monitoring.BasicInfoMinutes {
			return 0, ErrAckConflict
		}
	}
	if r.ApplyStatus == "expired" && at.Unix() < proposal.ExpiresAt {
		return 0, ErrAckConflict
	}
	return proposal.ExpiresAt, nil
}
func (s *Store) decodeActivity(tx *gorm.DB, row models.OperationAudit) (Activity, error) {
	var payload activityPayload
	if row.ID == 0 || row.Actor != row.ClientUUID || row.Action != "config.active" || row.Outcome != "ok" || row.Reason != "machine_reported" || row.Time.Unix() <= 0 || len(row.Details) > v2.MaxConfigAckBytes || json.Unmarshal([]byte(row.Details), &payload) != nil {
		return Activity{}, ErrStoreIntegrity
	}
	canonical, _ := json.Marshal(payload)
	if !bytes.Equal(canonical, []byte(row.Details)) || !lowerHex(payload.Serial, 32) || !certificateFingerprint(payload.Fingerprint) {
		return Activity{}, ErrStoreIntegrity
	}
	expires, e := s.validateActiveClaim(tx, row.ClientUUID, payload.Report, row.Time)
	if e != nil {
		return Activity{}, e
	}
	var accepted configRevision
	if e := tx.Where("node_uuid = ? AND revision = ?", row.ClientUUID, payload.Report.AcceptedRevision).First(&accepted).Error; e != nil {
		return Activity{}, e
	}
	publication, e := s.checkRow(tx, accepted)
	if e != nil {
		return Activity{}, e
	}
	proposal, e := s.signer.verify(publication.Signed, row.ClientUUID, accepted.Revision-1, time.Unix(accepted.IssuedAt, 0), true)
	if e != nil {
		return Activity{}, e
	}
	return Activity{NodeUUID: row.ClientUUID, Report: payload.Report, ReceivedAt: row.Time.Unix(), Serial: payload.Serial, Fingerprint: payload.Fingerprint, AuditID: row.ID, ActiveExpiresAt: expires, AcceptedExpiresAt: proposal.ExpiresAt}, nil
}
func (s *Store) RecordActivity(ctx context.Context, node, serial, fingerprint string, r v2.ConfigActiveReport) (Activity, error) {
	return guardedResult(s, ctx, true, func(s *Store) (Activity, error) {
		var result Activity
		if r.Validate() != nil || !lowerHex(serial, 32) || !certificateFingerprint(fingerprint) {
			return result, ErrAckConflict
		}
		e := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if e := tx.Exec("UPDATE provisioning_config_heads SET revision = revision WHERE node_uuid = ?", node).Error; e != nil {
				return e
			}
			if e := s.admit(tx); e != nil {
				return e
			}
			var head configHead
			if tx.Where("node_uuid = ?", node).First(&head).Error != nil {
				return ErrNoConfiguration
			}
			if e := checkHead(tx, head); e != nil {
				return e
			}
			if e := checkReceiptHead(tx, head); e != nil {
				return e
			}
			if head.ReceiptRevision != r.AcceptedRevision {
				return ErrAckConflict
			}
			now := s.clock().UTC()
			if r.ApplyStatus == "active" {
				var active configRevision
				if tx.Where("node_uuid = ? AND revision = ?", node, r.ActiveRevision).First(&active).Error != nil {
					return ErrAckConflict
				}
				envelope, e := v2.DecodeSignedConfig(bytes.NewBufferString(active.Envelope))
				if e != nil || !s.signer.canUse(envelope.KeyID) {
					return v2.ErrConfigTrust
				}
			}
			generation := uint64(0)
			if policy := s.signer.policy(); policy != nil {
				generation = policy.Generation
			}
			if r.TrustGeneration > generation {
				return v2.ErrConfigTrust
			}
			if _, e := s.validateActiveClaim(tx, node, r, now); e != nil {
				return e
			}
			var previous models.OperationAudit
			e := tx.Where("action = ? AND client_uuid = ?", "config.active", node).Order("id DESC").First(&previous).Error
			if e == nil {
				old, e := s.decodeActivity(tx, previous)
				if e != nil {
					return e
				}
				if old.ReceivedAt > now.Unix() || r.AcceptedRevision < old.Report.AcceptedRevision || r.ActiveRevision < old.Report.ActiveRevision {
					return ErrAckConflict
				}
				// Identical reports and certificate renewals don't append audit traffic.
				if r == old.Report {
					result = old
					return nil
				}
			} else if !errors.Is(e, gorm.ErrRecordNotFound) {
				return e
			}
			raw, _ := json.Marshal(activityPayload{Report: r, Serial: serial, Fingerprint: fingerprint})
			row := models.OperationAudit{Actor: node, ClientUUID: node, Action: "config.active", Outcome: "ok", Reason: "machine_reported", Details: string(raw), Time: now}
			if e = tx.Create(&row).Error; e != nil {
				return e
			}
			result, e = s.decodeActivity(tx, row)
			return e
		})
		return result, e
	})
}
func (s *Store) Activity(ctx context.Context, node string) (ActivityState, error) {
	return guardedResult(s, ctx, false, func(s *Store) (ActivityState, error) {
		var result ActivityState
		e := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if e := s.admit(tx); e != nil {
				return e
			}
			var head configHead
			if tx.Where("node_uuid = ?", node).First(&head).Error != nil {
				return ErrNoConfiguration
			}
			if e := checkHead(tx, head); e != nil {
				return e
			}
			result.PublishedRevision = head.Revision
			result.TrustKeyID = s.signer.trustID()
			if p := s.signer.policy(); p != nil {
				result.TrustGeneration = p.Generation
				result.TrustKeyID = p.ActiveKeyID()
			}
			var row models.OperationAudit
			e := tx.Where("action = ? AND client_uuid = ?", "config.active", node).Order("id DESC").First(&row).Error
			if errors.Is(e, gorm.ErrRecordNotFound) {
				return nil
			}
			if e != nil {
				return e
			}
			activity, e := s.decodeActivity(tx, row)
			if e != nil {
				return e
			}
			if activity.Report.ActiveRevision > 0 {
				var active configRevision
				if e = tx.Where("node_uuid = ? AND revision = ?", node, activity.Report.ActiveRevision).First(&active).Error; e != nil {
					return e
				}
				envelope, e := v2.DecodeSignedConfig(bytes.NewBufferString(active.Envelope))
				if e != nil {
					return e
				}
				result.ActiveKeyAllowed = s.signer.canUse(envelope.KeyID)
			}
			result.Activity = &activity
			return nil
		})
		return result, e
	})
}
