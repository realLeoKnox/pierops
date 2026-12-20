package fabric

import (
	"context"
	"time"

	"gorm.io/gorm"
)

// Overview is intentionally narrower than the per-network diagnostic APIs.
type Overview struct {
	PendingClosure string          `json:"pending_closure,omitempty"`
	NetworkID      uint            `json:"network_id"`
	Name           string          `json:"name"`
	Revision       int64           `json:"revision"`
	Members        int             `json:"members"`
	Active         int             `json:"active"`
	Unread         int             `json:"unread"`
	Evidence       *FabricSnapshot `gorm:"-" json:"evidence,omitempty"`
	Remaining      int             `json:"remaining"`
	PlanRevision   int64           `json:"plan_revision"`
	LastRun        *PatrolRun      `gorm:"-" json:"last_run,omitempty"`
	Notices        bool            `json:"notices"`
	Queued         int             `json:"queued"`
	DeliveryIssues int             `json:"delivery_issues"`
}

func (s *Store) Overview(ctx context.Context, now time.Time) ([]Overview, error) {
	result := []Overview{}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&FabricNetwork{}).Select("id AS network_id, name, revision").Order("id").Scan(&result).Error; err != nil {
			return err
		}
		if len(result) == 0 {
			return nil
		}
		byID := make(map[uint]*Overview, len(result))
		for i := range result {
			byID[result[i].NetworkID] = &result[i]
		}
		var members []struct {
			NetworkID uint
			Total     int
		}
		if err := tx.Model(&FabricAllocation{}).Select("network_id, count(*) AS total").Group("network_id").Scan(&members).Error; err != nil {
			return err
		}
		for _, m := range members {
			if o := byID[m.NetworkID]; o != nil {
				o.Members = m.Total
			}
		}
		var alerts []struct {
			NetworkID     uint
			Total, Unread int
		}
		if err := tx.Model(&FabricAlert{}).Select("network_id, count(*) AS total, count(*) - count(acknowledged_at) AS unread").Where("closed_at IS NULL").Group("network_id").Scan(&alerts).Error; err != nil {
			return err
		}
		for _, a := range alerts {
			if o := byID[a.NetworkID]; o != nil {
				o.Active, o.Unread = a.Total, a.Unread
			}
		}
		var evidence []FabricSnapshot
		latest := tx.Model(&FabricSnapshot{}).Select("max(id)").Where("samples > 0").Group("network_id")
		if err := tx.Omit("Payload").Where("id IN (?)", latest).Find(&evidence).Error; err != nil {
			return err
		}
		for i := range evidence {
			if o := byID[evidence[i].NetworkID]; o != nil {
				o.Evidence = &evidence[i]
			}
		}
		var plans []PatrolPlan
		if err := tx.Select("network_id", "remaining", "revision", "running", "next_unix", "lease_unix").Where("remaining > 0").Find(&plans).Error; err != nil {
			return err
		}
		for _, p := range plans {
			if o := byID[p.NetworkID]; o != nil {
				o.Remaining, o.PlanRevision = p.Remaining, p.Revision
				o.PendingClosure = p.PendingClosure(now)
			}
		}
		var runs []PatrolRun
		if err := tx.Where("id IN (?)", tx.Model(&PatrolRun{}).Select("max(id)").Group("network_id")).Find(&runs).Error; err != nil {
			return err
		}
		for i := range runs {
			if o := byID[runs[i].NetworkID]; o != nil {
				o.LastRun = &runs[i]
			}
		}
		var policies []NoticePolicy
		if err := tx.Select("network_id").Where("enabled = ?", true).Find(&policies).Error; err != nil {
			return err
		}
		for _, p := range policies {
			if o := byID[p.NetworkID]; o != nil {
				o.Notices = true
			}
		}
		var counts []struct {
			NetworkID uint
			State     string
			Total     int
		}
		if err := tx.Model(&AlertNotice{}).Select("network_id, state, count(*) AS total").Where("created_at >= ? OR state IN ?", now.Add(-24*time.Hour), []string{"pending", "sending"}).Group("network_id, state").Scan(&counts).Error; err != nil {
			return err
		}
		for _, c := range counts {
			o := byID[c.NetworkID]
			if o == nil {
				continue
			}
			switch c.State {
			case "pending", "sending":
				o.Queued += c.Total
			case "failed", "unknown", "expired", "overflow", "unavailable":
				o.DeliveryIssues += c.Total
			}
		}
		return nil
	})
	return result, err
}
