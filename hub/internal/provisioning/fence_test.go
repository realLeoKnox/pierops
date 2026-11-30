//go:build unix

package provisioning

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/komari-monitor/komari/database/models"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	"gorm.io/gorm"
)

func fullFenceDB(t *testing.T, db *gorm.DB) {
	t.Helper()
	sql, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sql.SetMaxOpenConns(1)
	sql.SetMaxIdleConns(1)
	if err := db.Exec("PRAGMA synchronous=FULL").Error; err != nil {
		t.Fatal(err)
	}
}
func fenceFixture(t *testing.T) (*Store, *Store, FenceOptions, string) {
	t.Helper()
	base, db, path, _ := storeFixture(t)
	fullFenceDB(t, db)
	directory := t.TempDir()
	if err := os.Chmod(directory, 0700); err != nil {
		t.Fatal(err)
	}
	options := FenceOptions{Directory: directory, InstanceID: "test-configuration-instance"}
	store, err := InitializeFencedStore(db, base.signer, base.clock, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.CloseFence)
	return store, base, options, path
}

func TestFencePublicationReceiptRetryAndReopen(t *testing.T) {
	s, base, options, path := fenceFixture(t)
	ctx := context.Background()
	first, err := s.Publish(ctx, configTestNode, "owner-test", "fence-publish-one", configAt(0))
	if err != nil {
		t.Fatal(err)
	}
	if s.fence.ledger.Committed.Sequence != 1 || s.fence.ledger.Pending != nil {
		t.Fatal("publication not externally committed")
	}
	before, _ := os.ReadFile(filepath.Join(options.Directory, "fence.json"))
	if retry, err := s.Publish(ctx, configTestNode, "owner-test", "fence-publish-one", configAt(0)); err != nil || retry != first {
		t.Fatal(retry, err)
	}
	after, _ := os.ReadFile(filepath.Join(options.Directory, "fence.json"))
	if !bytes.Equal(before, after) {
		t.Fatal("idempotent publication moved fence")
	}
	receipt, err := s.Acknowledge(ctx, configTestNode, ackSerial, ackFingerprint, publicationAck(first))
	if err != nil {
		t.Fatal(err)
	}
	if s.fence.ledger.Committed.Sequence != 2 {
		t.Fatal("receipt did not move independent fence")
	}
	if current, err := s.Current(ctx, configTestNode); err != nil || current != first {
		t.Fatal(current, err)
	}
	if batch, err := s.Sync(ctx, configTestNode, 0); err != nil || batch.HeadRevision != 1 {
		t.Fatal(batch, err)
	}
	if _, err := OpenFencedStore(base.db, base.signer, base.clock, options); err == nil {
		t.Fatal("second process acquired same ledger")
	}
	s.CloseFence()
	db := openConfigDB(t, path)
	fullFenceDB(t, db)
	reopened, err := OpenFencedStore(db, base.signer, base.clock, options)
	if err != nil {
		t.Fatal("reopen", err)
	}
	defer reopened.CloseFence()
	status, err := reopened.Receipt(ctx, configTestNode)
	if err != nil || status.Receipt == nil || *status.Receipt != receipt {
		t.Fatal(status, err)
	}
}

func TestFenceUnfencedStoreCannotBypassActivation(t *testing.T) {
	s, base, _, _ := fenceFixture(t)
	ctx := context.Background()
	first, err := s.Publish(ctx, configTestNode, "owner-test", "fence-bypass-one", configAt(0))
	if err != nil {
		t.Fatal(err)
	}
	for _, call := range []func() error{
		func() error { _, e := base.Current(ctx, configTestNode); return e },
		func() error { _, e := base.Sync(ctx, configTestNode, 0); return e },
		func() error { _, e := base.Receipt(ctx, configTestNode); return e },
		func() error {
			_, e := base.Acknowledge(ctx, configTestNode, ackSerial, ackFingerprint, publicationAck(first))
			return e
		},
		func() error {
			_, e := base.Publish(ctx, configTestNode, "owner-test", "fence-bypass-two", configAt(1))
			return e
		},
		func() error { return base.Migrate(ctx) },
	} {
		if err := call(); !errors.Is(err, ErrFenceRequired) {
			t.Fatal("unfenced bypass", err)
		}
	}
	if current, err := s.Current(ctx, configTestNode); err != nil || current != first {
		t.Fatal("denied bypass altered protected state", current, err)
	}
}

