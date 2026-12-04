package fabric

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/internal/access"
	fabricstore "github.com/komari-monitor/komari/internal/fabric"
	"github.com/komari-monitor/komari/pkg/rpc"
	"github.com/komari-monitor/komari/web/api"
)

type dispatchFunc func(ctx context.Context, uuid, op string, args map[string]any) (json.RawMessage, error)

// networkApplyMu serializes orchestrated applies per Hub process so two
// concurrent operators cannot interleave apply waves on the same network.
var networkApplyMu sync.Mutex

// ExecuteStarPlan runs the staged P9 orchestration state machine:
//  1. Re-compute canonical plan & enforce revision + digest CAS.
//  2. Stage (preflight) every target node; abort before any apply if any fails.
//  3. Apply hub first, then spokes; on any apply error, compensate all already
//     applied nodes with explicit signed rollback.
//  4. Commit all nodes and bump network revision via CAS; distinguish committed,
//     partial_committed, rolled_back, failed, and unknown accurately.
func ExecuteStarPlan(
	ctx context.Context,
	store *fabricstore.Store,
	networkID uint,
	expectedBaseRev int64,
	expectedDigest string,
	actor string,
	dispatch dispatchFunc,
) (*fabricstore.PlanRunDetail, error) {
	networkApplyMu.Lock()
	defer networkApplyMu.Unlock()

	plan, err := store.BuildStarPlan(networkID)
	if err != nil {
		return nil, err
	}
	if !plan.Ready {
		return nil, errors.New("plan is not ready: " + strings.Join(plan.Errors, "; "))
	}
	if expectedBaseRev != plan.BaseRevision {
		return nil, fmt.Errorf("%w: expected base_revision=%d, current=%d", fabricstore.ErrRevisionConflict, expectedBaseRev, plan.BaseRevision)
	}
	if strings.TrimSpace(expectedDigest) != plan.PlanDigest {
		return nil, fmt.Errorf("%w: plan digest mismatch (state changed since preview)", fabricstore.ErrRevisionConflict)
	}

	if _, err := store.CreatePlanRun(plan, actor); err != nil {
		return nil, err
	}

	// Phase 1: Stage (validate) every target node before modifying any kernel state.
	for _, n := range plan.Nodes {
		args, convErr := specToMap(n.Spec)
		if convErr != nil {
			_ = store.UpdatePlanNodeStatus(plan.PlanID, n.NodeUUID, fabricstore.NodeRunFailed, convErr.Error())
			_ = store.UpdatePlanRunStatus(plan.PlanID, fabricstore.PlanStatusFailed, "stage serialization failed on "+n.NodeUUID)
			d, _ := store.GetPlanRun(plan.PlanID)
			return d, convErr
		}
		if _, err := dispatch(ctx, n.NodeUUID, "stage", args); err != nil {
			_ = store.UpdatePlanNodeStatus(plan.PlanID, n.NodeUUID, fabricstore.NodeRunFailed, err.Error())
			_ = store.UpdatePlanRunStatus(plan.PlanID, fabricstore.PlanStatusFailed, "stage failed on "+n.NodeUUID+": "+err.Error())
			d, _ := store.GetPlanRun(plan.PlanID)
			return d, fmt.Errorf("stage failed on %s: %w", n.NodeUUID, err)
		}
		_ = store.UpdatePlanNodeStatus(plan.PlanID, n.NodeUUID, fabricstore.NodeRunStaged, "")
	}

	// Phase 2: Apply hub first, then spokes. Track applied nodes for rollback compensation.
	_ = store.UpdatePlanRunStatus(plan.PlanID, fabricstore.PlanStatusApplying, "applying staged plan")
	applied := make([]fabricstore.NodePlan, 0, len(plan.Nodes))
	for _, n := range plan.Nodes {
		args, _ := specToMap(n.Spec)
		if _, err := dispatch(ctx, n.NodeUUID, "apply", args); err != nil {
			nodeState := fabricstore.NodeRunFailed
			if errors.Is(err, ErrTimeout) {
				nodeState = fabricstore.NodeRunUnknown
			}
			_ = store.UpdatePlanNodeStatus(plan.PlanID, n.NodeUUID, nodeState, err.Error())
			// Compensate every already-applied node in reverse order.
			rollbackOK := true
			for i := len(applied) - 1; i >= 0; i-- {
				prev := applied[i]
				_, rbErr := dispatch(ctx, prev.NodeUUID, "rollback", map[string]any{
					"interface": prev.Spec.Interface,
					"reason":    "peer_apply_failed:" + n.NodeUUID,
				})
				if rbErr != nil {
					rollbackOK = false
					_ = store.UpdatePlanNodeStatus(plan.PlanID, prev.NodeUUID, fabricstore.NodeRunUnknown, "rollback failed: "+rbErr.Error())
				} else {
					_ = store.UpdatePlanNodeStatus(plan.PlanID, prev.NodeUUID, fabricstore.NodeRunRolledBack, "compensated after "+n.NodeUUID+" failure")
				}
			}
			finalStatus := fabricstore.PlanStatusRolledBack
			if !rollbackOK {
				finalStatus = fabricstore.PlanStatusFailed
			}
			_ = store.UpdatePlanRunStatus(plan.PlanID, finalStatus, "apply failed on "+n.NodeUUID+": "+err.Error())
			d, _ := store.GetPlanRun(plan.PlanID)
			return d, fmt.Errorf("apply failed on %s (compensated): %w", n.NodeUUID, err)
		}
		_ = store.UpdatePlanNodeStatus(plan.PlanID, n.NodeUUID, fabricstore.NodeRunAppliedPending, "")
		applied = append(applied, n)
	}

	// Phase 3: Commit every applied node. Never claim timeout means unexecuted.
	committedCount := 0
	var commitErrs []string
	for _, n := range applied {
		_, err := dispatch(ctx, n.NodeUUID, "commit", map[string]any{
			"interface":    n.Spec.Interface,
			"operation_id": n.Spec.OperationID,
		})
		if err != nil {
			st := fabricstore.NodeRunFailed
			if errors.Is(err, ErrTimeout) {
				st = fabricstore.NodeRunUnknown
			}
			_ = store.UpdatePlanNodeStatus(plan.PlanID, n.NodeUUID, st, err.Error())
			commitErrs = append(commitErrs, n.NodeUUID+": "+err.Error())
			continue
		}
		_ = store.UpdatePlanNodeStatus(plan.PlanID, n.NodeUUID, fabricstore.NodeRunCommitted, "")
		committedCount++
	}

	if committedCount == len(applied) {
		if _, casErr := store.BumpRevision(networkID, expectedBaseRev); casErr != nil {
			_ = store.UpdatePlanRunStatus(plan.PlanID, fabricstore.PlanStatusCommitted, "nodes committed, revision CAS warning: "+casErr.Error())
		} else {
			_ = store.UpdatePlanRunStatus(plan.PlanID, fabricstore.PlanStatusCommitted, fmt.Sprintf("all %d nodes committed (revision %d)", committedCount, plan.TargetRevision))
		}
		d, _ := store.GetPlanRun(plan.PlanID)
		return d, nil
	}

	finalStatus := fabricstore.PlanStatusFailed
	if committedCount > 0 {
		finalStatus = fabricstore.PlanStatusPartialCommitted
	}
	summary := fmt.Sprintf("committed %d/%d nodes; errors: %s", committedCount, len(applied), strings.Join(commitErrs, "; "))
	_ = store.UpdatePlanRunStatus(plan.PlanID, finalStatus, summary)
	d, _ := store.GetPlanRun(plan.PlanID)
	return d, errors.New(summary)
}

