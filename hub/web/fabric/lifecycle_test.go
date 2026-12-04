package fabric

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	fabricstore "github.com/komari-monitor/komari/internal/fabric"
)

func TestRotateWithoutNetworkIDInvalidatesOldPlan(t *testing.T) {
	s, id := testOrchestratorStore(t)
	old, _ := s.BuildStarPlan(id)
	key := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("n", 32)))
	calls := 0
	dispatch := func(_ context.Context, node, op string, args map[string]any) (json.RawMessage, error) {
		calls++
		if node != "spoke-1" || op != "rotate_key" || args["interface"] != "pf0" {
			t.Fatal("wrong rotation scope")
		}
		return json.Marshal(map[string]any{"interface": "pf0", "public_key": key})
	}
	if _, err := changeNodeKey(context.Background(), s, "spoke-1", "pf0", "rotate_key", 0, dispatch); err != nil {
		t.Fatal(err)
	}
	next, _ := s.BuildStarPlan(id)
	if !next.Ready || next.BaseRevision != old.BaseRevision+1 || next.PlanDigest == old.PlanDigest {
		t.Fatal("rotation did not invalidate preview", next)
	}
	found := false
	for _, p := range next.Nodes[0].Spec.Peers {
		if p.PublicKey == key {
			found = true
		}
	}
	if !found {
		t.Fatal("core still trusts old key")
	}
	if _, err := ExecuteStarPlan(context.Background(), s, id, old.BaseRevision, old.PlanDigest, "owner", dispatch); !errors.Is(err, fabricstore.ErrRevisionConflict) {
		t.Fatal("stale plan accepted", err)
	}
	if calls != 1 {
		t.Fatal("stale plan dispatched")
	}
	// An incorrect explicit network/interface cannot mutate the helper.
	if _, err := changeNodeKey(context.Background(), s, "spoke-1", "pf1", "rotate_key", id, dispatch); !errors.Is(err, fabricstore.ErrNotFound) {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatal("invalid scope dispatched")
	}
	// Reconciliation keygen with the same key must not churn revisions.
	if err := s.RecordInterfacePublicKey("spoke-1", "pf0", key, 0); err != nil {
		t.Fatal(err)
	}
	net, _ := s.GetNetwork(id)
	if net.Revision != next.BaseRevision {
		t.Fatal("same key bumped revision")
	}
}

func TestMalformedLocalKeyResponseCannotUpdatePlan(t *testing.T) {
	s, id := testOrchestratorStore(t)
	before, _ := s.GetNetwork(id)
	for _, response := range []string{`{"public_key":"bad","interface":"pf0"}`, `{"public_key":"bad","interface":"pf1"}`, `{}`} {
		_, err := changeNodeKey(context.Background(), s, "spoke-1", "pf0", "rotate_key", id, func(context.Context, string, string, map[string]any) (json.RawMessage, error) {
			return json.RawMessage(response), nil
		})
		if err == nil || !strings.Contains(err.Error(), "reconcile") {
			t.Fatal("unverified helper result accepted", err)
		}
	}
	after, _ := s.GetNetwork(id)
	if after.Revision != before.Revision {
		t.Fatal("bad response changed revision")
	}
}

func TestChangedLocalKeyWithFailedRegistrationIsNotSuccess(t *testing.T) {
	s, id := testOrchestratorStore(t)
	key := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("z", 32)))
	_, err := changeNodeKey(context.Background(), s, "spoke-1", "pf0", "rotate_key", 0, func(context.Context, string, string, map[string]any) (json.RawMessage, error) {
		if err := s.ReleaseNodeIP(id, "spoke-1"); err != nil {
			t.Fatal(err)
		}
		return json.Marshal(map[string]any{"interface": "pf0", "public_key": key})
	})
	if err == nil || !strings.Contains(err.Error(), "Hub registration failed") {
		t.Fatal("partial key change incorrectly succeeded", err)
	}
}
