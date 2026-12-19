package fabric

import (
	"context"
	"errors"
	"testing"
	"time"

	"gorm.io/gorm"
)

func TestRestorePauseBlocksDispatchButAllowsRevocation(t *testing.T) {
	ctx := context.Background()
	s, p := patrolFixture(t)
	if err := s.ConfigureNotices(ctx, p.NetworkID, 0, p.Owner, "fixture", true); err != nil {
		t.Fatal(err)
	}
	enqueue := func(id uint) {
		t.Helper()
		if err := s.db.Transaction(func(tx *gorm.DB) error {
			return queueNotice(tx, FabricSnapshot{ID: id, NetworkID: p.NetworkID, CreatedAt: time.Now().UTC()}, 1, 0)
		}); err != nil {
			t.Fatal(err)
		}
	}
	enqueue(1)
	for _, value := range []string{"true", "1", "", "invalid"} {
		t.Setenv("PIEROPS_FABRIC_PAUSED", value)
		if !BackgroundPaused() || s.PatrolAllowed(ctx, p, "node-a", "pf0") {
			t.Fatal("background guard not enforced")
		}
		if n, err := s.ClaimNotice(ctx, "fixture"); err != nil || n.ID != 0 {
			t.Fatal("claimed while paused", err)
		}
	}
	enqueue(2)
	policy, rows, err := s.Notices(p.NetworkID)
	if err != nil || len(rows) != 1 || rows[0].State != "pending" {
		t.Fatal("queue changed while paused", err)
	}
	if err := s.ConfigureNotices(ctx, p.NetworkID, policy.Version, p.Owner, "", false); err != nil {
		t.Fatal(err)
	}
	if err := s.ConfigurePatrol(ctx, p.NetworkID, p.Version, p.Revision, p.Owner, false, 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := s.ConfigureNotices(ctx, p.NetworkID, policy.Version+1, p.Owner, "fixture", true); !errors.Is(err, ErrBackgroundPaused) {
		t.Fatal("notice activation", err)
	}
	if err := s.ConfigurePatrol(ctx, p.NetworkID, p.Version+1, p.Revision, p.Owner, true, 15, 1); !errors.Is(err, ErrBackgroundPaused) {
		t.Fatal("patrol activation", err)
	}
	t.Setenv("PIEROPS_FABRIC_PAUSED", "0")
	if BackgroundPaused() {
		t.Fatal("expected explicit unpause")
	}
	if n, err := s.ClaimNotice(ctx, "fixture"); err != nil || n.ID != 0 {
		t.Fatal("cancelled notice replayed", err)
	}
}
