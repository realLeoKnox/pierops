package provisioning

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	v2 "github.com/komari-monitor/komari/protocol/v2"
)

func TestSyncSnapshotIncludesExpiredHistoryAndAnchor(t *testing.T) {
	s, db, _, now := storeFixture(t)
	ctx := context.Background()
	for i := uint64(0); i < 3; i++ {
		p := configAt(i)
		p.IssuedAt = now.Unix()
		p.ExpiresAt = now.Add(time.Minute).Unix()
		if _, err := s.Publish(ctx, configTestNode, "owner-test", fmt.Sprintf("sync-request-%d", i), p); err != nil {
			t.Fatal(err)
		}
		if i < 2 {
			*now = now.Add(2 * time.Minute)
		}
	}
	batch, err := s.Sync(ctx, configTestNode, 0)
	if err != nil || len(batch.Configs) != 3 || batch.HeadRevision != 3 {
		t.Fatalf("history: %+v %v", batch, err)
	}
	batch, err = s.Sync(ctx, configTestNode, 2)
	if err != nil || len(batch.Configs) != 2 {
		t.Fatal("anchor missing", err)
	}
	batch, err = s.Sync(ctx, configTestNode, 3)
	if err != nil || len(batch.Configs) != 1 {
		t.Fatal("equal head failed", err)
	}
	if _, err := s.Sync(ctx, configTestNode, 4); !errors.Is(err, v2.ErrConfigRevision) {
		t.Fatal("rollback not rejected", err)
	}
	if _, err := s.Sync(ctx, "22222222-2222-4222-8222-222222222222", 0); !errors.Is(err, ErrNoConfiguration) {
		t.Fatal("cross node history", err)
	}
	// Intermediate integrity remains mandatory even though it is never applied.
	if err := db.Model(&configRevision{}).Where("node_uuid = ? AND revision = ?", configTestNode, 2).Update("envelope_digest", "tampered").Error; err != nil {
		t.Fatal(err)
	}
	if batch, err := s.Sync(ctx, configTestNode, 0); !errors.Is(err, ErrStoreIntegrity) || batch.HeadRevision != 0 {
		t.Fatal("partial history escaped", err)
	}
}

func TestSyncBoundsAndExpiredHead(t *testing.T) {
	s, _, _, now := storeFixture(t)
	ctx := context.Background()
	for i := uint64(0); i <= v2.MaxConfigSyncRevisions; i++ {
		if _, err := s.Publish(ctx, configTestNode, "owner-test", fmt.Sprintf("sync-limit-%d", i), configAt(i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Sync(ctx, configTestNode, 0); !errors.Is(err, v2.ErrConfigRevision) {
		t.Fatal("history limit bypass", err)
	}
	if batch, err := s.Sync(ctx, configTestNode, 1); err != nil || len(batch.Configs) != v2.MaxConfigSyncRevisions+1 {
		t.Fatal("bounded recovery failed", err)
	}
	*now = time.Unix(1200, 0)
	if _, err := s.Sync(ctx, configTestNode, 1); err == nil {
		t.Fatal("expired head returned")
	}
}
