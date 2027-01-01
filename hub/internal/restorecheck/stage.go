// Package restorecheck validates the standard web export, never a full volume snapshot.
package restorecheck

import (
	"archive/zip"
	"context"
	"database/sql"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

const MaxBytes int64 = 4 << 30

// Stage requires an empty, private directory owned by the caller.
func Stage(zipPath, dstDir string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()

	if err := os.MkdirAll(dstDir, 0700); err != nil {
		return err
	}
	absDst, _ := filepath.Abs(dstDir)

	if len(zr.File) == 0 || len(zr.File) > 100000 {
		return fmt.Errorf("invalid restore entry count")
	}
	remaining := uint64(MaxBytes)
	for _, f := range zr.File {
		if f.UncompressedSize64 > remaining {
			return fmt.Errorf("restore exceeds size limit")
		}
		remaining -= f.UncompressedSize64
		if !f.Mode().IsRegular() && !f.FileInfo().IsDir() {
			return fmt.Errorf("unsupported restore entry")
		}

		// 构造目标路径并做路径遍历保护
		name := strings.TrimSuffix(f.Name, "/")
		if !fs.ValidPath(name) || strings.ContainsAny(name, "\\:") || name == "." {
			return fmt.Errorf("invalid restore path")
		}
		root, _, nested := strings.Cut(name, "/")
		switch root {
		case "komari.db", "metrics.db", "favicon.ico", "font.ttf", "komari-backup-markup":
			if nested || f.FileInfo().IsDir() {
				return fmt.Errorf("expected regular restore file")
			}
		case "theme", "plugin", "plguin-data":
			if !nested && !f.FileInfo().IsDir() {
				return fmt.Errorf("expected restore directory")
			}
		default:
			return fmt.Errorf("unsupported restore entry")
		}
		cleanName := filepath.FromSlash(name)
		targetPath := filepath.Join(absDst, cleanName)
		if !strings.HasPrefix(targetPath, absDst+string(os.PathSeparator)) && targetPath != absDst {
			return fmt.Errorf("illegal file path in zip: %s", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(targetPath, 0700); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(targetPath), 0700); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(targetPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			rc.Close()
			return err
		}
		if _, err := io.Copy(out, rc); err != nil {
			out.Close()
			rc.Close()
			return err
		}
		if err := out.Close(); err != nil {
			rc.Close()
			return err
		}
		rc.Close()
	}
	if _, err := os.Stat(filepath.Join(dstDir, "komari-backup-markup")); err != nil {
		return fmt.Errorf("missing backup marker")
	}
	if err := checkDB(filepath.Join(dstDir, "komari.db"), true); err != nil {
		return err
	}
	metrics := filepath.Join(dstDir, "metrics.db")
	if _, err := os.Stat(metrics); err == nil {
		return checkDB(metrics, false)
	} else if !os.IsNotExist(err) {
		return err
	}
	return nil
}

// Check a standalone SQLite snapshot without creating journals or running migrations.
func checkDB(path string, main bool) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 100 {
		return fmt.Errorf("missing or incomplete database")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(abs), RawQuery: "mode=ro&immutable=1"}
	db, err := sql.Open("sqlite3", u.String())
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if _, err = db.ExecContext(ctx, "PRAGMA trusted_schema=OFF"); err != nil {
		return err
	}
	var result string
	if err = db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result); err != nil || result != "ok" {
		return fmt.Errorf("invalid SQLite backup")
	}
	if !main {
		return nil
	}
	for table, cols := range map[string][]string{
		"users":   {"uuid", "username", "passwd"},
		"clients": {"uuid", "token"},
		"configs": {"key", "value"},
	} {
		var total int
		if err = db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE type='table' AND name=? AND sql NOT LIKE 'CREATE VIRTUAL%'", table).Scan(&total); err != nil || total != 1 {
			return fmt.Errorf("missing Hub table %s", table)
		}
		for _, col := range cols {
			if err = db.QueryRowContext(ctx, "SELECT count(*) FROM pragma_table_info(?) WHERE name=?", table, col).Scan(&total); err != nil || total != 1 {
				return fmt.Errorf("incompatible Hub table %s", table)
			}
		}
	}
	return nil
}
