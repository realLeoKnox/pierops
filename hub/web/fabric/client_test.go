package fabric

import (
	"context"
	"encoding/json"
	"testing"

	v2 "github.com/komari-monitor/komari/protocol/v2"
)

func TestCallRejectsForbiddenOps(t *testing.T) {
	for _, op := range []string{"apply", "set_peer", "rotate_key", "commit", "rollback", "delete", ""} {
		if _, err := Call(context.Background(), "node-a", op, nil); err == nil {
			t.Fatalf("expected forbidden fabric op %q to be rejected", op)
		}
	}
}

func TestResolveValidatesNodeUUID(t *testing.T) {
	reqID := "fab-test-req-1"
	ch := make(chan v2.FabricResult, 1)
	pendingMu.Lock()
	pending[reqID] = pendingCall{uuid: "node-a", response: ch}
	pendingMu.Unlock()
	defer removePending(reqID)

	if Resolve(v2.FabricResult{UUID: "node-b", RequestID: reqID, OK: true, Result: json.RawMessage(`{"status":"available"}`)}) {
		t.Fatal("cross-node fabric result should be rejected")
	}
	if !Resolve(v2.FabricResult{UUID: "node-a", RequestID: reqID, OK: true, Result: json.RawMessage(`{"status":"available"}`)}) {
		t.Fatal("matching node fabric result should be accepted")
	}
	select {
	case got := <-ch:
		if !got.OK || got.UUID != "node-a" {
			t.Fatalf("unexpected resolved result: %+v", got)
		}
	default:
		t.Fatal("expected result on channel")
	}
}
