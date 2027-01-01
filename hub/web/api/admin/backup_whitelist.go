package admin

import (
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
)

// backupWhitelist 定义需要备份的 ./data/ 下文件/目录（相对路径）。
// 目录项会递归包含其下所有文件。新增需持久化数据时在此追加。
//
// 注意：komari.db 不在白名单中——database 通过 DownloadBackup 中的
// SQLite VACUUM INTO 或 copyFile 单独备份，确保一致性快照。
var backupWhitelist = []string{
	"favicon.ico",
	"font.ttf",
	"theme/",
	"plugin/",
	"plguin-data/",
	"metrics.db",
}

// copyWhitelistedFiles 将白名单中存在的文件/目录复制到临时目录。
// 不存在的项静默跳过，确保白名单扩展的向前兼容。
func copyWhitelistedFiles(tempDir string) error {
	return copyWhitelistedFilesFrom(filepath.Join(".", "data"), tempDir)
}

func copyWhitelistedFilesFrom(dataDir, tempDir string) error {
	for _, relPath := range backupWhitelist {
		src := filepath.Join(dataDir, relPath)
		info, err := os.Lstat(src)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return fmt.Errorf("stat whitelist entry %s: %v", relPath, err)
		}
		if info.Mode()&os.ModeSymlink != 0 || (!info.IsDir() && !info.Mode().IsRegular()) {
			continue
		}
		if relPath == "metrics.db" {
			if info.IsDir() {
				return fmt.Errorf("expected SQLite metrics file")
			}
			if err := snapshotMetrics(src, filepath.Join(tempDir, relPath)); err != nil {
				return fmt.Errorf("snapshot metrics: %w", err)
			}
			continue
		}
		if info.IsDir() {
			if err := copyDir(src, filepath.Join(tempDir, relPath)); err != nil {
				return fmt.Errorf("copy whitelist dir %s: %v", relPath, err)
			}
		} else {
			if err := copyFile(src, filepath.Join(tempDir, relPath)); err != nil {
				return fmt.Errorf("copy whitelist file %s: %v", relPath, err)
			}
		}
	}
	return nil
}

// copyDir 递归复制目录到目标路径。
func copyDir(srcDir, dstDir string) error {
	return filepath.Walk(srcDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || (!info.IsDir() && !info.Mode().IsRegular()) {
			return nil
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		dst := filepath.Join(dstDir, rel)
		if info.IsDir() {
			return os.MkdirAll(dst, 0755)
		}
		return copyFile(path, dst)
	})
}

// Copying just the main file loses committed rows still in the WAL.
func snapshotMetrics(src, dst string) error {
	path, err := filepath.Abs(src)
	if err != nil {
		return err
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: "mode=ro&_busy_timeout=5000"}
	db, err := sql.Open("sqlite3", u.String())
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.Exec("VACUUM INTO ?", dst)
	return err
}
