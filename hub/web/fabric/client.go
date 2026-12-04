// Package fabric correlates Hub read-only PierOps Fabric discovery requests
// with Agent responses, enforces network.read authorization, and records
// structured audit entries.
package fabric

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/internal/access"
	fabricstore "github.com/komari-monitor/komari/internal/fabric"
	"github.com/komari-monitor/komari/pkg/rpc"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	agent_runtime "github.com/komari-monitor/komari/web/agent"
	"github.com/komari-monitor/komari/web/api"
)

const defaultTimeout = 25 * time.Second

var (
	ErrOffline     = errors.New("agent is not connected")
	ErrLocalPolicy = agent_runtime.ErrLocalPolicy
	ErrUnsupported = errors.New("agent does not support fabric discovery operations")
	ErrTimeout     = errors.New("fabric discovery operation timed out")

	pendingMu sync.Mutex
	pending   = make(map[string]pendingCall)
)

type pendingCall struct {
	uuid     string
	response chan v2.FabricResult
}

// NodeStatusResponse wraps the Agent's read-only observation with explicit
// planned-state metadata so the UI always distinguishes planned, observed,
// and unknown states.
type NodeStatusResponse struct {
	NodeUUID     string                      `json:"node_uuid"`
	PlannedState string                      `json:"planned_state"`
	PlannedNote  string                      `json:"planned_note"`
	Observed     json.RawMessage             `json:"observed"`
	Networks     []fabricstore.FabricNetwork `json:"networks,omitempty"`
}

func Call(ctx context.Context, uuid, op string, args map[string]any) (json.RawMessage, error) {
	action := v2.FabricAction(op)
	if action != access.NetworkRead && action != access.NetworkInterfaceWrite && action != access.NetworkKeyRotate {
		return nil, errors.New("unsupported or forbidden fabric operation rejected")
	}
	if !agent_runtime.IsV2Client(uuid) {
		return nil, ErrUnsupported
	}
	requestID, err := newRequestID()
	if err != nil {
		return nil, err
	}

	started := time.Now()
	responses := make(chan v2.FabricResult, 1)
	pendingMu.Lock()
	pending[requestID] = pendingCall{uuid: uuid, response: responses}
	pendingMu.Unlock()
	defer removePending(requestID)

	operation, err := agent_runtime.PrepareOperation(ctx, uuid, v2.MethodAgentFabric, v2.FabricOperation{
		UUID:      uuid,
		RequestID: requestID,
		Op:        op,
		Args:      args,
	})
	if err != nil {
		return nil, err
	}
	defer operation.CancelQueued()
	if !operation.Dispatch() {
		return nil, ErrOffline
	}

	timer := time.NewTimer(defaultTimeout)
	defer timer.Stop()
	meta := rpc.MetaFromContext(ctx)
	select {
	case result := <-responses:
		durationMs := time.Since(started).Milliseconds()
		if !result.OK {
			msg := result.Error
			if msg == "" {
				msg = "fabric discovery failed"
			}
			_ = access.Default().Audit(meta, action, uuid, "error", fmt.Sprintf("op=%s duration_ms=%d err=%s", op, durationMs, truncateDetail(msg)))
			return nil, errors.New(msg)
		}
		_ = access.Default().Audit(meta, action, uuid, "ok", fmt.Sprintf("op=%s duration_ms=%d", op, durationMs))
		return result.Result, nil
	case <-timer.C:
		_ = access.Default().Audit(meta, action, uuid, "timeout", fmt.Sprintf("op=%s duration_ms=%d", op, time.Since(started).Milliseconds()))
		return nil, ErrTimeout
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func Resolve(result v2.FabricResult) bool {
	if result.RequestID == "" || result.UUID == "" {
		return false
	}
	pendingMu.Lock()
	wait, ok := pending[result.RequestID]
	if ok && wait.uuid != result.UUID {
		pendingMu.Unlock()
		return false
	}
	delete(pending, result.RequestID)
	pendingMu.Unlock()
	if !ok {
		return false
	}
	wait.response <- result
	return true
}

func removePending(requestID string) {
	pendingMu.Lock()
	delete(pending, requestID)
	pendingMu.Unlock()
}

func newRequestID() (string, error) {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return "fab-" + hex.EncodeToString(raw[:]), nil
}

func truncateDetail(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 160 {
		return s[:160]
	}
	return s
}

func HandleNodeStatus(c *gin.Context) {
	uuid := strings.TrimSpace(c.Param("uuid"))
	if uuid == "" {
		api.RespondError(c, http.StatusBadRequest, "node uuid is required")
		return
	}
	if !api.AuthorizeOperation(c, access.NetworkRead, uuid) {
		return
	}
	raw, err := Call(c.Request.Context(), uuid, "status", nil)
	if err != nil {
		respondFabricError(c, err)
		return
	}
	if !json.Valid(raw) {
		api.RespondError(c, http.StatusBadGateway, "invalid fabric response from agent")
		return
	}
	status := NodeStatusResponse{NodeUUID: uuid, PlannedState: "unknown", PlannedNote: "期望成员状态未知；只读发现不代表 Helper 内核收敛。", Observed: raw}
	if store, err := fabricstore.Default(); err == nil {
		if networks, err := store.NodeMemberships(uuid); err == nil {
			status.PlannedState = "unconfigured"
			status.PlannedNote = "没有期望成员分配；不证明节点上没有残留接口。"
			if len(networks) > 0 {
				status.PlannedState = "configured"
				status.PlannedNote = "已登记期望成员；不证明计划已下发或内核收敛。请另查计划运行记录及本机 Helper 状态。"
				status.Networks = networks
			}
		}
	}
	api.RespondSuccess(c, status)
}

func respondFabricError(c *gin.Context, err error) {
	status := http.StatusBadGateway
	switch {
	case errors.Is(err, fabricstore.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, access.ErrDenied), errors.Is(err, ErrLocalPolicy):
		status = http.StatusForbidden
	case errors.Is(err, ErrOffline), errors.Is(err, ErrUnsupported):
		status = http.StatusServiceUnavailable
	case errors.Is(err, ErrTimeout):
		status = http.StatusGatewayTimeout
	}
	api.RespondError(c, status, err.Error())
}

// CancelNode wakes pending callers after control-plane identity revocation.
func CancelNode(node string) {
	pendingMu.Lock()
	defer pendingMu.Unlock()
	for id, call := range pending {
		if call.uuid == node {
			delete(pending, id)
			select {
			case call.response <- v2.FabricResult{UUID: node, RequestID: id, OK: false, Error: "machine identity unavailable"}:
			default:
			}
		}
	}
}
