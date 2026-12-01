//go:build unix

package provisioning

import (
	"context"
	"crypto/ed25519"
	"errors"
	"testing"
)

func TestLiveInventoryRejectsPostStartupPurposeConflict(t *testing.T) {
	s, _, _, _ := fenceFixture(t)
	ctx := context.Background()
	key := ed25519.NewKeyFromSeed(make([]byte, 32)).Public().(ed25519.PublicKey)
	known := []ed25519.PublicKey{key}
	if e := s.SetKeyInventory(func() ([]ed25519.PublicKey, error) { return known, nil }); e != nil {
		t.Fatal(e)
	}
	if _, e := s.Publish(ctx, configTestNode, "owner-test", "inventory-before-change", configAt(0)); e != nil {
		t.Fatal(e)
	}
	seq := s.fence.ledger.Committed.Sequence
	known = []ed25519.PublicKey{s.signer.key.Public().(ed25519.PublicKey)}
	for name, call := range map[string]func() error{
		"read": func() error { _, e := s.Current(ctx, configTestNode); return e },
		"sync": func() error { _, e := s.Sync(ctx, configTestNode, 0); return e },
		"publish": func() error {
			_, e := s.Publish(ctx, configTestNode, "owner-test", "inventory-after-change", configAt(1))
			return e
		},
		"activity": func() error { _, e := s.Activity(ctx, configTestNode); return e },
	} {
		if !errors.Is(call(), ErrKeyPurpose) {
			t.Fatal("live purpose conflict admitted", name)
		}
	}
	if s.fence.ledger.Committed.Sequence != seq {
		t.Fatal("purpose rejection modified fence")
	}
	known = []ed25519.PublicKey{key}
	if _, e := s.Current(ctx, configTestNode); e != nil {
		t.Fatal("legitimate inventory repair required reset", e)
	}
	if e := s.SetKeyInventory(nil); e == nil {
		t.Fatal("inventory bypass accepted")
	}
}
