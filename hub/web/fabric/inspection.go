package fabric

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/internal/access"
	fabricstore "github.com/komari-monitor/komari/internal/fabric"
	"github.com/komari-monitor/komari/pkg/rpc"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	"github.com/komari-monitor/komari/web/api"
)

// The platform gate requires owner for this network-wide view. Also authorize
// and audit the individual read before the node receives a signed operation.
func HandleMemberInspection(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	id, err := strconv.ParseUint(c.Param("id"), 10, strconv.IntSize)
	uuid := strings.TrimSpace(c.Param("uuid"))
	var req struct {
		Revision int64 `json:"base_revision"`
	}
	if err != nil || id == 0 || uuid == "" || c.ShouldBindJSON(&req) != nil || req.Revision <= 0 {
		api.RespondError(c, http.StatusBadRequest, "network, member and base_revision required")
		return
	}
	if !api.AuthorizeOperation(c, access.NetworkRead, uuid) {
		return
	}
	store, err := fabricstore.Default()
	if err != nil {
		api.RespondError(c, 503, "fabric store unavailable")
		return
	}
	result, err := inspectMember(rpc.NewContextWithMeta(c.Request.Context(), api.OperationMeta(c)), store, uint(id), uuid, req.Revision, Call)
	switch {
	case errors.Is(err, fabricstore.ErrRevisionConflict):
		api.RespondError(c, 409, "network revision changed")
	case errors.Is(err, fabricstore.ErrNotFound):
		api.RespondError(c, 404, "network or member unavailable")
	case err != nil:
		api.RespondError(c, 502, "managed inspection unavailable")
	default:
		result.SampleRef = rememberSample(access.Actor(api.OperationMeta(c)), result)
		api.RespondSuccess(c, result)
	}
}

func inspectMember(ctx context.Context, s *fabricstore.Store, id uint, uuid string, revision int64, dispatch dispatchFunc) (fabricstore.InspectionResult, error) {
	var empty fabricstore.InspectionResult
	target, err := s.InspectionTarget(id, uuid, revision)
	if err != nil {
		return empty, err
	}
	raw, err := dispatch(ctx, uuid, "inspect_managed", map[string]any{"interface": target.Interface})
	if err != nil {
		return empty, err
	}
	var obs v2.ManagedInspection
	if len(raw) > 64*1024 || json.Unmarshal(raw, &obs) != nil {
		return empty, fabricstore.ErrInspectionUnavailable
	}
	net, err := s.GetNetwork(id)
	if err != nil {
		return empty, err
	}
	if net.Revision != revision {
		return empty, fabricstore.ErrRevisionConflict
	}
	return target.Compare(obs, time.Now().UTC())
}
