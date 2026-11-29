package provisioning

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/komari-monitor/komari/database/models"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const configTestNode = "11111111-1111-4111-8111-111111111111"

func storeFixture(t *testing.T) (*Store, *gorm.DB, string, *time.Time) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.db")
	db := openConfigDB(t, path)
	if err := db.AutoMigrate(&models.Client{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&models.Client{UUID: configTestNode}).Error; err != nil {
		t.Fatal(err)
	}
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{41}, 32))
	signer, err := NewSigner(key)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1000, 0)
	s, err := NewStore(db, signer, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s, db, path, &now
}

func openConfigDB(t *testing.T, path string) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(path+"?_busy_timeout=5000&_journal_mode=WAL&_foreign_keys=on"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	sql, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sql.SetMaxOpenConns(4)
	t.Cleanup(func() { _ = sql.Close() })
	return db
}

func configAt(base uint64) v2.ConfigProposal {
	return v2.ConfigProposal{SchemaVersion: 1, NodeUUID: configTestNode, BaseRevision: base, Revision: base + 1, IssuedAt: 900, ExpiresAt: 1100, Monitoring: v2.MonitoringConfig{ReportIntervalSeconds: 3, BasicInfoMinutes: 5}, RequestedCapabilities: []string{"file.read"}}
}

func TestStorePublicationRetryAndReopen(t *testing.T) {
	s, db, path, _ := storeFixture(t)
	ctx := context.Background()
	if _, err := s.Current(ctx, configTestNode); !errors.Is(err, ErrNoConfiguration) {
		t.Fatal(err)
	}
	first, err := s.Publish(ctx, configTestNode, "owner-test", "request-first", configAt(0))
	if err != nil {
		t.Fatal(err)
	}
	retry, err := s.Publish(ctx, configTestNode, "owner-test", "request-first", configAt(0))
	if err != nil || retry != first {
		t.Fatalf("retry: %+v %v", retry, err)
	}
	p := configAt(0)
	p.Monitoring.BasicInfoMinutes++
	if _, err := s.Publish(ctx, configTestNode, "owner-test", "request-first", p); !errors.Is(err, ErrRequestConflict) {
		t.Fatal(err)
	}
	if _, err := s.Publish(ctx, configTestNode, "other-owner", "request-first", configAt(0)); !errors.Is(err, ErrRequestConflict) {
		t.Fatal(err)
	}
	if _, err := s.Publish(ctx, configTestNode, "owner-test", "request-stale", configAt(0)); !errors.Is(err, v2.ErrConfigRevision) {
		t.Fatal(err)
	}
	second, err := s.Publish(ctx, configTestNode, "owner-test", "request-next", configAt(1))
	if err != nil {
		t.Fatal(err)
	}
	old, err := s.Publish(ctx, configTestNode, "owner-test", "request-first", configAt(0))
	if err != nil || old != first {
		t.Fatalf("historical retry: %v", err)
	}
	reopened, err := NewStore(openConfigDB(t, path), s.signer, s.clock)
	if err != nil {
		t.Fatal(err)
	}
	current, err := reopened.Current(ctx, configTestNode)
	if err != nil || current != second {
		t.Fatalf("reopen: %+v %v", current, err)
	}
	var n int64
	db.Model(&models.OperationAudit{}).Where("action = ?", "config.publish").Count(&n)
	if n != 2 {
		t.Fatalf("duplicate audit/publication: %d", n)
	}
	var audit models.OperationAudit
	db.First(&audit, first.AuditID)
	if audit.Details != auditDetails(configRevision{Revision: 1, RequestID: "request-first", EnvelopeDigest: first.Digest}) {
		t.Fatal("unexpected audit data")
	}
}

