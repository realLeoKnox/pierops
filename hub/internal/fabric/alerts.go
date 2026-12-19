package fabric

import (
	"context"
	"fmt"
	"time"

	"github.com/komari-monitor/komari/database/models"
	"gorm.io/gorm"
)

// Record clean samples too, so saving an older reference cannot reopen an incident.
type FabricAlertCursor struct {
	AllocationID uint `gorm:"primaryKey;autoIncrement:false"`
	NetworkID    uint `gorm:"index"`
	ObservedNS   int64
}

type FabricAlert struct {
	ID             uint       `json:"id" gorm:"primaryKey"`
	NetworkID      uint       `json:"network_id" gorm:"index"`
	AllocationID   uint       `json:"-"`
	NodeUUID       string     `json:"node_uuid"`
	Kind           string     `json:"kind"`
	FirstSeen      time.Time  `json:"first_seen"`
	LastSeen       time.Time  `json:"last_seen"`
	LastSnapshot   uint       `json:"last_snapshot"`
	Hits           int        `json:"hits"`
	Count          int        `json:"count"`
	AcknowledgedAt *time.Time `json:"acknowledged_at,omitempty"`
	AcknowledgedBy string     `json:"acknowledged_by,omitempty"`
	ClosedAt       *time.Time `json:"closed_at,omitempty"`
	Closure        string     `json:"closure,omitempty"`
}

// An absent key means there is insufficient evidence, not a clean observation.
func alertSignals(m SnapshotMember, revision int64) map[string]int {
	o := m.Sample
	signals := make(map[string]int)
	for _, k := range []string{"missing", "extra", "removed_key", "allowed_ips_changed"} {
		signals[k] = o.PeerIssues[k]
	}
	flag := func(k string, on bool) {
		signals[k] = 0
		if on {
			signals[k] = 1
		}
	}
	flag("revision", o.CommittedRevision != revision)
	if m.Fingerprint != "" {
		flag("key", o.Fingerprint != m.Fingerprint)
	}
	hub := m.Role == RoleHub
	if o.Forwarding != nil {
		flag("forwarding", *o.Forwarding != hub)
	}
	if hub && o.ForwardPolicy != "unknown" {
		flag("forward_drop", o.ForwardPolicy == "drop")
	}
	return signals
}

// Called only inside the snapshot transaction. Allocation identity separates re-joins.
func recordAlerts(tx *gorm.DB, snap FabricSnapshot, nodes []SnapshotMember) error {
	opened, cleared := 0, 0
	var cursors []FabricAlertCursor
	var active []FabricAlert
	if err := tx.Where("network_id = ?", snap.NetworkID).Find(&cursors).Error; err != nil {
		return err
	}
	if err := tx.Where("network_id = ? AND closed_at IS NULL", snap.NetworkID).Find(&active).Error; err != nil {
		return err
	}
	seen := map[uint]int64{}
	for _, c := range cursors {
		seen[c.AllocationID] = c.ObservedNS
	}
	open := map[uint]map[string]*FabricAlert{}
	for i := range active {
		a := &active[i]
		if open[a.AllocationID] == nil {
			open[a.AllocationID] = map[string]*FabricAlert{}
		}
		open[a.AllocationID][a.Kind] = a
	}
	for _, m := range nodes {
		id := m.allocationID
		previous := seen[id]
		delete(seen, id)
		current := open[id]
		delete(open, id)
		if m.Sample == nil || m.Sample.ObservedAt.UnixNano() <= previous {
			continue
		}
		at := m.Sample.ObservedAt.UTC()
		cursor := FabricAlertCursor{AllocationID: id, NetworkID: snap.NetworkID, ObservedNS: at.UnixNano()}
		if err := tx.Save(&cursor).Error; err != nil {
			return err
		}
		if a := current["forward_drop"]; a != nil && m.Role != RoleHub {
			a.ClosedAt, a.Closure = &at, "role_changed"
			if err := tx.Save(a).Error; err != nil {
				return err
			}
		}
		for kind, count := range alertSignals(m, snap.Revision) {
			a := current[kind]
			if count == 0 {
				if a == nil {
					continue
				}
				a.ClosedAt, a.Closure = &at, "cleared"
				cleared++
			} else {
				if a == nil {
					opened++
					a = &FabricAlert{NetworkID: snap.NetworkID, AllocationID: id, NodeUUID: m.UUID, Kind: kind, FirstSeen: at}
				}
				a.Hits++
				a.LastSnapshot, a.LastSeen, a.Count = snap.ID, at, count
				a.AcknowledgedAt, a.AcknowledgedBy = nil, ""
			}
			if err := tx.Save(a).Error; err != nil {
				return err
			}
		}
	}
	for _, group := range open {
		for _, a := range group {
			a.ClosedAt, a.Closure = &snap.CreatedAt, "left"
			if err := tx.Save(a).Error; err != nil {
				return err
			}
		}
	}
	for id := range seen {
		if err := tx.Delete(&FabricAlertCursor{}, id).Error; err != nil {
			return err
		}
	}
	if err := queueNotice(tx, snap, opened, cleared); err != nil {
		return err
	}
	var older []uint
	if err := tx.Model(&FabricAlert{}).Where("network_id = ? AND closed_at IS NOT NULL", snap.NetworkID).Order("closed_at DESC, id DESC").Offset(200).Pluck("id", &older).Error; err != nil {
		return err
	}
	if len(older) > 0 {
		return tx.Where("network_id = ? AND id IN ?", snap.NetworkID, older).Delete(&FabricAlert{}).Error
	}
	return nil
}

func (s *Store) Alerts(network uint) ([]FabricAlert, error) {
	rows := []FabricAlert{}
	err := s.db.Where("network_id = ?", network).Order("closed_at IS NULL DESC, closed_at DESC, last_seen DESC, id DESC").Find(&rows).Error
	return rows, err
}

func (s *Store) AcknowledgeAlert(ctx context.Context, network, id, snapshot uint, actor string) error {
	if actor == "" || actor == "anonymous" || snapshot == 0 {
		return ErrRevisionConflict
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		result := tx.Model(&FabricAlert{}).Where("network_id = ? AND id = ? AND last_snapshot = ? AND closed_at IS NULL AND acknowledged_at IS NULL", network, id, snapshot).Updates(map[string]any{"acknowledged_at": now, "acknowledged_by": actor})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrRevisionConflict
		}
		return tx.Create(&models.OperationAudit{Actor: actor, Action: "network.alert.acknowledge", Outcome: "success", Reason: "manual", Time: now, Details: fmt.Sprintf("network=%d alert=%d snapshot=%d", network, id, snapshot)}).Error
	})
}
