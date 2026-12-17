package fabric

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/komari-monitor/komari/database/models"
	fabricstore "github.com/komari-monitor/komari/internal/fabric"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func testOrchestratorStore(t *testing.T) (*fabricstore.Store, uint) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "orch.db")), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	conn, _ := db.DB()
	t.Cleanup(func() { _ = conn.Close() })
	if err := db.AutoMigrate(&models.OperationAudit{}); err != nil {
		t.Fatal(err)
	}
	s, err := fabricstore.NewStore(db)
	if err != nil {
		t.Fatal(err)
	}
	netItem, err := s.CreateNetwork("star-test", "10.66.0.0/24", "pf0", 51820)
	if err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"hub-1", "spoke-1", "spoke-2"} {
		if _, err := s.AllocateNodeIP(netItem.ID, id, ""); err != nil {
			t.Fatal(err)
		}
		raw := make([]byte, 32)
		raw[0] = byte(i + 1)
		if err := s.RecordNodePublicKey(netItem.ID, id, base64.StdEncoding.EncodeToString(raw)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.ConfigureMember(netItem.ID, "hub-1", fabricstore.RoleHub, "203.0.113.10:51820", 51820); err != nil {
		t.Fatal(err)
	}
	return s, netItem.ID
}

func TestExecuteStarPlanSuccessAndStaleCAS(t *testing.T) {
	s, netID := testOrchestratorStore(t)
	plan, err := s.BuildStarPlan(netID)
	if err != nil || !plan.Ready {
		t.Fatalf("expected ready plan: %v %+v", err, plan)
	}

	var calls []string
	dispatch := func(_ context.Context, uuid, op string, _ map[string]any) (json.RawMessage, error) {
		calls = append(calls, op+":"+uuid)
		return json.RawMessage(`{"ok":true}`), nil
	}

	// Stale revision must be rejected before touching any node.
	if _, err := ExecuteStarPlan(context.Background(), s, netID, plan.BaseRevision-1, plan.PlanDigest, "owner", dispatch); !errors.Is(err, fabricstore.ErrRevisionConflict) {
		t.Fatalf("expected ErrRevisionConflict, got %v", err)
	}
	if len(calls) != 0 {
		t.Fatalf("stale plan should not dispatch any calls, got %v", calls)
	}

	// Valid staged execution commits all 3 nodes and bumps revision.
	detail, err := ExecuteStarPlan(context.Background(), s, netID, plan.BaseRevision, plan.PlanDigest, "owner", dispatch)
	if err != nil || detail.Run.Status != fabricstore.PlanStatusCommitted {
		t.Fatalf("expected committed run, got detail=%+v err=%v", detail, err)
	}
	// Expected sequence: 3 stages, 3 applies (hub first), 3 commits.
	if len(calls) != 9 || calls[3] != "apply:hub-1" {
		t.Fatalf("unexpected staged call order: %v", calls)
	}
	after, _ := s.GetNetwork(netID)
	if after.Revision != plan.TargetRevision {
		t.Fatalf("expected revision bumped to %d, got %d", plan.TargetRevision, after.Revision)
	}
}

func TestExecuteStarPlanCompensatesOnSingleNodeFailure(t *testing.T) {
	s, netID := testOrchestratorStore(t)
	plan, _ := s.BuildStarPlan(netID)

	var rollbacks []string
	dispatch := func(_ context.Context, uuid, op string, _ map[string]any) (json.RawMessage, error) {
		if op == "apply" && uuid == "spoke-2" {
			return nil, errors.New("simulated spoke-2 apply error")
		}
		if op == "rollback" {
			rollbacks = append(rollbacks, uuid)
		}
		return json.RawMessage(`{"ok":true}`), nil
	}

	detail, err := ExecuteStarPlan(context.Background(), s, netID, plan.BaseRevision, plan.PlanDigest, "owner", dispatch)
	if err == nil || detail.Run.Status != fabricstore.PlanStatusRolledBack {
		t.Fatalf("expected rolled_back run, got detail=%+v err=%v", detail, err)
	}
	// Both hub-1 and spoke-1 must have received compensating rollbacks in reverse order.
	if len(rollbacks) != 2 || rollbacks[0] != "spoke-1" || rollbacks[1] != "hub-1" {
		t.Fatalf("expected reverse rollback [spoke-1 hub-1], got %v", rollbacks)
	}
}

func TestExecuteStarPlanTracksPartialCommitOnTimeout(t *testing.T) {
	s, netID := testOrchestratorStore(t)
	plan, _ := s.BuildStarPlan(netID)

	dispatch := func(_ context.Context, uuid, op string, _ map[string]any) (json.RawMessage, error) {
		if op == "commit" && uuid == "spoke-2" {
			return nil, ErrTimeout
		}
		return json.RawMessage(`{"ok":true}`), nil
	}

	detail, err := ExecuteStarPlan(context.Background(), s, netID, plan.BaseRevision, plan.PlanDigest, "owner", dispatch)
	if err == nil || detail.Run.Status != fabricstore.PlanStatusPartialCommitted {
		t.Fatalf("expected partial_committed run, got detail=%+v err=%v", detail, err)
	}
	var unknownFound bool
	for _, n := range detail.Nodes {
		if n.NodeUUID == "spoke-2" && n.Status == fabricstore.NodeRunUnknown {
			unknownFound = true
		}
	}
	if !unknownFound {
		t.Fatalf("expected spoke-2 marked unknown on commit timeout, got %+v", detail.Nodes)
	}
}