func TestStoreTransactionFailuresPublishNothing(t *testing.T) {
	for _, failure := range []string{"audit", "revision", "head", "commit"} {
		t.Run(failure, func(t *testing.T) {
			s, db, _, _ := storeFixture(t)
			var trigger string
			switch failure {
			case "audit":
				trigger = "CREATE TRIGGER reject_config BEFORE INSERT ON operation_audits BEGIN SELECT RAISE(ABORT, 'injected'); END"
			case "revision":
				trigger = "CREATE TRIGGER reject_config BEFORE INSERT ON provisioning_config_revisions BEGIN SELECT RAISE(ABORT, 'injected'); END"
			case "head":
				trigger = "CREATE TRIGGER reject_config BEFORE UPDATE ON provisioning_config_heads BEGIN SELECT RAISE(ABORT, 'injected'); END"
			case "commit":
				// All writes succeed, but a deferred constraint rejects COMMIT.
				for _, sql := range []string{
					"CREATE TABLE commit_parent (id INTEGER PRIMARY KEY)",
					"CREATE TABLE commit_child (id INTEGER REFERENCES commit_parent(id) DEFERRABLE INITIALLY DEFERRED)",
				} {
					if err := db.Exec(sql).Error; err != nil {
						t.Fatal(err)
					}
				}
				trigger = "CREATE TRIGGER reject_config AFTER INSERT ON provisioning_config_revisions BEGIN INSERT INTO commit_child VALUES (1); END"
			}
			if err := db.Exec(trigger).Error; err != nil {
				t.Fatal(err)
			}
			result, err := s.Publish(context.Background(), configTestNode, "owner-test", "request-failure", configAt(0))
			if err == nil || result != (Publication{}) {
				t.Fatal("failed transaction exposed signed result")
			}
			for _, model := range []any{&models.OperationAudit{}, &configRevision{}, &configHead{}} {
				var n int64
				if err := db.Model(model).Count(&n).Error; err != nil || n != 0 {
					t.Fatalf("partial publication %T count=%d err=%v", model, n, err)
				}
			}
		})
	}
}

func TestStoreConcurrentIdenticalRequestPublishesOnce(t *testing.T) {
	s, db, path, _ := storeFixture(t)
	other, err := NewStore(openConfigDB(t, path), s.signer, s.clock)
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	type response struct {
		publication Publication
		err         error
	}
	results := make(chan response, 2)
	for _, service := range []*Store{s, other} {
		go func(service *Store) {
			<-start
			p, err := service.Publish(context.Background(), configTestNode, "owner-test", "request-same", configAt(0))
			results <- response{p, err}
		}(service)
	}
	close(start)
	a, b := <-results, <-results
	if a.err != nil || b.err != nil || a.publication != b.publication {
		t.Fatalf("idempotence failure: %v %v", a.err, b.err)
	}
	var count int64
	db.Model(&models.OperationAudit{}).Count(&count)
	if count != 1 {
		t.Fatalf("expected single audit, got %d", count)
	}
}

func TestStoreIndependentPublishersCAS(t *testing.T) {
	s, db, path, _ := storeFixture(t)
	other, err := NewStore(openConfigDB(t, path), s.signer, s.clock)
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for i, service := range []*Store{s, other} {
		wg.Add(1)
		go func(i int, service *Store) {
			defer wg.Done()
			<-start
			_, err := service.Publish(context.Background(), configTestNode, "owner-test", []string{"request-one", "request-two"}[i], configAt(0))
			results <- err
		}(i, service)
	}
	close(start)
	wg.Wait()
	close(results)
	success, conflict := 0, 0
	for err := range results {
		if err == nil {
			success++
		} else if errors.Is(err, v2.ErrConfigRevision) {
			conflict++
		} else {
			t.Fatalf("unexpected concurrency error: %v", err)
		}
	}
	if success != 1 || conflict != 1 {
		t.Fatalf("success=%d conflict=%d", success, conflict)
	}
	for _, model := range []any{&models.OperationAudit{}, &configRevision{}} {
		var n int64
		db.Model(model).Count(&n)
		if n != 1 {
			t.Fatal("duplicate committed revision")
		}
	}
}

func TestStoreRejectsTamperingAndMissingAudit(t *testing.T) {
	for _, change := range []string{"envelope", "digest", "audit", "missing-row", "head", "zero-head", "older-head", "missing-head", "issued-at"} {
		t.Run(change, func(t *testing.T) {
			s, db, _, _ := storeFixture(t)
			ctx := context.Background()
			first, err := s.Publish(ctx, configTestNode, "owner-test", "request-one", configAt(0))
			if err != nil {
				t.Fatal(err)
			}
			switch change {
			case "envelope":
				db.Model(&configRevision{}).Where("node_uuid = ?", configTestNode).Update("envelope", "{}")
			case "digest":
				db.Model(&configRevision{}).Where("node_uuid = ?", configTestNode).Update("proposal_digest", "bad")
			case "audit":
				db.Delete(&models.OperationAudit{}, first.AuditID)
			case "missing-row":
				db.Where("node_uuid = ?", configTestNode).Delete(&configRevision{})
			case "head":
				db.Model(&configHead{}).Where("node_uuid = ?", configTestNode).Update("revision", 2)
			case "zero-head":
				db.Model(&configHead{}).Where("node_uuid = ?", configTestNode).Update("revision", 0)
			case "older-head":
				if _, err := s.Publish(ctx, configTestNode, "owner-test", "request-second", configAt(1)); err != nil {
					t.Fatal(err)
				}
				db.Model(&configHead{}).Where("node_uuid = ?", configTestNode).Update("revision", 1)
			case "missing-head":
				db.Where("node_uuid = ?", configTestNode).Delete(&configHead{})
			case "issued-at":
				db.Model(&configRevision{}).Where("node_uuid = ?", configTestNode).Update("issued_at", 901)
			}
			if got, err := s.Current(ctx, configTestNode); !errors.Is(err, ErrStoreIntegrity) || got != (Publication{}) {
				t.Fatalf("tampered read returned: %+v %v", got, err)
			}
			if got, err := s.Publish(ctx, configTestNode, "owner-test", "request-two", configAt(1)); !errors.Is(err, ErrStoreIntegrity) || got != (Publication{}) {
				t.Fatalf("tampered publish returned: %+v %v", got, err)
			}
		})
	}
}