func specToMap(spec fabricstore.NodePlanSpec) (map[string]any, error) {
	raw, err := json.Marshal(spec)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func HandleConfigureMember(c *gin.Context) {
	networkApplyMu.Lock()
	defer networkApplyMu.Unlock()
	netID, err := strconv.ParseUint(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || netID == 0 {
		api.RespondError(c, http.StatusBadRequest, "invalid network id")
		return
	}
	uuid := strings.TrimSpace(c.Param("uuid"))
	if uuid == "" {
		api.RespondError(c, http.StatusBadRequest, "node uuid is required")
		return
	}
	var req struct {
		Role       string `json:"role"`
		Endpoint   string `json:"endpoint"`
		ListenPort int    `json:"listen_port"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		api.RespondError(c, http.StatusBadRequest, "invalid member config payload")
		return
	}
	store, err := fabricstore.Default()
	if err != nil {
		api.RespondError(c, http.StatusInternalServerError, "fabric store unavailable")
		return
	}
	updated, err := store.ConfigureMember(uint(netID), uuid, req.Role, req.Endpoint, req.ListenPort)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, fabricstore.ErrNotFound) {
			status = http.StatusNotFound
		}
		api.RespondError(c, status, err.Error())
		return
	}
	api.RespondSuccess(c, updated)
}

func HandlePreviewPlan(c *gin.Context) {
	netID, err := strconv.ParseUint(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || netID == 0 {
		api.RespondError(c, http.StatusBadRequest, "invalid network id")
		return
	}
	store, err := fabricstore.Default()
	if err != nil {
		api.RespondError(c, http.StatusInternalServerError, "fabric store unavailable")
		return
	}
	plan, err := store.BuildStarPlan(uint(netID))
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, fabricstore.ErrNotFound) {
			status = http.StatusNotFound
		}
		api.RespondError(c, status, err.Error())
		return
	}
	api.RespondSuccess(c, plan)
}

func HandleApplyPlan(c *gin.Context) {
	netID, err := strconv.ParseUint(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || netID == 0 {
		api.RespondError(c, http.StatusBadRequest, "invalid network id")
		return
	}
	var req struct {
		BaseRevision  int64  `json:"base_revision"`
		ConfirmDigest string `json:"confirm_digest"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.BaseRevision <= 0 || strings.TrimSpace(req.ConfirmDigest) == "" {
		api.RespondError(c, http.StatusBadRequest, "base_revision and confirm_digest matching preview plan_digest are required")
		return
	}

	store, err := fabricstore.Default()
	if err != nil {
		api.RespondError(c, http.StatusInternalServerError, "fabric store unavailable")
		return
	}

	// Preflight RBAC check across ALL affected nodes before dispatching anything.
	plan, err := store.BuildStarPlan(uint(netID))
	if err != nil {
		api.RespondError(c, http.StatusNotFound, err.Error())
		return
	}
	meta := api.OperationMeta(c)
	for _, n := range plan.Nodes {
		if access.Default().Check(meta, access.NetworkInterfaceWrite, n.NodeUUID) != nil ||
			access.Default().Check(meta, access.NetworkPeerWrite, n.NodeUUID) != nil ||
			(len(n.Spec.ACLRules) > 0 && access.Default().Check(meta, access.NetworkACLWrite, n.NodeUUID) != nil) {
			_ = access.Default().Audit(meta, access.NetworkInterfaceWrite, n.NodeUUID, "denied", "orchestrate_preflight_denied")
			api.RespondError(c, http.StatusForbidden, "missing required network write/peer/acl permission on target node "+n.NodeUUID)
			return
		}
	}
	ctx := rpc.NewContextWithMeta(c.Request.Context(), meta)
	detail, execErr := ExecuteStarPlan(ctx, store, uint(netID), req.BaseRevision, req.ConfirmDigest, access.Actor(meta), Call)
	if execErr != nil {
		status := http.StatusBadGateway
		if errors.Is(execErr, fabricstore.ErrRevisionConflict) {
			status = http.StatusConflict
		}
		if detail != nil {
			c.JSON(status, gin.H{"status": "error", "message": execErr.Error(), "data": detail})
			return
		}
		api.RespondError(c, status, execErr.Error())
		return
	}
	api.RespondSuccess(c, detail)
}

func HandleListPlanRuns(c *gin.Context) {
	netID, err := strconv.ParseUint(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || netID == 0 {
		api.RespondError(c, http.StatusBadRequest, "invalid network id")
		return
	}
	store, err := fabricstore.Default()
	if err != nil {
		api.RespondError(c, http.StatusInternalServerError, "fabric store unavailable")
		return
	}
	runs, err := store.ListPlanRuns(uint(netID), 20)
	if err != nil {
		api.RespondError(c, http.StatusInternalServerError, "failed to list plan runs")
		return
	}
	api.RespondSuccess(c, runs)
}

func HandleGetPlanRun(c *gin.Context) {
	planID := strings.TrimSpace(c.Param("plan_id"))
	if planID == "" {
		api.RespondError(c, http.StatusBadRequest, "plan_id is required")
		return
	}
	store, err := fabricstore.Default()
	if err != nil {
		api.RespondError(c, http.StatusInternalServerError, "fabric store unavailable")
		return
	}
	detail, err := store.GetPlanRun(planID)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, fabricstore.ErrNotFound) {
			status = http.StatusNotFound
		}
		api.RespondError(c, status, err.Error())
		return
	}
	api.RespondSuccess(c, detail)
}
