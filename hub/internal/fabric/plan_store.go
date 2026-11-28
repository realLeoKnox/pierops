package fabric

import (
	"errors"
	"time"

	"gorm.io/gorm"
)

const (
	PlanStatusStaging          = "staging"
	PlanStatusApplying         = "applying"
	PlanStatusCommitted        = "committed"
	PlanStatusPartialCommitted = "partial_committed"
	PlanStatusRolledBack       = "rolled_back"
	PlanStatusFailed           = "failed"
	PlanStatusUnknown          = "unknown"

	NodeRunPending        = "pending"
	NodeRunStaged         = "staged"
	NodeRunAppliedPending = "applied_pending"
	NodeRunCommitted      = "committed"
	NodeRunRolledBack     = "rolled_back"
	NodeRunFailed         = "failed"
	NodeRunUnknown        = "unknown"
)

// FabricPlanRun persists one orchestrated execution of a CanonicalPlan so
// partial commits, rollbacks, and disconnects remain auditable and recoverable.
type FabricPlanRun struct {
	ID             uint      `gorm:"primaryKey" json:"id"`
	PlanID         string    `gorm:"type:varchar(64);uniqueIndex;not null" json:"plan_id"`
	PlanDigest     string    `gorm:"type:varchar(64);not null" json:"plan_digest"`
	NetworkID      uint      `gorm:"index;not null" json:"network_id"`
	BaseRevision   int64     `gorm:"not null" json:"base_revision"`
	TargetRevision int64     `gorm:"not null" json:"target_revision"`
	Actor          string    `gorm:"type:varchar(64);not null" json:"actor"`
	Status         string    `gorm:"type:varchar(32);not null" json:"status"`
	Summary        string    `gorm:"type:text" json:"summary,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// FabricPlanNodeRun tracks the per-node phase and error for one FabricPlanRun.
type FabricPlanNodeRun struct {
	ID          uint      `gorm:"primaryKey" json:"id"`
	PlanID      string    `gorm:"type:varchar(64);index;not null" json:"plan_id"`
	NodeUUID    string    `gorm:"type:varchar(64);index;not null" json:"node_uuid"`
	Role        string    `gorm:"type:varchar(16);not null" json:"role"`
	OperationID string    `gorm:"type:varchar(64);not null" json:"operation_id"`
	Status      string    `gorm:"type:varchar(32);not null" json:"status"`
	Error       string    `gorm:"type:text" json:"error,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type PlanRunDetail struct {
	Run   FabricPlanRun       `json:"run"`
	Nodes []FabricPlanNodeRun `json:"nodes"`
}

func (s *Store) CreatePlanRun(plan *CanonicalPlan, actor string) (*PlanRunDetail, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	run := FabricPlanRun{
		PlanID:         plan.PlanID,
		PlanDigest:     plan.PlanDigest,
		NetworkID:      plan.NetworkID,
		BaseRevision:   plan.BaseRevision,
		TargetRevision: plan.TargetRevision,
		Actor:          actor,
		Status:         PlanStatusStaging,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	nodeRuns := make([]FabricPlanNodeRun, 0, len(plan.Nodes))
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&run).Error; err != nil {
			return err
		}
		for _, n := range plan.Nodes {
			nr := FabricPlanNodeRun{
				PlanID:      plan.PlanID,
				NodeUUID:    n.NodeUUID,
				Role:        n.Role,
				OperationID: n.Spec.OperationID,
				Status:      NodeRunPending,
				UpdatedAt:   now,
			}
			if err := tx.Create(&nr).Error; err != nil {
				return err
			}
			nodeRuns = append(nodeRuns, nr)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &PlanRunDetail{Run: run, Nodes: nodeRuns}, nil
}

func (s *Store) UpdatePlanRunStatus(planID, status, summary string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Model(&FabricPlanRun{}).
		Where("plan_id = ?", planID).
		Updates(map[string]any{"status": status, "summary": summary, "updated_at": time.Now().UTC()}).Error
}

func (s *Store) UpdatePlanNodeStatus(planID, nodeUUID, status, errMsg string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Model(&FabricPlanNodeRun{}).
		Where("plan_id = ? AND node_uuid = ?", planID, nodeUUID).
		Updates(map[string]any{"status": status, "error": errMsg, "updated_at": time.Now().UTC()}).Error
}

func (s *Store) GetPlanRun(planID string) (*PlanRunDetail, error) {
	var run FabricPlanRun
	if err := s.db.Where("plan_id = ?", planID).First(&run).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	var nodes []FabricPlanNodeRun
	if err := s.db.Where("plan_id = ?", planID).Order("id asc").Find(&nodes).Error; err != nil {
		return nil, err
	}
	return &PlanRunDetail{Run: run, Nodes: nodes}, nil
}

func (s *Store) ListPlanRuns(networkID uint, limit int) ([]FabricPlanRun, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	var runs []FabricPlanRun
	if err := s.db.Where("network_id = ?", networkID).Order("id desc").Limit(limit).Find(&runs).Error; err != nil {
		return nil, err
	}
	return runs, nil
}
