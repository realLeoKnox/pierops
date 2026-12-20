package fabric

import (
	"context"
	"fmt"
	"time"

	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/internal/access"
	"gorm.io/gorm"
)

type NoticePolicy struct {
	NetworkID uint   `gorm:"primaryKey;autoIncrement:false" json:"network_id"`
	Version   uint   `json:"version"`
	Enabled   bool   `json:"enabled"`
	Owner     string `json:"-"`
	Channel   string `json:"-"`
}

// A snapshot generates at most one digest. Never copy member or channel details.
type AlertNotice struct {
	PendingClosure string    `gorm:"-" json:"pending_closure,omitempty"`
	ID             uint      `gorm:"primaryKey" json:"id"`
	NetworkID      uint      `gorm:"index" json:"network_id"`
	Snapshot       uint      `gorm:"uniqueIndex" json:"snapshot"`
	Version        uint      `json:"-"`
	Opened         int       `json:"opened"`
	Cleared        int       `json:"cleared"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
	State          string    `gorm:"index" json:"state"`
}

func queueNotice(tx *gorm.DB, snap FabricSnapshot, opened, cleared int) error {
	if BackgroundPaused() || opened+cleared == 0 {
		return nil
	}
	var policy NoticePolicy
	if err := tx.Where("network_id = ?", snap.NetworkID).Find(&policy).Error; err != nil {
		return err
	}
	if !policy.Enabled {
		return nil
	}
	item := AlertNotice{NetworkID: snap.NetworkID, Snapshot: snap.ID, Version: policy.Version, Opened: opened, Cleared: cleared, CreatedAt: snap.CreatedAt, State: "pending"}
	if err := tx.Create(&item).Error; err != nil {
		return err
	}
	// Bound the queue separately from retained delivery records.
	var pending []uint
	if err := tx.Model(&AlertNotice{}).Where("network_id = ? AND state = ?", snap.NetworkID, "pending").Order("id DESC").Offset(50).Pluck("id", &pending).Error; err != nil {
		return err
	}
	if len(pending) > 0 {
		if err := tx.Model(&AlertNotice{}).Where("network_id = ? AND id IN ? AND state = ?", snap.NetworkID, pending, "pending").Update("state", "overflow").Error; err != nil {
			return err
		}
	}
	var old []uint
	if err := tx.Model(&AlertNotice{}).Where("network_id = ? AND state NOT IN ?", snap.NetworkID, []string{"pending", "sending"}).Order("id DESC").Offset(99).Pluck("id", &old).Error; err != nil {
		return err
	}
	if len(old) > 0 {
		return tx.Where("network_id = ? AND id IN ?", snap.NetworkID, old).Delete(&AlertNotice{}).Error
	}
	return nil
}

const (
	noticeSendingTimeout = 2 * time.Minute
	noticeQueueTimeout   = 15 * time.Minute
)

func (n AlertNotice) pendingClosure(now time.Time) string {
	switch {
	case n.State == "sending" && n.UpdatedAt.Before(now.Add(-noticeSendingTimeout)):
		return "unknown"
	case n.State == "pending" && n.CreatedAt.Before(now.Add(-noticeQueueTimeout)):
		return "expired"
	}
	return ""
}

func (s *Store) Notices(network uint) (NoticePolicy, []AlertNotice, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := NoticePolicy{NetworkID: network}
	rows := []AlertNotice{}
	if err := s.db.Where("network_id = ?", network).Find(&p).Error; err != nil {
		return p, nil, err
	}
	err := s.db.Where("network_id = ?", network).Order("id DESC").Limit(100).Find(&rows).Error
	now := time.Now().UTC()
	for i := range rows {
		rows[i].PendingClosure = rows[i].pendingClosure(now)
	}
	return p, rows, err
}

func (s *Store) ConfigureNotices(ctx context.Context, network, version uint, actor, channel string, enabled bool) error {
	if enabled && BackgroundPaused() {
		return ErrBackgroundPaused
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if !patrolOwner(tx, actor) {
			return access.ErrDenied
		}
		var net FabricNetwork
		if err := tx.First(&net, network).Error; err != nil {
			return err
		}
		var p NoticePolicy
		if err := tx.Where("network_id = ?", network).Find(&p).Error; err != nil {
			return err
		}
		if p.Version != version || enabled == p.Enabled || enabled && channel == "" {
			return ErrRevisionConflict
		}
		reason := "enabled"
		if !enabled {
			channel = ""
			reason = "disabled"
			if err := tx.Model(&AlertNotice{}).Where("network_id = ? AND state = ?", network, "pending").Update("state", "cancelled").Error; err != nil {
				return err
			}
		}
		p = NoticePolicy{NetworkID: network, Version: version + 1, Enabled: enabled, Owner: actor, Channel: channel}
		if version == 0 {
			if err := tx.Create(&p).Error; err != nil {
				return err
			}
		} else {
			res := tx.Model(&NoticePolicy{}).Where("network_id = ? AND version = ?", network, version).Select("*").Updates(&p)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return ErrRevisionConflict
			}
		}
		return tx.Create(&models.OperationAudit{Actor: actor, Action: "network.notice.configure", Outcome: "success", Reason: reason, Time: time.Now().UTC(), Details: fmt.Sprintf("network=%d version=%d", network, p.Version)}).Error
	})
}

// Do not replay uncertain deliveries. A timeout or crash can occur after acceptance.
func (s *Store) ClaimNotice(ctx context.Context, channel string) (AlertNotice, error) {
	if BackgroundPaused() {
		return AlertNotice{}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var item AlertNotice
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		if err := tx.Model(&AlertNotice{}).Where("state = ? AND updated_at < ?", "sending", now.Add(-noticeSendingTimeout)).Update("state", "unknown").Error; err != nil {
			return err
		}
		if err := tx.Model(&AlertNotice{}).Where("state = ? AND created_at < ?", "pending", now.Add(-noticeQueueTimeout)).Update("state", "expired").Error; err != nil {
			return err
		}
		if err := tx.Where("state = ?", "pending").Order("id").Limit(1).Find(&item).Error; err != nil || item.ID == 0 {
			return err
		}
		var p NoticePolicy
		if err := tx.Where("network_id = ?", item.NetworkID).Find(&p).Error; err != nil {
			return err
		}
		switch {
		case !p.Enabled || item.Version != p.Version || !patrolOwner(tx, p.Owner):
			item.State = "cancelled"
		case channel == "" || channel != p.Channel:
			item.State = "unavailable"
		default:
			item.State = "sending"
		}
		result := tx.Model(&AlertNotice{}).Where("id = ? AND state = ?", item.ID, "pending").Update("state", item.State)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrRevisionConflict
		}
		return nil
	})
	return item, err
}

func (s *Store) FinishNotice(id uint, state string) error {
	switch state {
	case "accepted", "failed", "unknown", "unavailable":
	default:
		return ErrRevisionConflict
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res := s.db.Model(&AlertNotice{}).Where("id = ? AND state = ?", id, "sending").Update("state", state)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return ErrRevisionConflict
	}
	return nil
}
