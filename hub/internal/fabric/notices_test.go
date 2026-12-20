package fabric

import (
	"context"
	"testing"
	"time"

	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/internal/access"
	v2 "github.com/komari-monitor/komari/protocol/v2"
)

func TestNoticeTransitionsAndCancellation(t *testing.T) {
	ctx := context.Background()
	s, p := patrolFixture(t)
	at := time.Now().UTC().Add(-time.Minute)
	save := func(count int) {
		t.Helper()
		at = at.Add(time.Second)
		sample := SnapshotObservation{ManagedInspection: v2.ManagedInspection{Interface: "pf0", Fingerprint: v2.WireGuardFingerprint(fixtureWGPub(1)), ObservedAt: at, CommittedRevision: p.Revision}, PeerIssues: map[string]int{"missing": count}}
		if _, err := s.SaveSnapshot(ctx, p.NetworkID, p.Revision, p.Owner, map[string]SnapshotObservation{"node-a": sample}); err != nil {
			t.Fatal(err)
		}
	}
	save(1)
	save(0)
	if _, rows, err := s.Notices(p.NetworkID); err != nil || len(rows) != 0 {
		t.Fatal("default must be silent", err)
	}
	if err := s.ConfigureNotices(ctx, p.NetworkID, 0, p.Owner, "fixture", true); err != nil {
		t.Fatal(err)
	}
	save(2)
	save(1)
	save(0)
	policy, rows, err := s.Notices(p.NetworkID)
	if err != nil || len(rows) != 2 || rows[1].Opened != 1 || rows[0].Cleared != 1 {
		t.Fatal("unexpected incident digests", rows, err)
	}
	n, err := s.ClaimNotice(ctx, "different")
	if err != nil || n.State != "unavailable" {
		t.Fatal("changed channel allowed", err)
	}
	n, err = s.ClaimNotice(ctx, "fixture")
	if err != nil || n.State != "sending" || n.Cleared != 1 {
		t.Fatal("missing recovery", err)
	}
	if err := s.db.Model(&AlertNotice{}).Where("id = ?", n.ID).UpdateColumn("updated_at", time.Now().UTC().Add(-time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	if replay, err := s.ClaimNotice(ctx, "fixture"); err != nil || replay.ID != 0 {
		t.Fatal("uncertain delivery replayed", err)
	}
	if err := s.FinishNotice(n.ID, "accepted"); err == nil {
		t.Fatal("stale success accepted")
	}
	save(1)
	if err := s.ConfigureNotices(ctx, p.NetworkID, policy.Version, p.Owner, "", false); err != nil {
		t.Fatal(err)
	}
	_, rows, err = s.Notices(p.NetworkID)
	if err != nil || len(rows) != 3 || rows[0].State != "cancelled" || rows[1].State != "unknown" {
		t.Fatal("disable failed", rows, err)
	}
}

func TestNoticeAuthorizationRecheckedAtClaim(t *testing.T) {
	ctx := context.Background()
	s, p := patrolFixture(t)
	if err := s.ConfigureNotices(ctx, p.NetworkID, 0, p.Owner, "fixture", true); err != nil {
		t.Fatal(err)
	}
	if err := queueNotice(s.db, FabricSnapshot{ID: 1, NetworkID: p.NetworkID, CreatedAt: time.Now().UTC()}, 1, 0); err != nil {
		t.Fatal(err)
	}
	if err := s.db.Model(&models.User{}).Where("uuid = ?", p.Owner).Update("access_role", access.Viewer).Error; err != nil {
		t.Fatal(err)
	}
	n, err := s.ClaimNotice(ctx, "fixture")
	if err != nil || n.ID == 0 || n.State != "cancelled" {
		t.Fatal("delivery allowed after demotion", err)
	}
	if err := s.db.Model(&models.User{}).Where("uuid = ?", p.Owner).Update("access_role", access.Owner).Error; err != nil {
		t.Fatal(err)
	}
	if next, err := s.ClaimNotice(ctx, "fixture"); err != nil || next.ID != 0 {
		t.Fatal("cancelled delivery repeated", err)
	}
}

func TestNoticeRecoveryPreview(t *testing.T) {
	s, p := patrolFixture(t)
	now := time.Now().UTC()
	items := []AlertNotice{
		{NetworkID: p.NetworkID, Snapshot: 1, State: "pending", CreatedAt: now.Add(-15 * time.Minute)},
		{NetworkID: p.NetworkID, Snapshot: 2, State: "sending", UpdatedAt: now.Add(-2 * time.Minute)},
	}
	for i, want := range []string{"expired", "unknown"} {
		if items[i].pendingClosure(now) != "" || items[i].pendingClosure(now.Add(time.Second)) != want {
			t.Fatal("unexpected timeout boundary", want)
		}
		items[i].CreatedAt = now.Add(-time.Hour)
		items[i].UpdatedAt = now.Add(-time.Hour)
		if err := s.db.Create(&items[i]).Error; err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PIEROPS_FABRIC_PAUSED", "true")
	for i := 0; i < 2; i++ {
		_, rows, err := s.Notices(p.NetworkID)
		if err != nil || len(rows) != 2 || rows[0].State != "sending" || rows[0].PendingClosure != "unknown" ||
			rows[1].State != "pending" || rows[1].PendingClosure != "expired" {
			t.Fatal("unexpected paused preview", rows, err)
		}
	}
	t.Setenv("PIEROPS_FABRIC_PAUSED", "false")
	if claim, err := s.ClaimNotice(context.Background(), "fixture"); err != nil || claim.ID != 0 {
		t.Fatal("unexpected claim after resume", claim, err)
	}
	_, rows, err := s.Notices(p.NetworkID)
	if err != nil || len(rows) != 2 || rows[0].State != "unknown" || rows[1].State != "expired" ||
		rows[0].PendingClosure != "" || rows[1].PendingClosure != "" {
		t.Fatal("unexpected final notice state", rows, err)
	}
}
