package fabric

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/internal/access"
	store "github.com/komari-monitor/komari/internal/fabric"
	"github.com/komari-monitor/komari/pkg/rpc"
	logger "github.com/komari-monitor/komari/utils/log"
	"github.com/komari-monitor/komari/web/api"
)

func HandlePatrol(c *gin.Context) {
	s, id := snapshotRequest(c)
	if s == nil {
		return
	}
	p, runs, err := s.PatrolStatus(id)
	if err != nil {
		api.RespondError(c, 500, "schedule unavailable")
		return
	}
	api.RespondSuccess(c, gin.H{"paused": store.BackgroundPaused(), "pending_closure": p.PendingClosure(time.Now()), "plan": p, "runs": runs})
}

func HandleConfigurePatrol(c *gin.Context) {
	meta := api.OperationMeta(c)
	_, key := c.Get("api_key")
	if key || meta.Principal == nil || meta.Principal.Type != rpc.PrincipalUser || c.GetHeader("Authorization") != "" {
		api.RespondError(c, 403, "owner session required")
		return
	}
	if !api.AuthorizeOperation(c, access.Manage, "") {
		return
	}
	var req struct {
		Version  uint  `json:"version"`
		Revision int64 `json:"base_revision"`
		Enabled  *bool `json:"enabled"`
		Minutes  int   `json:"minutes"`
		Rounds   int   `json:"rounds"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2048)
	if c.ShouldBindJSON(&req) != nil || req.Enabled == nil {
		api.RespondError(c, 400, "invalid schedule")
		return
	}
	if *req.Enabled && api.VerifySensitive2FA(c) != nil {
		api.RespondError(c, 401, "sensitive verification required")
		return
	}
	s, id := snapshotRequest(c)
	if s == nil {
		return
	}
	err := s.ConfigurePatrol(c.Request.Context(), id, req.Version, req.Revision, access.Actor(meta), *req.Enabled, req.Minutes, req.Rounds)
	switch {
	case errors.Is(err, store.ErrBackgroundPaused):
		api.RespondError(c, 423, "Fabric background work paused")
	case errors.Is(err, store.ErrInspectionUnavailable):
		api.RespondError(c, 422, "star plan not ready for inspection")
	case errors.Is(err, store.ErrNotFound):
		api.RespondError(c, 404, "network not found")
	case errors.Is(err, store.ErrRevisionConflict):
		api.RespondError(c, 409, "schedule or network changed, or unsupported limits")
	case errors.Is(err, access.ErrDenied):
		api.RespondError(c, 403, "owner required")
	case err != nil:
		api.RespondError(c, 500, "schedule unavailable")
	default:
		api.RespondSuccess(c, gin.H{"enabled": *req.Enabled})
	}
}

// One worker per Hub. No login material is copied into a plan or replayed.
func RunPatrols(ctx context.Context) {
	if store.BackgroundPaused() {
		return
	}
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s, err := store.Default()
			if err != nil {
				logger.Warnf("fabric", "patrol store unavailable")
				continue
			}
			p, err := s.ClaimPatrol(ctx)
			if err != nil {
				if ctx.Err() == nil {
					logger.Warnf("fabric", "patrol claim failed")
				}
				continue
			}
			if p.Running == 0 {
				continue
			}
			if outcome := executePatrol(ctx, s, p); outcome != "" {
				if err := s.StopFailedPatrol(p, outcome); err != nil && !errors.Is(err, store.ErrRevisionConflict) {
					logger.Warnf("fabric", "patrol finalization failed")
				}
			}
		}
	}
}

func executePatrol(parent context.Context, s *store.Store, p store.PatrolPlan) string {
	ctx, cancel := context.WithDeadline(parent, time.Unix(p.Until, 0))
	defer cancel()
	// Waiting plans can survive restarts, but do not dispatch old restored jobs.
	if time.Now().Unix()-p.Next >= 3600 {
		return "expired"
	}
	net, err := s.GetNetwork(p.NetworkID)
	if err != nil || net.Revision != p.Revision {
		return "stale"
	}
	members, err := s.ListAllocations(p.NetworkID)
	if err != nil || len(members) == 0 || len(members) > 256 {
		return "unavailable"
	}
	samples := make(map[string]store.SnapshotObservation)
	for _, m := range members {
		if ctx.Err() != nil {
			return "interrupted"
		}
		uuid := m.NodeUUID
		principal := &rpc.Principal{Type: rpc.PrincipalPatrol, PatrolActor: p.Actor(), PatrolInterface: net.InterfaceName,
			PatrolPermit: func(node string) bool { return node == uuid && s.PatrolAllowed(ctx, p, node, net.InterfaceName) }}
		meta := &rpc.ContextMeta{Principal: principal}
		if access.Default().Authorize(meta, access.NetworkRead, uuid) != nil {
			return "denied"
		}
		result, err := inspectMember(rpc.NewContextWithMeta(ctx, meta), s, p.NetworkID, uuid, p.Revision, Call)
		if errors.Is(err, store.ErrRevisionConflict) {
			return "stale"
		}
		if errors.Is(err, access.ErrDenied) {
			return "denied"
		}
		if err == nil {
			samples[uuid] = snapshotObservation(result)
		}
	}
	if ctx.Err() != nil {
		return "interrupted"
	}
	if len(samples) == 0 {
		return "unavailable"
	}
	if err := s.SavePatrol(ctx, p, samples); err != nil {
		return "not_saved"
	}
	return ""
}