func TestFenceDetectsWholeDatabaseRestoreAndSameSequenceTampering(t *testing.T) {
	s, base, options, _ := fenceFixture(t)
	ctx := context.Background()
	old := filepath.Join(t.TempDir(), "old.db")
	if err := base.db.Exec("VACUUM INTO ?", old).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := s.Publish(ctx, configTestNode, "owner-test", "fence-restore-one", configAt(0)); err != nil {
		t.Fatal(err)
	}
	s.CloseFence()
	restored := openConfigDB(t, old)
	fullFenceDB(t, restored)
	if _, err := OpenFencedStore(restored, base.signer, base.clock, options); !errors.Is(err, ErrFenceIntegrity) {
		t.Fatal("self-consistent old database accepted", err)
	}
	reopened, err := OpenFencedStore(base.db, base.signer, base.clock, options)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.CloseFence()
	// Retaining the latest sequence marker while deleting owned content must
	// also fail; a sequence-only guard would miss this attack.
	for _, model := range []any{&configHead{}, &configRevision{}} {
		if err := base.db.Where("1 = 1").Delete(model).Error; err != nil {
			t.Fatal(err)
		}
	}
	if _, err := reopened.Current(ctx, configTestNode); !errors.Is(err, ErrFenceIntegrity) {
		t.Fatal("state changed behind matching sequence", err)
	}
}

func TestFenceCrashRecoveryOnlyMovesForward(t *testing.T) {
	for _, point := range []string{"after_intent", "after_db_commit"} {
		t.Run(point, func(t *testing.T) {
			s, base, options, _ := fenceFixture(t)
			ctx := context.Background()
			s.fence.hook = func(step string) error {
				if step == point {
					return errors.New("injected stop")
				}
				return nil
			}
			result, err := s.Publish(ctx, configTestNode, "owner-test", "fence-crash-one", configAt(0))
			if err == nil || result != (Publication{}) {
				t.Fatal("uncertain commit exposed configuration", result, err)
			}
			if _, err := s.Current(ctx, configTestNode); !errors.Is(err, ErrFenceIntegrity) {
				t.Fatal("poisoned instance continued", err)
			}
			s.CloseFence()
			reopened, err := OpenFencedStore(base.db, base.signer, base.clock, options)
			if point == "after_intent" {
				if !errors.Is(err, ErrFenceIntegrity) {
					t.Fatal("ambiguous old DB automatically cleared pending intent", err)
				}
				var marker fenceMarker
				if err := base.db.First(&marker, 1).Error; err != nil || marker.Sequence != 0 {
					t.Fatal(marker, err)
				}
			} else {
				if err != nil {
					t.Fatal("committed DB did not recover forward", err)
				}
				defer reopened.CloseFence()
				current, err := reopened.Current(ctx, configTestNode)
				if err != nil || current.Revision != 1 {
					t.Fatal(current, err)
				}
				if reopened.fence.ledger.Pending != nil || reopened.fence.ledger.Committed.Sequence != 1 {
					t.Fatal("forward recovery did not finalize")
				}
			}
		})
	}
}

func TestFenceCommitFailureLeavesIntentAndNoSuccess(t *testing.T) {
	s, base, options, _ := fenceFixture(t)
	ctx := context.Background()
	for _, sql := range []string{
		"CREATE TABLE fence_parent (id INTEGER PRIMARY KEY)",
		"CREATE TABLE fence_child (id INTEGER REFERENCES fence_parent(id) DEFERRABLE INITIALLY DEFERRED)",
		"CREATE TRIGGER fail_fence_commit AFTER UPDATE OF sequence ON provisioning_config_fences WHEN NEW.sequence > OLD.sequence BEGIN INSERT INTO fence_child VALUES (1); END",
	} {
		if err := base.db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	if result, err := s.Publish(ctx, configTestNode, "owner-test", "fence-commit-fail", configAt(0)); err == nil || result != (Publication{}) {
		t.Fatal("failed commit exposed signed result", result, err)
	}
	for _, model := range []any{&configHead{}, &configRevision{}} {
		var count int64
		if err := base.db.Model(model).Count(&count).Error; err != nil || count != 0 {
			t.Fatal("partial failed commit", count, err)
		}
	}
	var audits int64
	if err := base.db.Model(&models.OperationAudit{}).Where("action = ?", "config.publish").Count(&audits).Error; err != nil || audits != 0 {
		t.Fatal("orphan audit", audits, err)
	}
	s.CloseFence()
	if _, err := OpenFencedStore(base.db, base.signer, base.clock, options); !errors.Is(err, ErrFenceIntegrity) {
		t.Fatal("failed commit intent discarded", err)
	}
}

func TestFenceFileFailuresBindingAndInitialization(t *testing.T) {
	for _, damage := range []string{"missing", "symlink", "corrupt", "permissions", "scope", "key"} {
		t.Run(damage, func(t *testing.T) {
			s, base, options, _ := fenceFixture(t)
			s.CloseFence()
			file := filepath.Join(options.Directory, "fence.json")
			signer := base.signer
			switch damage {
			case "missing":
				if err := os.Remove(file); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				raw, err := os.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				target := filepath.Join(t.TempDir(), "copy.json")
				os.WriteFile(target, raw, 0600)
				os.Remove(file)
				os.Symlink(target, file)
			case "corrupt":
				os.WriteFile(file, []byte(`{}`), 0600)
			case "permissions":
				os.Chmod(file, 0644)
			case "scope":
				options.InstanceID = "other-configuration-instance"
			case "key":
				key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{93}, 32))
				signer, _ = NewSigner(key)
			}
			if _, err := OpenFencedStore(base.db, signer, base.clock, options); !errors.Is(err, ErrFenceIntegrity) {
				t.Fatal("bad external fence accepted", damage, err)
			}
			if _, err := InitializeFencedStore(base.db, signer, base.clock, options); err == nil {
				t.Fatal("existing marker reinitialized")
			}
		})
	}
}

