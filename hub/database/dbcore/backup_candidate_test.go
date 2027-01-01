package dbcore

import (
	"archive/zip"
	"os"
	"path/filepath"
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
	for _, bad := range []string{"../outside", "backup/existing.zip", "backup.zip", "komari.db/sub"} {
		t.Run(bad, func(t *testing.T) {
			seedBackup(t, map[string]string{"komari.db": "replacement", bad: "blocked"})
			if restorePendingBackup() == nil {
				t.Fatal("accepted unsafe archive")
			}
			assertPreserved(t)
		})
	}
	t.Run("missing database", func(t *testing.T) {
		seedBackup(t, map[string]string{"unrelated": "only"})
		if restorePendingBackup() == nil {
			t.Fatal("removed database without a replacement")
		}
		assertPreserved(t)
	})
	t.Run("unarchivable current data", func(t *testing.T) {
		seedBackup(t, map[string]string{"komari.db": "replacement"})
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
	seedBackup(t, map[string]string{"komari.db": "replacement", "komari-backup-markup": "marker", "nested/item": "content"})
	if err := restorePendingBackup(); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob("data/backup/pre-restore-*.zip")
	if err != nil || len(files) != 1 {
		t.Fatal("snapshot missing")
	}
	for _, file := range []string{files[0], "data/komari.db", "data/nested/item"} {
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
	if data, err := os.ReadFile("data/komari.db"); err != nil || string(data) != "replacement" {
		t.Fatal("missing replacement")
	}
	for _, p := range []string{"data/backup.zip", "data/komari-backup-markup"} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatal("stale restore input")
		}
	}
}
