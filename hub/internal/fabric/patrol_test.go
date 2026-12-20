package fabric

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/internal/access"
	v2 "github.com/komari-monitor/komari/protocol/v2"
)

func patrolNetwork(t *testing.T) (*Store, uint) {
	t.Helper()
	t.Setenv("PIEROPS_FABRIC_PAUSED", "false")
	s := testStore(t)
	if err := s.db.AutoMigrate(&models.User{}, &models.OperationAudit{}); err != nil {
		t.Fatal(err)
	}
	if err := s.db.Create(&models.User{UUID: "owner-a", Username: "owner-a", AccessRole: access.Owner}).Error; err != nil {
		t.Fatal(err)
	}
	n, err := s.CreateNetwork("scheduled", "10.66.0.0/24", "pf0", 51820)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AllocateNodeIP(n.ID, "node-a", ""); err != nil {
		t.Fatal(err)
	}
	return s, n.ID
}

func patrolFixture(t *testing.T) (*Store, PatrolPlan) {
	t.Helper()
	ctx := context.Background()
	s, id := patrolNetwork(t)
	if _, err := s.AllocateNodeIP(id, "node-core", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConfigureMember(id, "node-core", RoleHub, "203.0.113.1:51820", 51820); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordNodePublicKey(id, "node-core", fixtureWGPub(2)); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordNodePublicKey(id, "node-a", fixtureWGPub(1)); err != nil {
		t.Fatal(err)
	}
	n, err := s.GetNetwork(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ConfigurePatrol(ctx, n.ID, 0, n.Revision, "owner-a", true, 15, 2); err != nil {
		t.Fatal(err)
	}
	if err := s.ConfigurePatrol(ctx, n.ID, 0, n.Revision, "owner-a", false, 0, 0); !errors.Is(err, ErrRevisionConflict) {
		t.Fatal("stale stop accepted", err)
	}
	p, err := s.ClaimPatrol(ctx)
	if err != nil || p.Running == 0 {
		t.Fatal("claim", err)
	}
	if other, err := s.ClaimPatrol(ctx); err != nil || other.Running != 0 {
		t.Fatal("duplicate claim", err)
	}
	return s, p
}

func TestPatrolRevocationAndAtomicSnapshot(t *testing.T) {
	for _, mode := range []string{"disable", "demote", "revision", "success"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			s, p := patrolFixture(t)
			if !s.PatrolAllowed(ctx, p, "node-a", "pf0") || s.PatrolAllowed(ctx, p, "node-b", "pf0") || s.PatrolAllowed(ctx, p, "node-a", "pf1") {
				t.Fatal("incorrect scope")
			}
			switch mode {
			case "disable":
				if err := s.ConfigurePatrol(ctx, p.NetworkID, p.Version, p.Revision, p.Owner, false, 0, 0); err != nil {
					t.Fatal(err)
				}
			case "demote":
				if err := s.db.Model(&models.User{}).Where("uuid = ?", p.Owner).Update("access_role", access.Viewer).Error; err != nil {
					t.Fatal(err)
				}
			case "revision":
				if _, err := s.AllocateNodeIP(p.NetworkID, "node-b", ""); err != nil {
					t.Fatal(err)
				}
			}
			if mode != "success" && s.PatrolAllowed(ctx, p, "node-a", "pf0") {
				t.Fatal("revoked grant still usable")
			}
			obs := SnapshotObservation{ManagedInspection: v2.ManagedInspection{Interface: "pf0", Fingerprint: v2.WireGuardFingerprint(fixtureWGPub(1)), ObservedAt: time.Now().UTC(), CommittedRevision: p.Revision}, PeerIssues: map[string]int{"missing": 1}}
			earliest := time.Now().Add(15 * time.Minute).Unix()
			err := s.SavePatrol(ctx, p, map[string]SnapshotObservation{"node-a": obs})
			latest := time.Now().Add(15 * time.Minute).Unix()
			if (mode == "success") != (err == nil) {
				t.Fatal("unexpected save result", err)
			}
			rows, err := s.ListSnapshots(p.NetworkID)
			if err != nil {
				t.Fatal(err)
			}
			alerts, err := s.Alerts(p.NetworkID)
			if err != nil {
				t.Fatal(err)
			}
			if mode != "success" {
				if len(rows) != 0 || len(alerts) != 0 {
					t.Fatal("revoked run left snapshot or alerts")
				}
				return
			}
			next, runs, err := s.PatrolStatus(p.NetworkID)
			if err != nil || len(rows) != 1 || len(alerts) != 1 || len(runs) != 1 || runs[0].Snapshot != rows[0].ID || next.Remaining != 1 || next.Running != 0 || next.Next <= time.Now().Unix() {
				t.Fatal("inconsistent successful run", err)
			}
			if runs[0].Finished == nil || next.Next < earliest || next.Next > latest ||
				next.Next < runs[0].Finished.Add(15*time.Minute).Unix() {
				t.Fatal("second round must be scheduled 15 minutes after completion", next, runs[0])
			}
			if early, err := s.ClaimPatrol(ctx); err != nil || early.Running != 0 {
				t.Fatal("second round claimed before its scheduled time", early, err)
			}
		})
	}
}

