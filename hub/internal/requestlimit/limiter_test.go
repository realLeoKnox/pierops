package requestlimit

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestAdmissionIsAtomicBoundedExpiresAndDoesNotRefillOnClockRollback(t *testing.T) {
	now := time.Now()
	l := New(1, 4, 2, time.Minute)
	var accepted atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if l.Allow("same", 1, now) {
				accepted.Add(1)
			}
		}()
	}
	wg.Wait()
	if accepted.Load() != 4 {
		t.Fatal("concurrent admission exceeded budget", accepted.Load())
	}
	if l.Allow("same", 1, now.Add(-time.Hour)) {
		t.Fatal("rollback refilled budget")
	}
	if !l.Allow("second", 1, now) || l.Allow("third", 1, now) {
		t.Fatal("unbounded bucket allocation")
	}
	if !l.Allow("third", 1, now.Add(2*time.Minute)) {
		t.Fatal("idle buckets never expired")
	}
	if l.Allow("large", 5, now.Add(2*time.Minute)) {
		t.Fatal("oversized cost accepted")
	}
}
