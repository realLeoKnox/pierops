// Package filemanager correlates panel file requests with agent responses.
package filemanager

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	v2 "github.com/komari-monitor/komari/protocol/v2"
	agent_runtime "github.com/komari-monitor/komari/web/agent"
)

const defaultTimeout = 30 * time.Second

var (
	ErrOffline      = errors.New("agent is not connected")
	ErrLocalPolicy  = agent_runtime.ErrLocalPolicy
	ErrUnsupported  = errors.New("agent does not support file operations")
	ErrTimeout      = errors.New("file operation timed out")
	ErrUnknownToken = errors.New("unknown or expired file operation")

	pendingMu sync.Mutex
	pending   = make(map[string]pendingCall)
)

type pendingCall struct {
	uuid     string
	response chan v2.FileResult
}

type CallOptions struct {
	Timeout time.Duration
}

// Call dispatches a metadata-only filesystem control operation. Binary file
// data must use the HTTP transfer endpoint exposed by the transfer package.
func Call(ctx context.Context, uuid, op string, args map[string]any, options ...CallOptions) (json.RawMessage, error) {
	if !agent_runtime.IsV2Client(uuid) {
		return nil, ErrUnsupported
	}
	timeout := defaultTimeout
	if len(options) > 0 && options[0].Timeout > 0 {
		timeout = options[0].Timeout
	}
	requestID, err := newRequestID()
	if err != nil {
		return nil, err
	}

	responses := make(chan v2.FileResult, 1)
	pendingMu.Lock()
	pending[requestID] = pendingCall{uuid: uuid, response: responses}
	pendingMu.Unlock()
	defer removePending(requestID)

	operation, err := agent_runtime.PrepareOperation(ctx, uuid, v2.MethodAgentFile, v2.FileOperation{
		UUID:      uuid,
		RequestID: requestID,
		Op:        op,
		Args:      args,
	})
	if err != nil {
		return nil, err
	}
	return agent_runtime.Relay(ctx, operation, responses, timeout, ErrOffline, ErrTimeout)
}

func Resolve(result v2.FileResult) bool {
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
	if _, ok := pending[requestID]; ok {
		delete(pending, requestID)
	}
	pendingMu.Unlock()
}

func newRequestID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", fmt.Errorf("generate file request id: %w", err)
	}
	return hex.EncodeToString(id[:]), nil
}

// CancelNode wakes pending callers after control-plane identity revocation.
func CancelNode(node string) {
	pendingMu.Lock()
	defer pendingMu.Unlock()
	for id, call := range pending {
		if call.uuid == node {
			delete(pending, id)
			// Resolve removes the entry under the same lock before sending.
			// Closing a still-pending call is distinct from an Agent rejection.
			close(call.response)
		}
	}
}
