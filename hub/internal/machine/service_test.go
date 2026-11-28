package machine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/komari-monitor/komari/database/models"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func testDB(t *testing.T, path string) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	sql, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sql.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sql.Close() })
	if err = db.AutoMigrate(&models.Client{}); err != nil {
		t.Fatal(err)
	}
	return db
}
func TestAuthenticationFenceSurvivesSQLiteRestoreAndRestart(t *testing.T) {
	dir := t.TempDir()
	db := testDB(t, filepath.Join(dir, "live.db"))
	ctx := context.Background()
	if err := db.Create(&models.Client{UUID: "node-a", Token: "test-only-legacy"}).Error; err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(dir, "identity")
	svc, err := New(db, nil, state)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	if !svc.AllowLegacy(ctx, "node-a") {
		t.Fatal("legacy monitoring unavailable before migration")
	}
	snapshot := filepath.Join(dir, "old.db")
	if err = db.Exec("VACUUM INTO ?", snapshot).Error; err != nil {
		t.Fatal(err)
	}
	if err = svc.SetMode(ctx, "node-a", ModeSuspended, "owner", "freeze", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if svc.AllowLegacy(ctx, "node-a") {
		t.Fatal("frozen node retained legacy authentication")
	}
	restored := testDB(t, snapshot)
	other, err := New(restored, nil, state)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if other.AllowLegacy(ctx, "node-a") {
		t.Fatal("SQLite snapshot revived old token")
	}
	if _, err = other.Mode(ctx, "node-a"); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("old DB divergence not visible: %v", err)
	}
	if err = other.ReconcileMode(ctx, "node-a", "owner", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	mode, err := other.Mode(ctx, "node-a")
	if err != nil || mode.Mode != ModeSuspended {
		t.Fatal("reconcile weakened restrictive state")
	}
	if err = other.SetMode(ctx, "node-a", ModeRevoked, "owner", "permanent", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if err = other.SetMode(ctx, "node-a", ModeSuspended, "owner", "undo", time.Now().UTC()); !errors.Is(err, ErrDenied) {
		t.Fatalf("permanent revocation reversed: %v", err)
	}
}
func TestInterruptedModeCommitFailsClosed(t *testing.T) {
	dir := t.TempDir()
	db := testDB(t, filepath.Join(dir, "live.db"))
	ctx := context.Background()
	if err := db.Create(&models.Client{UUID: "node-a", Token: "test-only-legacy"}).Error; err != nil {
		t.Fatal(err)
	}
	svc, err := New(db, nil, filepath.Join(dir, "identity"))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	if err = db.Migrator().DropTable(&Audit{}); err != nil {
		t.Fatal(err)
	}
	if err = svc.SetMode(ctx, "node-a", ModeSuspended, "owner", "injected-DB-failure", time.Now().UTC()); err == nil {
		t.Fatal("injected transaction failure not reached")
	}
	var count int64
	db.Model(&NodeMode{}).Where("node_uuid = ?", "node-a").Count(&count)
	if count != 0 {
		t.Fatal("failed transaction did not roll back")
	}
	if svc.AllowLegacy(ctx, "node-a") {
		t.Fatal("DB failure resurrected legacy authentication despite restrictive fence")
	}
}
func TestFenceLossAndSymlinkFailClosed(t *testing.T) {
	dir := t.TempDir()
	db := testDB(t, filepath.Join(dir, "db"))
	state := filepath.Join(dir, "identity")
	svc, err := New(db, nil, state)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(filepath.Join(state, "auth-fence.json")); err != nil {
		t.Fatal(err)
	}
	if svc.AllowLegacy(context.Background(), "node-a") {
		t.Fatal("missing fence accepted")
	}
	svc.Close()
	if reopened, err := New(db, nil, state); err == nil {
		reopened.Close()
		t.Fatal("missing fence reinitialized after restart")
	}
	alias := filepath.Join(dir, "alias")
	if err = os.Symlink(state, alias); err != nil {
		t.Fatal(err)
	}
	if linked, err := New(db, nil, alias); err == nil {
		linked.Close()
		t.Fatal("state symlink accepted")
	}
}

func TestRuntimeLeasePreventsTwoHubsSharingAuthenticationState(t *testing.T) {
	dir := t.TempDir()
	db := testDB(t, filepath.Join(dir, "db"))
	state := filepath.Join(dir, "identity")
	first, err := New(db, nil, state)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := New(db, nil, state)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if err = first.AcquireRuntimeLease(); err != nil {
		t.Fatal(err)
	}
	if err = second.AcquireRuntimeLease(); err == nil {
		t.Fatal("two Hub runtimes acquired same identity state")
	}
	if err = first.Close(); err != nil {
		t.Fatal(err)
	}
	if err = second.AcquireRuntimeLease(); err != nil {
		t.Fatal("runtime lease was not released")
	}
}
