package fabric

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/komari-monitor/komari/database/models"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const SnapshotLimit = 30

var ErrSnapshotEvidence = errors.New("invalid or expired inspection reference")
var ErrSnapshotSize = errors.New("snapshot too large")

type FabricSnapshot struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	NetworkID uint      `gorm:"not null;index" json:"network_id"`
	Revision  int64     `json:"revision"`
	CreatedAt time.Time `json:"created_at"`
	Members   int       `json:"members"`
	Samples   int       `json:"samples"`
	Payload   []byte    `gorm:"not null" json:"-"`
}

type SnapshotObservation struct {
	v2.ManagedInspection
	PeerIssues map[string]int `json:"peer_issues"`
}

type SnapshotMember struct {
	allocationID uint                 // Transaction-local join key, never serialized.
	UUID         string               `json:"uuid"`
	Address      string               `json:"address"`
	Role         string               `json:"role"`
	ListenPort   int                  `json:"listen_port"`
	Fingerprint  string               `json:"fingerprint"`
	Sample       *SnapshotObservation `json:"sample,omitempty"`
}
type SnapshotRule struct {
	Source      string `json:"source"`
	Destination string `json:"destination"`
	Protocol    string `json:"protocol"`
	Ports       string `json:"ports"`
}
type SnapshotContents struct {
	Nodes []SnapshotMember `json:"nodes"`
	Rules []SnapshotRule   `json:"rules"`
}
type SnapshotDetail struct {
	FabricSnapshot
	SnapshotContents
}

// Snapshot only data from the current transaction and Hub-verified observations.
// There is no client-supplied configuration, import or restore operation.
func (s *Store) SaveSnapshot(ctx context.Context, network uint, revision int64, actor string, samples map[string]SnapshotObservation) (FabricSnapshot, error) {
	return s.saveSnapshot(ctx, network, revision, actor, samples, nil)
}

func (s *Store) saveSnapshot(ctx context.Context, network uint, revision int64, actor string, samples map[string]SnapshotObservation, finish func(*gorm.DB, FabricSnapshot) error) (FabricSnapshot, error) {
	var row FabricSnapshot
	if actor == "" || network == 0 || revision <= 0 {
		return row, ErrSnapshotEvidence
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	db := s.db.WithContext(ctx).Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)})
	err := db.Transaction(func(tx *gorm.DB) error {
		source := Store{db: tx}
		net, err := source.GetNetwork(network)
		if err != nil {
			return err
		}
		if net.Revision != revision {
			return ErrRevisionConflict
		}
		members, err := source.ListAllocations(network)
		if err != nil {
			return err
		}
		rules, err := source.ListACLRules(network)
		if err != nil {
			return err
		}
		body := SnapshotContents{Nodes: make([]SnapshotMember, 0, len(members)), Rules: make([]SnapshotRule, 0, len(rules))}
		now := time.Now().UTC()
		for _, m := range members {
			member := SnapshotMember{allocationID: m.ID, UUID: m.NodeUUID, Address: m.Address, Role: m.Role, ListenPort: m.ListenPort, Fingerprint: v2.WireGuardFingerprint(m.PublicKey)}
			if obs, ok := samples[m.NodeUUID]; ok {
				if obs.Interface != net.InterfaceName || now.Sub(obs.ObservedAt) > 5*time.Minute || obs.ObservedAt.Sub(now) > time.Minute {
					return ErrSnapshotEvidence
				}
				member.Sample = &obs
				row.Samples++
			}
			body.Nodes = append(body.Nodes, member)
		}
		if row.Samples != len(samples) {
			return ErrSnapshotEvidence
		}
		for _, rule := range rules {
			body.Rules = append(body.Rules, SnapshotRule{Source: rule.SrcNodeUUID, Destination: rule.DstNodeUUID, Protocol: rule.Protocol, Ports: rule.Ports})
		}
		payload, err := json.Marshal(body)
		if err != nil {
			return err
		}
		if len(payload) > 2<<20 {
			return ErrSnapshotSize
		}
		row.NetworkID, row.Revision, row.CreatedAt, row.Members, row.Payload = network, revision, now, len(members), payload
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		if err := recordAlerts(tx, row, body.Nodes); err != nil {
			return err
		}
		var obsolete []uint
		if err := tx.Model(&FabricSnapshot{}).Where("network_id = ?", network).Order("id DESC").Offset(SnapshotLimit).Pluck("id", &obsolete).Error; err != nil {
			return err
		}
		if len(obsolete) > 0 {
			if err := tx.Where("network_id = ? AND id IN ?", network, obsolete).Delete(&FabricSnapshot{}).Error; err != nil {
				return err
			}
		}
		reason := "manual"
		if finish != nil {
			if err := finish(tx, row); err != nil {
				return err
			}
			reason = "scheduled"
		}
		return tx.Create(&models.OperationAudit{Actor: actor, Action: "network.snapshot.create", Outcome: "success", Reason: reason, Time: now, Details: fmt.Sprintf("network=%d snapshot=%d revision=%d members=%d samples=%d", network, row.ID, revision, row.Members, row.Samples)}).Error
	})
	row.Payload = nil
	return row, err
}

func (s *Store) ListSnapshots(network uint) ([]FabricSnapshot, error) {
	rows := []FabricSnapshot{}
	err := s.db.Omit("Payload").Where("network_id = ?", network).Order("id DESC").Limit(SnapshotLimit).Find(&rows).Error
	return rows, err
}

func (s *Store) Snapshot(network, id uint) (SnapshotDetail, error) {
	var row FabricSnapshot
	if err := s.db.Where("network_id = ? AND id = ?", network, id).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return SnapshotDetail{}, ErrNotFound
		}
		return SnapshotDetail{}, err
	}
	var body SnapshotContents
	if err := json.Unmarshal(row.Payload, &body); err != nil {
		return SnapshotDetail{}, err
	}
	row.Payload = nil
	return SnapshotDetail{FabricSnapshot: row, SnapshotContents: body}, nil
}
