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
			samples["node-a"] = SnapshotObservation{ManagedInspection: v2.ManagedInspection{Interface: "pf0", CommittedRevision: p.Revision, ObservedAt: at.Add(time.Duration(offset) * time.Second)}, PeerIssues: map[string]int{"missing": missing}}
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
