package dbcore

import (
	"archive/zip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/komari-monitor/komari/internal/config"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func legacyDB(t *testing.T, path string) *gorm.DB {
	t.Helper()
	t.Chdir(t.TempDir())
	if err := os.Mkdir("data", 0700); err != nil {
		t.Fatal(err)
	}
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	for _, q := range []string{"PRAGMA journal_mode=WAL", "CREATE TABLE legacy(id INTEGER PRIMARY KEY)", "INSERT INTO legacy VALUES(7)"} {
		if err := db.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func TestBeforeAnyMigration(t *testing.T) {
	for path, name := range map[string]string{"data/komari.db": "komari.db", "custom.db": "external-main.sqlite"} {
		t.Run(name, func(t *testing.T) {
			db := legacyDB(t, path)
			err := migrate(db, true, "new", func(db *gorm.DB) error {
				config.SetDb(db)
				return db.Exec("DROP TABLE legacy").Error
			})
			if err != nil {
				t.Fatal(err)
			}
			if mark, err := beforeMigration(db, true, "new"); mark || err != nil {
				t.Fatal("repeated upgrade", err)
			}
			files, err := filepath.Glob("data/backup/upgrade-*.zip")
			if err != nil || len(files) != 1 {
				t.Fatal(files, err)
			}
			z, err := zip.OpenReader(files[0])
			if err != nil {
				t.Fatal(err)
			}
			defer z.Close()
			f, err := z.Open(name)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			data, err := io.ReadAll(f)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile("before.db", data, 0600); err != nil {
				t.Fatal(err)
			}
			before, err := gorm.Open(sqlite.Open("before.db"), &gorm.Config{})
			if err != nil {
				t.Fatal(err)
			}
			conn, err := before.DB()
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			var id int
			if err := before.Raw("SELECT id FROM legacy").Row().Scan(&id); err != nil || id != 7 || before.Migrator().HasTable("configs") {
				t.Fatal("not a pre-migration WAL snapshot", err)
			}
		})
	}
}

func TestFailedUpgradeStops(t *testing.T) {
	t.Run("snapshot", func(t *testing.T) {
		db := legacyDB(t, "data/komari.db")
		if err := os.WriteFile(archiveDir, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if migrate(db, true, "new", func(*gorm.DB) error { t.Fatal("migration ran"); return nil }) == nil {
			t.Fatal("snapshot failure ignored")
		}
	})
	t.Run("migration", func(t *testing.T) {
		db := legacyDB(t, "data/komari.db")
		config.SetDb(db)
		if err := config.Set(SystemVersionKey, "old"); err != nil {
			t.Fatal(err)
		}
		if migrate(db, true, "new", func(*gorm.DB) error { return errors.New("stop") }) == nil {
			t.Fatal("migration failure ignored")
		}
		if mark, err := beforeMigration(db, true, "old"); mark || err != nil {
			t.Fatal("version changed", err)
		}
	})
}
