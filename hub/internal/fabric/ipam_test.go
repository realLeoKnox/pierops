package fabric

import (
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "fabric.db")), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	conn, _ := db.DB()
	t.Cleanup(func() { _ = conn.Close() })
	s, err := NewStore(db)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestNetworkValidationAndOverlapRejection(t *testing.T) {
	s := testStore(t)

	for _, badCIDR := range []string{"0.0.0.0/0", "127.0.0.0/24", "8.8.8.0/24", "10.66.0.0/8", "10.66.0.0/31", "fd00::/64"} {
		if _, err := s.CreateNetwork("bad", badCIDR, "pf0", 51820); err == nil {
			t.Fatalf("expected invalid CIDR %q rejected", badCIDR)
		}
	}
	for _, badIface := range []string{"wg0", "eth0", "pf", "pf100", "pf0;rm"} {
		if _, err := s.CreateNetwork("bad", "10.66.0.0/24", badIface, 51820); err == nil {
			t.Fatalf("expected invalid interface %q rejected", badIface)
		}
	}
	for _, badTable := range []int{254, 255, 100, 51799, 51900} {
		if _, err := s.CreateNetwork("bad", "10.66.0.0/24", "pf0", badTable); err == nil {
			t.Fatalf("expected invalid route table %d rejected", badTable)
		}
	}

	net1, err := s.CreateNetwork("edge-mesh", "10.66.0.0/24", "pf0", 51820)
	if err != nil {
		t.Fatalf("CreateNetwork failed: %v", err)
	}
	if net1.Revision != 1 || net1.CIDR != "10.66.0.0/24" {
		t.Fatalf("unexpected network: %+v", net1)
	}

	// Overlapping subnet must be rejected.
	if _, err := s.CreateNetwork("overlap", "10.66.0.128/25", "pf1", 51821); !errors.Is(err, ErrCIDROverlap) {
		t.Fatalf("expected ErrCIDROverlap, got %v", err)
	}
	// Non-overlapping subnet with distinct interface & route table succeeds.
	if _, err := s.CreateNetwork("core-mesh", "10.66.1.0/24", "pf1", 51821); err != nil {
		t.Fatalf("expected non-overlapping network to succeed, got %v", err)
	}
}

func TestConcurrentIPAllocationNoCollisions(t *testing.T) {
	s := testStore(t)
	netItem, err := s.CreateNetwork("stress", "10.66.10.0/24", "pf0", 51820)
	if err != nil {
		t.Fatal(err)
	}

	const workers = 25
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		seenIPs = make(map[string]string, workers)
		errs    []error
	)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		nodeID := fmt.Sprintf("node-%02d", i)
		go func(id string) {
			defer wg.Done()
			alloc, allocErr := s.AllocateNodeIP(netItem.ID, id, "")
			mu.Lock()
			defer mu.Unlock()
			if allocErr != nil {
				errs = append(errs, allocErr)
				return
			}
			if prev, dup := seenIPs[alloc.Address]; dup {
				errs = append(errs, fmt.Errorf("duplicate IP %s assigned to %s and %s", alloc.Address, prev, id))
				return
			}
			seenIPs[alloc.Address] = id
		}(nodeID)
	}
	wg.Wait()

	if len(errs) > 0 {
		t.Fatalf("concurrent allocation errors: %v", errs)
	}
	if len(seenIPs) != workers {
		t.Fatalf("expected %d unique IPs, got %d", workers, len(seenIPs))
	}

	// Idempotent re-allocation returns same IP.
	first, err := s.AllocateNodeIP(netItem.ID, "node-00", "")
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.AllocateNodeIP(netItem.ID, "node-00", "")
	if err != nil || again.Address != first.Address {
		t.Fatalf("expected idempotent IP %s, got %+v (%v)", first.Address, again, err)
	}
}

func TestPoolExhaustionAndRevisionCAS(t *testing.T) {
	s := testStore(t)
	// /29 has 6 usable host addresses (.1 .. .6).
	netItem, err := s.CreateNetwork("tiny", "10.66.20.0/29", "pf2", 51822)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 6; i++ {
		if _, err := s.AllocateNodeIP(netItem.ID, fmt.Sprintf("n-%d", i), ""); err != nil {
			t.Fatalf("allocation %d failed: %v", i, err)
		}
	}
	if _, err := s.AllocateNodeIP(netItem.ID, "n-7", ""); !errors.Is(err, ErrPoolExhausted) {
		t.Fatalf("expected ErrPoolExhausted, got %v", err)
	}

	cur, err := s.GetNetwork(netItem.ID)
	if err != nil {
		t.Fatal(err)
	}
	nextRev, err := s.BumpRevision(netItem.ID, cur.Revision)
	if err != nil || nextRev != cur.Revision+1 {
		t.Fatalf("BumpRevision failed: next=%d err=%v", nextRev, err)
	}
	// Stale revision must be rejected.
	if _, err := s.BumpRevision(netItem.ID, cur.Revision); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("expected ErrRevisionConflict for stale revision, got %v", err)
	}
}
