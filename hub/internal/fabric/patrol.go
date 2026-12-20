package fabric

import (
	"context"
	"fmt"
	"time"

	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/internal/access"
	"gorm.io/gorm"
)

type PatrolPlan struct {
	NetworkID uint   `gorm:"primaryKey;autoIncrement:false" json:"network_id"`
	Version   uint   `json:"version"`
	Revision  int64  `json:"revision"`
	Owner     string `json:"owner"`
	Minutes   int    `json:"minutes"`
	Remaining int    `json:"remaining"`
	Next      int64  `gorm:"column:next_unix" json:"next"`
	Running   uint   `json:"running"`
	Until     int64  `gorm:"column:lease_unix" json:"until"`
}

// PendingClosure describes what the scheduler would close at the supplied
// Hub time. Reading a restored database must not finalize or claim a run.
func (p PatrolPlan) PendingClosure(now time.Time) string {
	if p.Remaining <= 0 {
		return ""
	}
	if p.Running != 0 {
		if p.Until <= now.Unix() {
			return "interrupted"
		}
		return ""
	}
	if p.Next <= now.Unix()-3600 {
		return "expired"
	}
	return ""
}

type PatrolRun struct {
	ID        uint       `gorm:"primaryKey" json:"id"`
	NetworkID uint       `gorm:"index" json:"network_id"`
	Revision  int64      `json:"revision"`
	Started   time.Time  `json:"started"`
	Finished  *time.Time `json:"finished,omitempty"`
	Outcome   string     `json:"outcome"`
	Snapshot  uint       `json:"snapshot"`
	Members   int        `json:"members"`
	Samples   int        `json:"samples"`
}

func (s *Store) PatrolStatus(id uint) (PatrolPlan, []PatrolRun, error) {
	var p PatrolPlan
	runs := []PatrolRun{}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.db.Where("network_id = ?", id).Find(&p).Error; err != nil {
		return p, nil, err
	}
	p.NetworkID = id
	err := s.db.Where("network_id = ?", id).Order("id DESC").Limit(30).Find(&runs).Error
	return p, runs, err
}

func patrolOwner(tx *gorm.DB, owner string) bool {
	var n int64
	return owner != "" && tx.Model(&models.User{}).Where("uuid = ? AND access_role = ?", owner, access.Owner).Count(&n).Error == nil && n == 1
}

func (s *Store) ConfigurePatrol(ctx context.Context, id, version uint, revision int64, actor string, enable bool, minutes, rounds int) error {
	if enable && BackgroundPaused() {
		return ErrBackgroundPaused
	}
	if enable && ((minutes != 15 && minutes != 30 && minutes != 60) || rounds < 1 || rounds > 12) {
		return ErrRevisionConflict
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if !patrolOwner(tx, actor) {
			return access.ErrDenied
		}
		var p PatrolPlan
		if err := tx.Where("network_id = ?", id).Find(&p).Error; err != nil {
			return err
		}
		if p.Version != version || enable == (p.Remaining > 0) {
			return ErrRevisionConflict
		}
		now := time.Now().UTC()
		reason := "disabled"
		if enable {
			var count int64
			if err := tx.Model(&FabricAllocation{}).Where("network_id = ?", id).Count(&count).Error; err != nil {
				return err
			}
			if count > 256 {
				return ErrRevisionConflict
			}
			// Check the same star plan as InspectionTarget within the grant
			// transaction. Revocation must work even for a broken topology.
			source := Store{db: tx}
			plan, err := source.BuildStarPlan(id)
			if err != nil {
				return err
			}
			if plan.BaseRevision != revision {
				return ErrRevisionConflict
			}
			if !plan.Ready {
				return ErrInspectionUnavailable
			}
			reason = "enabled"
			p = PatrolPlan{NetworkID: id, Owner: actor, Revision: revision, Minutes: minutes, Remaining: rounds, Next: now.Unix(), Version: version}
		} else {
			if p.Running != 0 {
				if err := closeRun(tx, p, "cancelled", nil); err != nil {
					return err
				}
			}
			p.Remaining, p.Running, p.Next, p.Until = 0, 0, 0, 0
		}
		p.Version++
		if version == 0 {
			if err := tx.Create(&p).Error; err != nil {
				return err
			}
		} else {
			result := tx.Model(&PatrolPlan{}).Where("network_id = ? AND version = ?", id, version).Select("*").Updates(&p)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return ErrRevisionConflict
			}
		}
		return tx.Create(&models.OperationAudit{Actor: actor, Action: "network.patrol.configure", Outcome: "success", Reason: reason, Time: now, Details: fmt.Sprintf("network=%d revision=%d version=%d minutes=%d rounds=%d", id, p.Revision, p.Version, p.Minutes, p.Remaining)}).Error
	})
}

