package dbcore

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/komari-monitor/komari/internal/restorecheck"
)

const pending = "data/backup.zip"
const archiveDir = "data/backup"
const interrupted = "data/backup/.restore-in-progress"

// Only replace entries from the validated export. In particular ownership of
// the ticket key, machine state, and recordings never passes to the ZIP.
func restorePendingBackup() error {
	if _, err := os.Lstat(interrupted); !os.IsNotExist(err) {
		return fmt.Errorf("interrupted restore: reconcile the pre-restore snapshot offline")
	}
	info, err := os.Lstat(pending)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("invalid restore input")
	}
	target, err := filepath.Abs(resolveDatabaseFile())
	if err != nil {
		return err
	}
	standard, err := filepath.Abs("data/komari.db")
	if err != nil || target != standard {
		return fmt.Errorf("web restore requires default database path")
	}
	if err := ensureArchiveDir(); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(archiveDir, ".stage-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := restorecheck.Stage(pending, stage); err != nil {
		return fmt.Errorf("stage restore: %w", err)
	}
	files, err := os.ReadDir(stage)
	if err != nil {
		return err
	}
	var names []string
	for _, f := range files {
		if f.Name() == "komari-backup-markup" {
			continue
		}
		names = append(names, f.Name())
		if f.Name() == "komari.db" || f.Name() == "metrics.db" {
			for _, suffix := range []string{"-wal", "-shm", "-journal"} {
				names = append(names, f.Name()+suffix)
			}
		}
	}
	snapshot, err := takeSnapshot("pre-restore")
	if err != nil {
		return fmt.Errorf("archive before restore: %w", err)
	}
	return replaceManaged(stage, names, snapshot, os.Rename)
}

// Roll back ordinary I/O failures. A crash or a failed rollback leaves the
// marker in place so the next process refuses to use potentially mixed data.
func replaceManaged(stage string, names []string, snapshot string, rename func(string, string) error) error {
	old := filepath.Join(stage, ".previous")
	if err := os.Mkdir(old, 0700); err != nil {
		return err
	}
	guard, err := os.OpenFile(interrupted, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = guard.WriteString(snapshot + "\n")
	if err == nil {
		err = guard.Sync()
	}
	if err = errors.Join(err, guard.Close()); err != nil {
		return err
	}
	type move struct{ src, dst string }
	var changes []move
	moveIfPresent := func(src, dst string) error {
		if _, err := os.Lstat(src); os.IsNotExist(err) {
			return nil
		} else if err != nil {
			return err
		}
		if err := rename(src, dst); err != nil {
			return err
		}
		changes = append(changes, move{src, dst})
		return nil
	}
	rollback := func(cause error) error {
		for i := len(changes) - 1; i >= 0; i-- {
			m := changes[i]
			if err := rename(m.dst, m.src); err != nil {
				return errors.Join(cause, fmt.Errorf("rollback failed; recover from %s: %w", snapshot, err))
			}
		}
		return errors.Join(cause, os.Remove(interrupted))
	}
	for _, name := range names {
		live := filepath.Join("data", name)
		if err := moveIfPresent(live, filepath.Join(old, name)); err != nil {
			return rollback(err)
		}
		if err := moveIfPresent(filepath.Join(stage, name), live); err != nil {
			return rollback(err)
		}
	}
	if err := os.Remove(pending); err != nil {
		return rollback(err)
	}
	return os.Remove(interrupted)
}
