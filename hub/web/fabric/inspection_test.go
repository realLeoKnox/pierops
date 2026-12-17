package fabric

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	fabricstore "github.com/komari-monitor/komari/internal/fabric"
	v2 "github.com/komari-monitor/komari/protocol/v2"
)

func TestInspectionTracksRemovalAndRejectsStale(t *testing.T) {
	s, id := testOrchestratorStore(t)
	net, err := s.GetNetwork(id)
	if err != nil {
		t.Fatal(err)
	}
	target, err := s.InspectionTarget(id, "hub-1", net.Revision)
	if err != nil {
		t.Fatal(err)
	}
	live := v2.ManagedInspection{Interface: "pf0", Fingerprint: target.Fingerprint, ObservedAt: time.Now(), CommittedRevision: net.Revision, Peers: target.Peers, ForwardPolicy: "drop"}
	calls := 0
	dispatch := func(_ context.Context, node, op string, args map[string]any) (json.RawMessage, error) {
		calls++
		if node != "hub-1" || op != "inspect_managed" || args["interface"] != "pf0" || len(args) != 1 {
			t.Fatal("incorrect target")
		}
		return json.Marshal(live)
	}
	read := func(rev int64) (fabricstore.InspectionResult, error) {
		return inspectMember(context.Background(), s, id, "hub-1", rev, dispatch)
	}
	if _, err := read(net.Revision - 1); !errors.Is(err, fabricstore.ErrRevisionConflict) || calls != 0 {
		t.Fatal("stale dispatch")
	}
	got, err := read(net.Revision)
	if err != nil || len(got.Peers) != 2 || got.Peers[0].State != "match" || got.Peers[1].State != "match" {
		t.Fatal(err, got)
	}
	if err := s.ReleaseNodeIPReviewed(id, "spoke-2", net.Revision, "owner"); err != nil {
		t.Fatal(err)
	}
	got, err = read(net.Revision + 1)
	if err != nil || got.Observed.CommittedRevision == got.DesiredRevision || len(got.Peers) != 2 || (got.Peers[0].State != "removed_key" && got.Peers[1].State != "removed_key") {
		t.Fatal(err, got)
	}
	live.Peers = nil
	if _, err := read(net.Revision + 1); err == nil {
		t.Fatal("accepted absent peer array")
	}
	live.Peers = []v2.InspectedPeer{}
	if got, err := read(net.Revision + 1); err != nil || len(got.Peers) != 1 || got.Peers[0].State != "missing" {
		t.Fatal(err, got)
	}
	live.Peers = []v2.InspectedPeer{{Fingerprint: target.Peers[0].Fingerprint, AllowedIPs: []string{"10.66.0.0/24"}}, {Fingerprint: target.Fingerprint, AllowedIPs: []string{}}}
	got, err = read(net.Revision + 1)
	if err != nil || len(got.Peers) != 2 {
		t.Fatal(err)
	}
	states := map[string]bool{}
	for _, p := range got.Peers {
		states[p.State] = true
	}
	if !states["allowed_ips_changed"] || !states["extra"] {
		t.Fatal(states)
	}
	_, err = inspectMember(context.Background(), s, id, "hub-1", net.Revision+1, func(_ context.Context, _, _ string, _ map[string]any) (json.RawMessage, error) {
		if _, err := s.AllocateNodeIP(id, "new-node", ""); err != nil {
			t.Fatal(err)
		}
		return json.Marshal(live)
	})
	if !errors.Is(err, fabricstore.ErrRevisionConflict) {
		t.Fatal("concurrent mutation accepted", err)
	}
}

func TestInspectionRejectsInvalidObservation(t *testing.T) {
	s, id := testOrchestratorStore(t)
	net, _ := s.GetNetwork(id)
	target, err := s.InspectionTarget(id, "spoke-1", net.Revision)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, mutate := range []func(*v2.ManagedInspection){
		func(o *v2.ManagedInspection) { o.Interface = "pf1" },
		func(o *v2.ManagedInspection) { o.ObservedAt = now.Add(-2 * time.Minute) },
		func(o *v2.ManagedInspection) { o.Peers = append(o.Peers, o.Peers[0]) },
		func(o *v2.ManagedInspection) { o.Peers[0].AllowedIPs = nil },
		func(o *v2.ManagedInspection) { o.Peers[0].AllowedIPs = []string{"invalid"} },
	} {
		obs := v2.ManagedInspection{Interface: "pf0", Fingerprint: target.Fingerprint, ObservedAt: now, CommittedRevision: 1, Peers: []v2.InspectedPeer{target.Peers[0]}, ForwardPolicy: "unknown"}
		mutate(&obs)
		if _, err := target.Compare(obs, now); err == nil {
			t.Fatal("invalid observation accepted")
		}
	}
}