func TestPatrolRecoveryDoesNotDispatchExpiredWork(t *testing.T) {
	for _, waiting := range []bool{false, true} {
		ctx := context.Background()
		s, p := patrolFixture(t)
		want := "interrupted"
		if waiting {
			want = "expired"
			if err := s.ConfigurePatrol(ctx, p.NetworkID, p.Version, p.Revision, p.Owner, false, 0, 0); err != nil {
				t.Fatal(err)
			}
			if err := s.ConfigurePatrol(ctx, p.NetworkID, p.Version+1, p.Revision, p.Owner, true, 15, 1); err != nil {
				t.Fatal(err)
			}
			if err := s.db.Model(&PatrolPlan{}).Where("network_id = ?", p.NetworkID).Update("next_unix", time.Now().Add(-time.Hour).Unix()).Error; err != nil {
				t.Fatal(err)
			}
		} else {
			if err := s.db.Model(&PatrolPlan{}).Where("network_id = ?", p.NetworkID).Update("lease_unix", time.Now().Add(-time.Minute).Unix()).Error; err != nil {
				t.Fatal(err)
			}
		}
		restarted, err := NewStore(s.db)
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("PIEROPS_FABRIC_PAUSED", "true")
		now := time.Now().UTC()
		held, history, err := restarted.PatrolStatus(p.NetworkID)
		if err != nil || held.PendingClosure(now) != want {
			t.Fatal("unexpected pending closure", want, held, err)
		}
		summary, err := restarted.Overview(ctx, now)
		if err != nil || len(summary) != 1 || summary[0].PendingClosure != want {
			t.Fatal("unexpected overview", want, summary, err)
		}
		again, after, err := restarted.PatrolStatus(p.NetworkID)
		if err != nil || again != held || len(after) != len(history) ||
			(held.Running != 0 && (len(after) == 0 || after[0].Outcome != "running")) {
			t.Fatal("read changed restored patrol", again, after, err)
		}
		t.Setenv("PIEROPS_FABRIC_PAUSED", "false")
		for i := 0; i < 2; i++ {
			claim, err := restarted.ClaimPatrol(ctx)
			if err != nil || claim.Running != 0 {
				t.Fatal("replayed patrol", want, err)
			}
		}
		next, runs, err := restarted.PatrolStatus(p.NetworkID)
		if err != nil || next.Running != 0 || next.Remaining != 0 || next.Next != 0 || next.Until != 0 || len(runs) == 0 || runs[0].Outcome != want || runs[0].Finished == nil || runs[0].Snapshot != 0 {
			t.Fatal("unexpected recovery state", want, next, runs, err)
		}
		if restarted.PatrolAllowed(ctx, p, "node-a", "pf0") {
			t.Fatal("old claim still authorized")
		}
	}
}

func TestPatrolAdmissionRequiresReadyStar(t *testing.T) {
	ctx := context.Background()
	s, id := patrolNetwork(t)
	reject := func() {
		t.Helper()
		net, err := s.GetNetwork(id)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.ConfigurePatrol(ctx, id, 0, net.Revision, "owner-a", true, 15, 1); !errors.Is(err, ErrInspectionUnavailable) {
			t.Fatal("unready topology accepted", err)
		}
		p, runs, err := s.PatrolStatus(id)
		if err != nil || p.Version != 0 || p.Remaining != 0 || len(runs) != 0 {
			t.Fatal("rejection mutated plan", p, runs, err)
		}
		var audits int64
		if err := s.db.Model(&models.OperationAudit{}).Where("action = ? AND outcome = ?", "network.patrol.configure", "success").Count(&audits).Error; err != nil || audits != 0 {
			t.Fatal("unexpected successful grant audit", audits, err)
		}
	}
	reject()
	if _, err := s.AllocateNodeIP(id, "node-core", ""); err != nil {
		t.Fatal(err)
	}
	reject()
	if _, err := s.ConfigureMember(id, "node-core", RoleHub, "203.0.113.1:51820", 51820); err != nil {
		t.Fatal(err)
	}
	reject()
}

func TestPatrolRevocationAfterTopologyLoss(t *testing.T) {
	s, p := patrolFixture(t)
	if err := s.ReleaseNodeIPReviewed(p.NetworkID, "node-a", p.Revision, p.Owner); err != nil {
		t.Fatal(err)
	}
	if err := s.ConfigurePatrol(context.Background(), p.NetworkID, p.Version, p.Revision, p.Owner, false, 0, 0); err != nil {
		t.Fatal(err)
	}
	next, runs, err := s.PatrolStatus(p.NetworkID)
	if err != nil || next.Remaining != 0 || next.Running != 0 || len(runs) != 1 || runs[0].Outcome != "cancelled" {
		t.Fatal("invalid topology prevented revocation", next, runs, err)
	}
}
