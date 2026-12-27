package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/komari-monitor/komari/internal/access"
	v2 "github.com/komari-monitor/komari/protocol/v2"
)

// Relay waits for one authenticated, correlated reply. An interrupted wait
// cannot prove whether a remote write took effect. Never retry it here.
func Relay[T v2.FileResult | v2.DockerResult | v2.FabricResult](ctx context.Context, p *PreparedOperation, replies <-chan T, timeout time.Duration, offline, timedOut error) (json.RawMessage, error) {
	var op, fallback string
	switch signed := p.params.(type) {
	case v2.FileOperation:
		op, fallback = signed.Op, "file operation failed"
	case v2.DockerOperation:
		op, fallback = signed.Op, "docker operation failed"
	case v2.FabricOperation:
		op, fallback = signed.Op, "fabric discovery failed"
	default:
		return nil, access.ErrDenied
	}
	// op comes from the signed protocol allowlist. Do not persist request
	// arguments, container names, paths, response bodies or Agent errors.
	started := time.Now()
	outcome, state := "error", "not_dispatched"
	defer func() {
		p.CancelQueued()
		reason := fmt.Sprintf("op=%s state=%s duration_ms=%d", op, state, time.Since(started).Milliseconds())
		if err := access.Default().Audit(p.meta, p.action, p.node, outcome, reason); err != nil {
			// Returning a retryable failure after execution could repeat a write.
			slog.Error("could not persist operation result audit", "action", p.action, "state", state)
		}
	}()
	if !p.dispatchContext(ctx) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, offline
	}
	state = "unconfirmed"
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case reply, open := <-replies:
		if !open {
			return nil, errors.New("machine identity unavailable")
		}
		// The three v2 response envelopes have identical fields.
		result := v2.FileResult(reply)
		if !result.OK {
			state = "negative_reply"
			if result.Error == "" {
				return nil, errors.New(fallback)
			}
			return nil, errors.New(result.Error)
		}
		if !json.Valid(result.Result) {
			state = "invalid_reply"
			return nil, errors.New("invalid operation response from agent")
		}
		outcome, state = "ok", "agent_ok"
		return result.Result, nil
	case <-timer.C:
		outcome = "timeout"
		return nil, timedOut
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			outcome = "timeout"
		}
		return nil, ctx.Err()
	}
}