// Claim a single due network. Expired work is closed, never replayed.
func (s *Store) ClaimPatrol(ctx context.Context) (PatrolPlan, error) {
	if BackgroundPaused() {
		return PatrolPlan{}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var p PatrolPlan
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		err := tx.Where("remaining > 0 AND next_unix <= ? AND lease_unix <= ?", now.Unix(), now.Unix()).Order("next_unix, network_id").Limit(1).Find(&p).Error
		if err != nil || p.NetworkID == 0 {
			return err
		}
		if p.Running != 0 {
			err = finishPatrol(tx, p, "interrupted", nil)
			p = PatrolPlan{}
			return err
		}
		expired := p.PendingClosure(now) == "expired"
		r := PatrolRun{NetworkID: p.NetworkID, Revision: p.Revision, Started: now, Outcome: "running"}
		if err := tx.Create(&r).Error; err != nil {
			return err
		}
		p.Running = r.ID
		p.Until = now.Add(3 * time.Minute).Unix()
		result := tx.Model(&PatrolPlan{}).Where("network_id = ? AND version = ? AND running = 0", p.NetworkID, p.Version).Updates(map[string]any{"running": p.Running, "lease_unix": p.Until})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrRevisionConflict
		}
		// Close overdue waiting plans in the claim transaction. They must
		// never become dispatchable, even to a different worker.
		if expired {
			if err := finishPatrol(tx, p, "expired", nil); err != nil {
				return err
			}
			p.Running = 0
		}
		return trimPatrolRuns(tx, p.NetworkID)
	})
	if err != nil || p.Running == 0 {
		return PatrolPlan{}, err
	}
	return p, nil
}

func trimPatrolRuns(tx *gorm.DB, network uint) error {
	var old []uint
	if err := tx.Model(&PatrolRun{}).Where("network_id = ?", network).Order("id DESC").Offset(30).Pluck("id", &old).Error; err != nil {
		return err
	}
	if len(old) > 0 {
		return tx.Where("network_id = ? AND id IN ?", network, old).Delete(&PatrolRun{}).Error
	}
	return nil
}

func patrolValid(tx *gorm.DB, p PatrolPlan) bool {
	if BackgroundPaused() || p.Running == 0 || time.Now().Unix() >= p.Until || !patrolOwner(tx, p.Owner) {
		return false
	}
	var count int64
	return tx.Model(&PatrolPlan{}).Where("network_id = ? AND running = ? AND version = ? AND remaining > 0 AND owner = ? AND revision = ? AND lease_unix = ?", p.NetworkID, p.Running, p.Version, p.Owner, p.Revision, p.Until).Count(&count).Error == nil && count == 1
}

func (s *Store) PatrolAllowed(ctx context.Context, p PatrolPlan, node, iface string) bool {
	tx := s.db.WithContext(ctx)
	if ctx.Err() != nil || !patrolValid(tx, p) {
		return false
	}
	var count int64
	return tx.Model(&FabricAllocation{}).Where("node_uuid = ? AND network_id = ?", node, p.NetworkID).
		Where("network_id IN (?)", tx.Model(&FabricNetwork{}).Select("id").Where("id = ? AND revision = ? AND interface_name = ?", p.NetworkID, p.Revision, iface)).Count(&count).Error == nil && count == 1
}

func closeRun(tx *gorm.DB, p PatrolPlan, outcome string, row *FabricSnapshot) error {
	changes := map[string]any{"finished": time.Now().UTC(), "outcome": outcome}
	if row != nil {
		changes["snapshot"], changes["members"], changes["samples"] = row.ID, row.Members, row.Samples
	}
	result := tx.Model(&PatrolRun{}).Where("network_id = ? AND id = ? AND outcome = ?", p.NetworkID, p.Running, "running").Updates(changes)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrRevisionConflict
	}
	return nil
}

func finishPatrol(tx *gorm.DB, p PatrolPlan, outcome string, row *FabricSnapshot) error {
	if err := closeRun(tx, p, outcome, row); err != nil {
		return err
	}
	left, next := 0, int64(0)
	if row != nil && p.Remaining > 1 {
		left = p.Remaining - 1
		next = time.Now().Add(time.Duration(p.Minutes) * time.Minute).Unix()
	}
	result := tx.Model(&PatrolPlan{}).Where("network_id = ? AND running = ? AND version = ?", p.NetworkID, p.Running, p.Version).Updates(map[string]any{"running": 0, "lease_unix": 0, "remaining": left, "next_unix": next, "version": p.Version + 1})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrRevisionConflict
	}
	return nil
}

func (s *Store) StopFailedPatrol(p PatrolPlan, outcome string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Transaction(func(tx *gorm.DB) error { return finishPatrol(tx, p, outcome, nil) })
}

func (s *Store) SavePatrol(ctx context.Context, p PatrolPlan, samples map[string]SnapshotObservation) error {
	if len(samples) == 0 {
		return ErrSnapshotEvidence
	}
	_, err := s.saveSnapshot(ctx, p.NetworkID, p.Revision, p.Actor(), samples, func(tx *gorm.DB, row FabricSnapshot) error {
		if !patrolValid(tx, p) {
			return access.ErrDenied
		}
		outcome := "completed"
		if row.Samples < row.Members {
			outcome = "partial"
		}
		return finishPatrol(tx, p, outcome, &row)
	})
	return err
}

func (p PatrolPlan) Actor() string { return fmt.Sprintf("patrol:%d:%d", p.NetworkID, p.Running) }
