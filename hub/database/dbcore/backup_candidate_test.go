package dbcore

import (
	"archive/zip"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func seedBackup(t *testing.T, files map[string]string) {
	t.Helper()
	t.Chdir(t.TempDir())
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Mkdir("data", 0700))
	must(os.WriteFile("data/komari.db", []byte("original"), 0600))
	f, err := os.Create("data/backup.zip")
	must(err)
	zw := zip.NewWriter(f)
	files["komari-backup-markup"] = "marker"
	for name, content := range files {
		w, err := zw.Create(name)
		must(err)
		_, err = w.Write([]byte(content))
		must(err)
	}
	must(zw.Close())
	must(f.Close())
}

func TestRestoreStagesBeforeClearingData(t *testing.T) {
	for _, bad := range []string{"../outside", "backup/existing.zip", "backup.zip", "komari.db/sub", "pierops-identity/state", "terminal-recordings/file", "pierops-ticket-ed25519.key", "komari.db-wal"} {
		t.Run(bad, func(t *testing.T) {
			seedBackup(t, map[string]string{"komari.db": fixtureDB(t, true), bad: "blocked"})
			if restorePendingBackup() == nil {
				t.Fatal("accepted unsafe archive")
			}
			assertPreserved(t)
		})
	}
	t.Run("missing database", func(t *testing.T) {
		seedBackup(t, map[string]string{"favicon.ico": "only"})
		if restorePendingBackup() == nil {
			t.Fatal("removed database without a replacement")
		}
		assertPreserved(t)
	})
	t.Run("unarchivable current data", func(t *testing.T) {
		seedBackup(t, map[string]string{"komari.db": fixtureDB(t, true)})
		if err := os.Symlink("komari.db", "data/link"); err != nil {
			t.Fatal(err)
		}
		if restorePendingBackup() == nil {
			t.Fatal("followed link")
		}
		assertPreserved(t)
		a, err := os.ReadDir("data/backup")
		if err != nil || len(a) != 0 {
			t.Fatal("partial archive or staging data retained")
		}
	})
}
func assertPreserved(t *testing.T) {
	t.Helper()
	data, err := os.ReadFile("data/komari.db")
	if err != nil || string(data) != "original" {
		t.Fatal("existing database changed")
	}
	if _, err := os.Stat("data/backup.zip"); err != nil {
		t.Fatal("restore input removed")
	}
}

func TestPrivateSnapshotAndRestore(t *testing.T) {
	seedBackup(t, map[string]string{"komari.db": fixtureDB(t, true), "komari-backup-markup": "marker", "theme/item": "content"})
	if err := restorePendingBackup(); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob("data/backup/pre-restore-*.zip")
	if err != nil || len(files) != 1 {
		t.Fatal("snapshot missing")
	}
	for _, file := range []string{files[0], "data/komari.db", "data/theme/item"} {
		if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("expected private file: %s", file)
		}
	}
	if err := zipDirectoryExcluding("data", files[0], nil); err == nil {
		t.Fatal("overwrote existing snapshot")
	}
	zr, err := zip.OpenReader(files[0])
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	if len(zr.File) != 1 || zr.File[0].Name != "komari.db" {
		t.Fatal("unexpected snapshot scope")
	}
	if data, err := os.ReadFile("data/komari.db"); err != nil || string(data) != fixtureDB(t, true) {
		t.Fatal("missing replacement")
	}
	for _, p := range []string{"data/backup.zip", "data/komari-backup-markup"} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatal("stale restore input")
		}
	}
}

func fixtureDB(t *testing.T, hub bool) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fixture.db")
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	schema := "CREATE TABLE unrelated(id INTEGER PRIMARY KEY)"
	if hub {
		schema = "CREATE TABLE users(uuid TEXT PRIMARY KEY,username TEXT,passwd TEXT); CREATE TABLE clients(uuid TEXT PRIMARY KEY,token TEXT); CREATE TABLE configs(key TEXT PRIMARY KEY,value TEXT)"
	}
	if _, err = db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRestorePreservesIndependentState(t *testing.T) {
	seedBackup(t, map[string]string{"komari.db": fixtureDB(t, true)})
	paths := []string{"pierops-ticket-ed25519.key", "pierops-identity/ledger", "terminal-recordings/session", "metrics.db", "metrics.db-wal"}
	sidecars := []string{"komari.db-wal", "komari.db-shm", "komari.db-journal"}
	for _, name := range append(paths, sidecars...) {
		p := filepath.Join("data", name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := restorePendingBackup(); err != nil {
		t.Fatal(err)
	}
	for _, name := range paths {
		if b, err := os.ReadFile(filepath.Join("data", name)); err != nil || string(b) != name {
			t.Fatal(name)
		}
	}
	for _, name := range sidecars {
		if _, err := os.Stat(filepath.Join("data", name)); !os.IsNotExist(err) {
			t.Fatal(name)
		}
	}
}

func TestStartupRevalidatesDB(t *testing.T) {
	for _, content := range []string{"", strings.Repeat("garbage", 200), fixtureDB(t, false), fixtureDB(t, true)[:512]} {
		seedBackup(t, map[string]string{"komari.db": content})
		if restorePendingBackup() == nil {
			t.Fatal("invalid database installed")
		}
		assertPreserved(t)
	}
}

func TestRestoreRollbackAndInterruption(t *testing.T) {
	seedBackup(t, map[string]string{"komari.db": fixtureDB(t, true)})
	if err := ensureArchiveDir(); err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(archiveDir, "stage")
	if err := os.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(stage, "komari.db")
	if err := os.WriteFile(src, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	err := replaceManaged(stage, []string{"komari.db"}, "snapshot", func(a, b string) error {
		if a == src {
			return os.ErrPermission
		}
		return os.Rename(a, b)
	})
	if err == nil {
		t.Fatal("ignored rename failure")
	}
	assertPreserved(t)
	if err := os.WriteFile(interrupted, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if restorePendingBackup() == nil {
		t.Fatal("resumed interrupted restore")
	}
	assertPreserved(t)
}