func TestFenceRefusesExistingHistoryAndWeakDurability(t *testing.T) {
	for _, mode := range []string{"history", "durability", "overlap"} {
		t.Run(mode, func(t *testing.T) {
			base, db, path, _ := storeFixture(t)
			fullFenceDB(t, db)
			dir := t.TempDir()
			os.Chmod(dir, 0700)
			if mode == "history" {
				if _, err := base.Publish(context.Background(), configTestNode, "owner-test", "fence-history", configAt(0)); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "durability" {
				if err := db.Exec("PRAGMA synchronous=NORMAL").Error; err != nil {
					t.Fatal(err)
				}
			}
			if mode == "overlap" {
				dir = filepath.Dir(path)
			}
			if _, err := InitializeFencedStore(db, base.signer, base.clock, FenceOptions{dir, "test-configuration-instance"}); err == nil {
				t.Fatal("unsafe fence initialization", mode)
			}
		})
	}
}

func TestFenceSerializesPublishersAndIgnoresUnrelatedAuditTraffic(t *testing.T) {
	s, base, _, _ := fenceFixture(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, id := range []string{"fence-race-first", "fence-race-second"} {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			_, err := s.Publish(ctx, configTestNode, "owner-test", id, configAt(0))
			results <- err
		}(id)
	}
	wg.Wait()
	close(results)
	success, conflict := 0, 0
	for err := range results {
		if err == nil {
			success++
		} else if errors.Is(err, v2.ErrConfigRevision) {
			conflict++
		} else {
			t.Fatal(err)
		}
	}
	if success != 1 || conflict != 1 {
		t.Fatal(success, conflict)
	}
	if err := base.db.Create(&models.OperationAudit{Actor: "owner-test", Action: "docker.read", Outcome: "ok"}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := s.Current(ctx, configTestNode); err != nil {
		t.Fatal("unrelated audit invalidated config state", err)
	}
	// The external file stores only digests/identity, not signed configuration.
	raw, err := os.ReadFile(filepath.Join(s.fence.disk.path, "fence.json"))
	if err != nil {
		t.Fatal(err)
	}
	var ledger fenceLedger
	if err := json.Unmarshal(raw, &ledger); err != nil || strings.Contains(string(raw), "payload") {
		t.Fatal("invalid fence material", err)
	}
}

func TestFenceFileUncertainRenameRecovery(t *testing.T) {
	for _, writeNumber := range []int{1, 2} {
		t.Run(string(rune('0'+writeNumber)), func(t *testing.T) {
			s, base, options, _ := fenceFixture(t)
			renames := 0
			s.fence.disk.hook = func(step string) error {
				if step == "after_rename" {
					renames++
					if renames == writeNumber {
						return os.ErrInvalid
					}
				}
				return nil
			}
			if result, err := s.Publish(context.Background(), configTestNode, "owner-test", "fence-io-uncertain", configAt(0)); err == nil || result != (Publication{}) {
				t.Fatal("uncertain fsync returned success", result, err)
			}
			s.CloseFence()
			reopened, err := OpenFencedStore(base.db, base.signer, base.clock, options)
			if writeNumber == 1 {
				if !errors.Is(err, ErrFenceIntegrity) {
					t.Fatal("uncertain intent silently discarded", err)
				}
			} else {
				if err != nil {
					t.Fatal("complete committed state not recovered", err)
				}
				defer reopened.CloseFence()
				if current, err := reopened.Current(context.Background(), configTestNode); err != nil || current.Revision != 1 {
					t.Fatal(current, err)
				}
			}
		})
	}
}

func TestFenceChecksExternalFileOnEveryOperation(t *testing.T) {
	for _, damage := range []string{"delete", "rewind"} {
		t.Run(damage, func(t *testing.T) {
			s, _, options, _ := fenceFixture(t)
			file := filepath.Join(options.Directory, "fence.json")
			initial, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Publish(context.Background(), configTestNode, "owner-test", "fence-live-file", configAt(0)); err != nil {
				t.Fatal(err)
			}
			if damage == "delete" {
				if err := os.Remove(file); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.WriteFile(file, initial, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := s.Current(context.Background(), configTestNode); !errors.Is(err, ErrFenceIntegrity) {
				t.Fatal("cached ledger hid external damage", err)
			}
		})
	}
}
