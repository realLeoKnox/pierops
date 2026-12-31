package terminal

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPreparationBindingExpiryAndAtomicConsumption(t *testing.T) {
	store := preparationStore{entries: make(map[string]pending)}
	b := browserBinding{user: "alice", node: "n"}
	expired, _ := store.issue(b, time.Now().Add(-prepareTTL))
	if store.consume(expired, b) {
		t.Fatal("accepted expired reference")
	}
	id, ok := store.issue(b, time.Now())
	if !ok || id == "" {
		t.Fatal("missing reference")
	}
	for _, other := range []browserBinding{{user: "bob", node: "n"}, {user: "alice", node: "m"}, {user: "alice", node: "n", session: [32]byte{1}}} {
		if store.consume(id, other) {
			t.Fatal("binding mismatch accepted")
		}
	}
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			if store.consume(id, b) {
				wins.Add(1)
			}
		})
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("successful claims: %d", wins.Load())
	}
	for range 16 {
		if _, ok := store.issue(b, time.Now()); !ok {
			t.Fatal("unexpected refusal")
		}
	}
	if _, ok := store.issue(b, time.Now()); ok {
		t.Fatal("per-user cap ignored")
	}
	if _, ok := store.issue(b, time.Now().Add(prepareTTL)); !ok {
		t.Fatal("expired reservations not reclaimed")
	}
}
