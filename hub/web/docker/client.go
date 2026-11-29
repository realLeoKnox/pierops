// Package docker correlates Hub read-only Docker requests with Agent responses,
// enforces docker.read authorization, and records structured audit entries.
package docker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/internal/access"
	"github.com/komari-monitor/komari/pkg/rpc"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	agent_runtime "github.com/komari-monitor/komari/web/agent"
	"github.com/komari-monitor/komari/web/api"
)

const defaultTimeout = 25 * time.Second

var (
	ErrOffline     = errors.New("agent is not connected")
	ErrLocalPolicy = agent_runtime.ErrLocalPolicy
	ErrUnsupported = errors.New("agent does not support docker read operations")
	ErrTimeout     = errors.New("docker operation timed out")

	pendingMu sync.Mutex
	pending   = make(map[string]pendingCall)
)

type pendingCall struct {
	uuid     string
	response chan v2.DockerResult
}

func Call(ctx context.Context, uuid, op string, args map[string]any) (json.RawMessage, error) {
	action := v2.DockerAction(op)
	if action != access.DockerRead && action != access.DockerWrite {
		return nil, errors.New("unsupported or forbidden docker operation rejected")
	}
	if !agent_runtime.IsV2Client(uuid) {
		return nil, ErrUnsupported
	}
	requestID, err := newRequestID()
	if err != nil {
		return nil, err
	}

	started := time.Now()
	responses := make(chan v2.DockerResult, 1)
	pendingMu.Lock()
	pending[requestID] = pendingCall{uuid: uuid, response: responses}
	pendingMu.Unlock()
	defer removePending(requestID)

	operation, err := agent_runtime.PrepareOperation(ctx, uuid, v2.MethodAgentDocker, v2.DockerOperation{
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
	targetID, _ := args["id"].(string)
	auditSuffix := "op=" + op
	if targetID != "" {
		auditSuffix += " id=" + truncateDetail(targetID)
	}
	select {
	case result := <-responses:
		durationMs := time.Since(started).Milliseconds()
		if !result.OK {
			msg := result.Error
			if msg == "" {
				msg = "docker operation failed"
			}
			_ = access.Default().Audit(meta, action, uuid, "error", fmt.Sprintf("%s duration_ms=%d err=%s", auditSuffix, durationMs, truncateDetail(msg)))
			return nil, errors.New(msg)
		}
		_ = access.Default().Audit(meta, action, uuid, "ok", fmt.Sprintf("%s duration_ms=%d", auditSuffix, durationMs))
		return result.Result, nil
	case <-timer.C:
		_ = access.Default().Audit(meta, action, uuid, "timeout", fmt.Sprintf("%s duration_ms=%d", auditSuffix, time.Since(started).Milliseconds()))
		return nil, ErrTimeout
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func Resolve(result v2.DockerResult) bool {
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
	return "dkr-" + hex.EncodeToString(raw[:]), nil
}

func truncateDetail(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 160 {
		return s[:160]
	}
	return s
}

func HandleInfo(c *gin.Context) {
	handleDockerRead(c, "info", nil)
}

func HandleContainers(c *gin.Context) {
	all := true
	if raw := strings.TrimSpace(c.Query("all")); raw != "" {
		if parsed, err := strconv.ParseBool(raw); err == nil {
			all = parsed
		}
	}
	handleDockerRead(c, "containers", map[string]any{"all": all})
}

func HandleInspect(c *gin.Context) {
	id := strings.TrimSpace(c.Param("id"))
	if id == "" {
		api.RespondError(c, http.StatusBadRequest, "container id is required")
		return
	}
	handleDockerRead(c, "inspect", map[string]any{"id": id})
}

func HandleLogs(c *gin.Context) {
	id := strings.TrimSpace(c.Param("id"))
	if id == "" {
		api.RespondError(c, http.StatusBadRequest, "container id is required")
		return
	}
	tail := 100
	if raw := strings.TrimSpace(c.Query("tail")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil {
			tail = parsed
		}
	}
	timestamps := false
	if raw := strings.TrimSpace(c.Query("timestamps")); raw != "" {
		if parsed, err := strconv.ParseBool(raw); err == nil {
			timestamps = parsed
		}
	}
	handleDockerRead(c, "logs", map[string]any{"id": id, "tail": tail, "timestamps": timestamps})
}

func HandleStats(c *gin.Context) {
	id := strings.TrimSpace(c.Param("id"))
	if id == "" {
		api.RespondError(c, http.StatusBadRequest, "container id is required")
		return
	}
	handleDockerRead(c, "stats", map[string]any{"id": id})
}

func HandleStart(c *gin.Context) {
	handleDockerWrite(c, "start")
}

func HandleStop(c *gin.Context) {
	handleDockerWrite(c, "stop")
}

func HandleRestart(c *gin.Context) {
	handleDockerWrite(c, "restart")
}

func handleDockerWrite(c *gin.Context, op string) {
	uuid := strings.TrimSpace(c.Param("uuid"))
	id := strings.TrimSpace(c.Param("id"))
	if uuid == "" || id == "" {
		api.RespondError(c, http.StatusBadRequest, "node uuid and container id are required")
		return
	}
	if !api.AuthorizeOperation(c, access.DockerWrite, uuid) {
		return
	}
	if err := api.VerifySensitive2FA(c); err != nil {
		api.RespondError(c, 401, "sensitive operation verification required")
		return
	}
	var req struct {
		Confirm string `json:"confirm"`
		Timeout int    `json:"timeout"`
		Reason  string `json:"reason"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.Confirm) != id {
		api.RespondError(c, http.StatusBadRequest, "explicit confirmation matching container id is required")
		return
	}
	args := map[string]any{"id": id}
	if op == "stop" || op == "restart" {
		args["timeout"] = req.Timeout
	}
	raw, err := Call(c.Request.Context(), uuid, op, args)
	if err != nil {
		respondDockerError(c, err)
		return
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		api.RespondError(c, http.StatusBadGateway, "invalid docker response from agent")
		return
	}
	api.RespondSuccess(c, decoded)
}

func handleDockerRead(c *gin.Context, op string, args map[string]any) {
	uuid := strings.TrimSpace(c.Param("uuid"))
	if uuid == "" {
		api.RespondError(c, http.StatusBadRequest, "node uuid is required")
		return
	}
	if !api.AuthorizeOperation(c, access.DockerRead, uuid) {
		return
	}
	raw, err := Call(c.Request.Context(), uuid, op, args)
	if err != nil {
		respondDockerError(c, err)
		return
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		api.RespondError(c, http.StatusBadGateway, "invalid docker response from agent")
		return
	}
	api.RespondSuccess(c, decoded)
}

func respondDockerError(c *gin.Context, err error) {
	status := http.StatusBadGateway
	switch {
	case errors.Is(err, access.ErrDenied), errors.Is(err, ErrLocalPolicy):
		status = http.StatusForbidden
	case errors.Is(err, ErrOffline), errors.Is(err, ErrUnsupported):
		status = http.StatusServiceUnavailable
	case errors.Is(err, ErrTimeout):
		status = http.StatusGatewayTimeout
	case strings.Contains(err.Error(), "invalid container identifier"):
		status = http.StatusBadRequest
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
			case call.response <- v2.DockerResult{UUID: node, RequestID: id, OK: false, Error: "machine identity unavailable"}:
			default:
			}
		}
	}
}
