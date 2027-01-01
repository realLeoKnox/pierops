package backup

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestArchive(t *testing.T, entries map[string]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "backup.zip")
	file, err := os.Create(path)
	if err != nil {
		t.Fatalf("create archive: %v", err)
	}
	writer := zip.NewWriter(file)
	for name, content := range entries {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		if _, err := entry.Write([]byte(content)); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close archive writer: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close archive file: %v", err)
	}
	return path
}

func TestValidateArchiveAcceptsLegacyRootLayout(t *testing.T) {
	archive := writeTestArchive(t, map[string]string{
		"komari.db":            fixtureDB(t, true),
		"theme/config.json":    "{}",
		"komari-backup-markup": "backup marker",
	})
	if err := ValidateArchive(archive); err != nil {
		t.Fatalf("ValidateArchive rejected legacy root layout: %v", err)
	}
}

func TestValidateArchiveRequiresMarkup(t *testing.T) {
	archive := writeTestArchive(t, map[string]string{"komari.db": fixtureDB(t, true)})
	if err := ValidateArchive(archive); err == nil {
		t.Fatal("ValidateArchive accepted archive without markup")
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

func TestInvalidUploadPreservesPending(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("data", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("data/backup.zip", []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, content := range []string{"", strings.Repeat("garbage", 200), fixtureDB(t, false), fixtureDB(t, true)[:512]} {
		path := writeTestArchive(t, map[string]string{"komari.db": content, "komari-backup-markup": "marker"})
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if SaveUploadedBackup(bytes.NewReader(b), "fixture.zip") == nil {
			t.Fatal("invalid upload published")
		}
		if old, err := os.ReadFile("data/backup.zip"); err != nil || string(old) != "keep" {
			t.Fatal("lost pending archive")
		}
	}
}
