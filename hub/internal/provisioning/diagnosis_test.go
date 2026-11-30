//go:build unix

package provisioning

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestFenceDiagnosisNeverFinalizesOrRewinds(t *testing.T) {
	for _, point := range []string{"ready", "after_intent", "after_db_commit"} {
		t.Run(point, func(t *testing.T) {
			s, base, options, _ := fenceFixture(t)
			if point != "ready" {
				s.fence.hook = func(step string) error {
					if step == point {
						return errors.New("injected")
					}
					return nil
				}
				if _, err := s.Publish(context.Background(), configTestNode, "owner-test", "diagnosis-publish", configAt(0)); err == nil {
					t.Fatal("fault not injected")
				}
			}
			s.CloseFence()
			before, err := os.ReadFile(filepath.Join(options.Directory, "fence.json"))
			if err != nil {
				t.Fatal(err)
			}
			diagnosis, err := InspectFence(context.Background(), base.db, base.signer, options)
			want := map[string]string{"ready": "ready", "after_intent": "blocked_pending_old_database", "after_db_commit": "forward_recovery_available"}[point]
			if err != nil || diagnosis.State != want || diagnosis.DatabaseSequence == nil || diagnosis.CommittedSequence == nil {
				t.Fatal(diagnosis, err)
			}
			after, err := os.ReadFile(filepath.Join(options.Directory, "fence.json"))
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("diagnosis changed fence")
			}
			if point == "after_db_commit" {
				recovered, err := OpenFencedStore(base.db, base.signer, base.clock, options)
				if err != nil {
					t.Fatal(err)
				}
				recovered.CloseFence()
				ready, err := InspectFence(context.Background(), base.db, base.signer, options)
				if err != nil || ready.State != "ready" {
					t.Fatal(ready, err)
				}
			}
		})
	}
}

func TestFenceDiagnosisDoesNotCreateMissingLockOrBypassBusyOwner(t *testing.T) {
	s, base, options, _ := fenceFixture(t)
	if _, err := InspectFence(context.Background(), base.db, base.signer, options); err == nil {
		t.Fatal("diagnosis bypassed active owner")
	}
	s.CloseFence()
	lock := filepath.Join(options.Directory, ".fence.lock")
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if report, err := InspectFence(context.Background(), base.db, base.signer, options); err == nil || report.State != "unavailable" {
		t.Fatal(report, err)
	}
	if _, err := os.Lstat(lock); !os.IsNotExist(err) {
		t.Fatal("read-only check created lock")
	}
}
