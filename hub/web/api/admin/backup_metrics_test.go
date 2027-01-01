package admin

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestExportIncludesWALMetrics(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	db, err := sql.Open("sqlite3", filepath.Join(src, "metrics.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{"PRAGMA journal_mode=WAL", "CREATE TABLE samples(id INTEGER)", "INSERT INTO samples VALUES(42)"} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := copyWhitelistedFilesFrom(src, dst); err != nil {
		t.Fatal(err)
	}
	out, err := sql.Open("sqlite3", filepath.Join(dst, "metrics.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	var id int
	if err := out.QueryRow("SELECT id FROM samples").Scan(&id); err != nil || id != 42 {
		t.Fatal("missing committed sample", err)
	}
}
