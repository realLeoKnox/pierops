package fabric

import (
	"context"
	"strings"
	"testing"
	"time"

	v2 "github.com/komari-monitor/komari/protocol/v2"
)

// Exercise the last write in the snapshot transaction against a throwaway
// SQLite database. The trigger only rejects scheduled snapshot audit rows.
func TestScheduledAuditFailureRollsBackAllEvidence(t *testing.T) {
	ctx := context.Background()
	s, p := patrolFixture(t)
	if err := s.ConfigureNotices(ctx, p.NetworkID, 0, p.Owner, "fixture", true); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < SnapshotLimit; i++ {
		if _, err := s.SaveSnapshot(ctx, p.NetworkID, p.Revision, p.Owner, nil); err != nil {
			t.Fatal(err)
		}
	}
	before, err := s.ListSnapshots(p.NetworkID)
	if err != nil || len(before) != SnapshotLimit {
		t.Fatal("fixture retention", err)
	}
	if err := s.db.Exec(`CREATE TRIGGER reject_scheduled_audit BEFORE INSERT ON operation_audits
 WHEN NEW.action='network.snapshot.create' AND NEW.reason='scheduled'
 BEGIN SELECT RAISE(ABORT,'fixture audit failure'); END`).Error; err != nil {
		t.Fatal(err)
	}
	sample := SnapshotObservation{ManagedInspection: v2.ManagedInspection{Interface: "pf0", Fingerprint: v2.WireGuardFingerprint(fixtureWGPub(1)), ObservedAt: time.Now().UTC(), CommittedRevision: p.Revision}, PeerIssues: map[string]int{"missing": 1}}
	samples := map[string]SnapshotObservation{"node-a": sample}
	if err := s.SavePatrol(ctx, p, samples); err == nil || !strings.Contains(err.Error(), "fixture audit failure") {
		t.Fatal("did not reach final audit", err)
	}
	after, err := s.ListSnapshots(p.NetworkID)
	if err != nil || len(after) != len(before) {
		t.Fatal("snapshot count changed", err)
	}
	for i := range before {
		if before[i].ID != after[i].ID {
			t.Fatal("retention pruning not rolled back")
		}
	}
	for _, model := range []any{&FabricAlert{}, &FabricAlertCursor{}, &AlertNotice{}} {
		var count int64
		if err := s.db.Model(model).Where("network_id = ?", p.NetworkID).Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("%T leaked after rollback: %d, %v", model, count, err)
		}
	}
	next, runs, err := s.PatrolStatus(p.NetworkID)
	if err != nil || next != p || len(runs) != 1 || runs[0].Finished != nil || runs[0].Outcome != "running" || runs[0].Snapshot != 0 {
		t.Fatal("premature patrol completion", err)
	}
	if err := s.StopFailedPatrol(p, "not_saved"); err != nil {
		t.Fatal(err)
	}
	next, runs, err = s.PatrolStatus(p.NetworkID)
	if err != nil || next.Remaining != 0 || next.Running != 0 || len(runs) != 1 || runs[0].Outcome != "not_saved" || runs[0].Snapshot != 0 {
		t.Fatal("inconsistent failure state", err)
	}
}