func TestStoreRevalidatesTimeAfterAcquiringWriteLock(t *testing.T) {
	s, db, _, _ := storeFixture(t)
	calls := 0
	s.clock = func() time.Time {
		calls++
		if calls == 1 {
			return time.Unix(1000, 0)
		}
		return time.Unix(1200, 0)
	}
	if result, err := s.Publish(context.Background(), configTestNode, "owner-test", "request-delayed", configAt(0)); err == nil || result != (Publication{}) {
		t.Fatal("expired during publication accepted")
	}
	var count int64
	db.Model(&configRevision{}).Count(&count)
	if count != 0 {
		t.Fatal("expired publication left history")
	}
}

func TestStoreNodeNamespacesAndExplicitMigration(t *testing.T) {
	s, db, path, _ := storeFixture(t)
	ctx := context.Background()
	otherNode := "22222222-2222-4222-8222-222222222222"
	if err := db.Create(&models.Client{UUID: otherNode, Token: "test-only-other-node"}).Error; err != nil {
		t.Fatal(err)
	}
	first, err := s.Publish(ctx, configTestNode, "owner-test", "request-shared", configAt(0))
	if err != nil {
		t.Fatal(err)
	}
	p := configAt(0)
	p.NodeUUID = otherNode
	second, err := s.Publish(ctx, otherNode, "owner-test", "request-shared", p)
	if err != nil {
		t.Fatal(err)
	}
	if first.NodeUUID == second.NodeUUID || first.Digest == second.Digest || first.AuditID == second.AuditID {
		t.Fatal("node namespaces mixed")
	}
	got, err := s.Current(ctx, otherNode)
	if err != nil || got != second {
		t.Fatal("cross-node read mismatch", err)
	}
	fresh := openConfigDB(t, path+"-fresh")
	if _, err := NewStore(fresh, s.signer, nil); err != nil {
		t.Fatal(err)
	}
	if fresh.Migrator().HasTable(&configHead{}) {
		t.Fatal("constructor implicitly migrated")
	}
	if _, err := NewStore(fresh, nil, nil); err == nil {
		t.Fatal("store without signer accepted")
	}
}

func TestStoreExpiryMissingNodeAndCancelledContext(t *testing.T) {
	s, db, _, now := storeFixture(t)
	ctx := context.Background()
	unknown := "22222222-2222-4222-8222-222222222222"
	p := configAt(0)
	p.NodeUUID = unknown
	if _, err := s.Publish(ctx, unknown, "owner-test", "request-missing", p); !errors.Is(err, ErrNodeNotFound) {
		t.Fatal(err)
	}
	var count int64
	db.Model(&configHead{}).Count(&count)
	if count != 0 {
		t.Fatal("missing node left a head")
	}
	if _, err := s.Publish(ctx, configTestNode, "owner-test", "request-first", configAt(0)); err != nil {
		t.Fatal(err)
	}
	*now = time.Unix(1200, 0)
	if got, err := s.Current(ctx, configTestNode); err == nil || got != (Publication{}) {
		t.Fatal("expired configuration returned")
	}
	p = configAt(1)
	p.IssuedAt = 1190
	p.ExpiresAt = 1300
	if _, err := s.Publish(ctx, configTestNode, "owner-test", "request-next", p); err != nil {
		t.Fatal("expired old revision blocked fresh config:", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if got, err := s.Publish(cancelled, configTestNode, "owner-test", "request-cancel", p); err == nil || got != (Publication{}) {
		t.Fatal("cancelled request accepted")
	}
	if _, err := s.Publish(ctx, configTestNode, "bad actor\n", "request-invalid", p); !errors.Is(err, ErrInvalidPublish) {
		t.Fatal(err)
	}
}
