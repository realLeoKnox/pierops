package dbcore

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/komari-monitor/komari/internal/config"
	"gorm.io/gorm"
)

func ensureArchiveDir() error {
	if err := os.MkdirAll(archiveDir, 0700); err != nil {
		return err
	}
	parent, err := os.Lstat(archiveDir)
	if err != nil || !parent.IsDir() {
		return fmt.Errorf("invalid backup directory")
	}
	return nil
}

func takeSnapshot(kind string, external ...string) (string, error) {
	if err := ensureArchiveDir(); err != nil {
		return "", err
	}
	dst := filepath.Join(archiveDir, kind+"-"+time.Now().UTC().Format("20060102-150405.000000000")+".zip")
	err := zipDirectoryExcluding("data", dst, map[string]struct{}{pending: {}, archiveDir: {}}, external...)
	return dst, err
}

// Never call config.SetDb to read the old marker: it migrates configs.
// A missing marker or legacy schema also requires a snapshot.
func beforeMigration(db *gorm.DB, existing bool, version string) (bool, error) {
	if version == "" {
		return false, nil
	}
	if !existing {
		var count int
		if err := db.Raw("SELECT count(*) FROM sqlite_schema").Row().Scan(&count); err != nil {
			return false, err
		}
		if count == 0 {
			return true, nil
		}
	}
	var columns int
	if err := db.Raw("SELECT count(*) FROM pragma_table_info('configs') WHERE name IN ('key','value')").Row().Scan(&columns); err != nil {
		return false, err
	}
	if columns == 2 {
		var raw string
		if err := db.Raw("SELECT COALESCE((SELECT value FROM configs WHERE key=? LIMIT 1),'')", SystemVersionKey).Row().Scan(&raw); err != nil {
			return false, err
		}
		var old string
		if json.Unmarshal([]byte(raw), &old) == nil && old == version {
			return false, nil
		}
	}
	var busy, frames, written int
	if err := db.Raw("PRAGMA wal_checkpoint(TRUNCATE)").Row().Scan(&busy, &frames, &written); err != nil {
		return false, err
	}
	if busy != 0 {
		return false, fmt.Errorf("database busy before upgrade snapshot")
	}
	var file string
	if err := db.Raw("SELECT file FROM pragma_database_list WHERE name='main'").Row().Scan(&file); err != nil {
		return false, err
	}
	var external []string
	if file != "" {
		root, err := filepath.Abs("data")
		if err != nil {
			return false, err
		}
		rel, err := filepath.Rel(root, file)
		if err != nil || !filepath.IsLocal(rel) || strings.HasPrefix(rel, "backup"+string(filepath.Separator)) {
			if _, err := os.Lstat("data/external-main.sqlite"); !os.IsNotExist(err) {
				return false, fmt.Errorf("ambiguous external backup path")
			}
			external = []string{file}
		}
	}
	if _, err := takeSnapshot("upgrade", external...); err != nil {
		return false, fmt.Errorf("snapshot before migrations: %w", err)
	}
	return true, nil
}

func migrate(db *gorm.DB, existing bool, version string, run func(*gorm.DB) error) error {
	mark, err := beforeMigration(db, existing, version)
	if err != nil {
		return err
	}
	if err := run(db); err != nil {
		return err
	}
	if mark {
		return config.Set(SystemVersionKey, version)
	}
	return nil
}
