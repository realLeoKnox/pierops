package fabric

import (
	"context"
	"errors"
	"testing"
	"time"

	v2 "github.com/komari-monitor/komari/protocol/v2"
)

func TestAlertEvidenceOrderingAndAcknowledgement(t *testing.T) {
	ctx := context.Background()
	s, p := patrolFixture(t)
	at := time.Now().UTC().Add(-time.Minute)
	save := func(offset int, missing int) FabricSnapshot {
		t.Helper()
		samples := map[string]SnapshotObservation{}
		if missing >= 0 {
			samples["node-a"] = SnapshotObservation{ManagedInspection: v2.ManagedInspection{Interface: "pf0", Fingerprint: v2.WireGuardFingerprint(fixtureWGPub(1)), CommittedRevision: p.Revision, ObservedAt: at.Add(time.Duration(offset) * time.Second)}, PeerIssues: map[string]int{"missing": missing}}
		}
		row, err := s.SaveSnapshot(ctx, p.NetworkID, p.Revision, p.Owner, samples)
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	get := func() FabricAlert {
		t.Helper()
		rows, err := s.Alerts(p.NetworkID)
		if err != nil || len(rows) != 1 {
			t.Fatal("unexpected alerts", err, len(rows))
		}
		return rows[0]
	}
	first := save(2, 1)
	a := get()
	ack := func(network, snapshot uint) error { return s.AcknowledgeAlert(ctx, network, a.ID, snapshot, p.Owner) }
	if !errors.Is(ack(p.NetworkID+1, first.ID), ErrRevisionConflict) {
		t.Fatal("cross-network acknowledgement")
	}
	if err := ack(p.NetworkID, first.ID); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(ack(p.NetworkID, first.ID), ErrRevisionConflict) {
		t.Fatal("duplicate acknowledgement")
	}
	save(0, -1)
	save(1, 0)
	save(2, 0)
	if a = get(); a.Hits != 1 || a.ClosedAt != nil || a.AcknowledgedAt == nil {
		t.Fatal("missing or stale evidence changed alert")
	}
	latest := save(3, 2)
	if a = get(); a.Hits != 2 || a.Count != 2 || a.AcknowledgedAt != nil || a.LastSnapshot != latest.ID {
		t.Fatal("new evidence not applied")
	}
	if !errors.Is(ack(p.NetworkID, first.ID), ErrRevisionConflict) {
		t.Fatal("stale acknowledgement")
	}
	save(4, 0)
	save(3, 1)
	if a = get(); a.Closure != "cleared" || a.ClosedAt == nil {
		t.Fatal("recovery not preserved")
	}
	if !errors.Is(ack(p.NetworkID, latest.ID), ErrRevisionConflict) {
		t.Fatal("closed alert acknowledged")
	}
	for i := 0; i < SnapshotLimit; i++ {
		save(0, -1)
	}
	rows, err := s.ListSnapshots(p.NetworkID)
	if err != nil || len(rows) != SnapshotLimit {
		t.Fatal("retention", err)
	}
	if _, err := s.Snapshot(p.NetworkID, first.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("evicted snapshot still present")
	}
	if _, err := s.Snapshot(p.NetworkID+1, rows[0].ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("cross-network snapshot returned")
	}
}

func TestAlertRejoinDoesNotReportRecovery(t *testing.T) {
	ctx := context.Background()
	s, p := patrolFixture(t)
	if err := s.ConfigureNotices(ctx, p.NetworkID, 0, p.Owner, "fixture", true); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Add(-time.Minute)
	save := func(rev int64) {
		t.Helper()
		at = at.Add(time.Second)
		obs := SnapshotObservation{ManagedInspection: v2.ManagedInspection{Interface: "pf0", Fingerprint: v2.WireGuardFingerprint(fixtureWGPub(1)), ObservedAt: at, CommittedRevision: rev}, PeerIssues: map[string]int{"missing": 1}}
		if _, err := s.SaveSnapshot(ctx, p.NetworkID, rev, p.Owner, map[string]SnapshotObservation{"node-a": obs}); err != nil {
			t.Fatal(err)
		}
	}
	save(p.Revision)
	prior, err := s.Alerts(p.NetworkID)
	if err != nil || len(prior) != 1 {
		t.Fatal("fixture alert", err)
	}
	if err := s.AcknowledgeAlert(ctx, p.NetworkID, prior[0].ID, prior[0].LastSnapshot, p.Owner); err != nil {
		t.Fatal(err)
	}
	if err := s.ReleaseNodeIPReviewed(p.NetworkID, "node-a", p.Revision, p.Owner); err != nil {
		t.Fatal(err)
	}
	// No intervening snapshot records the absence. The new allocation must
	// still start its own incident even though the UUID and signal are identical.
	if _, err := s.AllocateNodeIP(p.NetworkID, "node-a", ""); err != nil {
		t.Fatal(err)
	}
	net, err := s.GetNetwork(p.NetworkID)
	if err != nil {
		t.Fatal(err)
	}
	save(net.Revision)
	rows, err := s.Alerts(p.NetworkID)
	if err != nil || len(rows) != 2 {
		t.Fatal("expected separate incidents", err)
	}
	current, old := rows[0], rows[1]
	if old.ID != prior[0].ID || old.Closure != "left" || old.AcknowledgedAt == nil || current.ClosedAt != nil || current.AcknowledgedAt != nil || current.Hits != 1 || current.AllocationID == old.AllocationID {
		t.Fatal("membership identity conflated")
	}
	_, notices, err := s.Notices(p.NetworkID)
	if err != nil || len(notices) != 2 || notices[0].Opened != 1 || notices[0].Cleared != 0 {
		t.Fatal("unexpected recovery digest", err)
	}
}
