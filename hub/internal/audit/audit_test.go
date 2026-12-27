package audit

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/komari-monitor/komari/database/models"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func openAuditTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&models.OperationAudit{}, &models.TerminalRecording{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return db
}

func TestSearchEventsFiltersAndPagination(t *testing.T) {
	db := openAuditTestDB(t)
	base := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	rows := []models.OperationAudit{
		{Actor: "owner-1", Action: "docker.read", ClientUUID: "node-a", Outcome: "ok", Reason: "op=containers duration_ms=12", Time: base},
		{Actor: "viewer-1", Action: "docker.read", ClientUUID: "node-a", Outcome: "denied", Reason: "permission_denied", Time: base.Add(time.Minute)},
		{Actor: "operator-1", Action: "command.exec", ClientUUID: "node-b", Outcome: "allowed", Reason: "authorized", Time: base.Add(2 * time.Minute)},
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}

	res, err := SearchEvents(db, AuditQuery{ClientUUID: "node-a", Action: "docker.read"})
	if err != nil || res.Total != 2 || len(res.Items) != 2 {
		t.Fatalf("expected 2 docker.read rows on node-a, got err=%v res=%+v", err, res)
	}

	from := base.Add(30 * time.Second)
	res, err = SearchEvents(db, AuditQuery{Outcome: "denied", From: &from, Query: "permission"})
	if err != nil || res.Total != 1 || res.Items[0].Actor != "viewer-1" {
		t.Fatalf("unexpected filtered result: err=%v res=%+v", err, res)
	}

	res, err = SearchEvents(db, AuditQuery{Limit: 1, Offset: 1})
	if err != nil || res.Total != 3 || len(res.Items) != 1 {
		t.Fatalf("unexpected paginated result: err=%v res=%+v", err, res)
	}
}

func TestTerminalRecordingLifecycleAndTruncation(t *testing.T) {
	db := openAuditTestDB(t)
	dir := t.TempDir()

	rec, err := StartRecordingWithOptions(db, dir, 32, "sess-1", "owner-1", "node-a")
	if err != nil {
		t.Fatalf("StartRecording failed: %v", err)
	}
	rec.RecordResize(120, 40)
	rec.RecordOutput([]byte("hello world\n"))
	rec.RecordOutput([]byte("012345678901234567890123456789"))
	rec.RecordOutput([]byte("ignored-after-limit"))
	if err := rec.Close("completed"); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	listed, err := ListRecordings(db, RecordingQuery{ClientUUID: "node-a"})
	if err != nil || listed.Total != 1 || !listed.Items[0].Truncated || listed.Items[0].Bytes != 32 {
		t.Fatalf("unexpected listing: err=%v listed=%+v", err, listed)
	}

	detail, err := LoadRecordingFromDir(db, dir, rec.ID())
	if err != nil {
		t.Fatalf("LoadRecording failed: %v", err)
	}
	if len(detail.Events) != 3 || detail.Events[0].Type != "r" || detail.Events[1].Data != "hello world\n" {
		t.Fatalf("unexpected events: %+v", detail.Events)
	}
	info, err := os.Stat(filepath.Join(dir, detail.Recording.FileName))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("expected 0600 recording file, err=%v mode=%v", err, info.Mode().Perm())
	}

	// Reject corrupted/traversal filename in DB.
	db.Model(&models.TerminalRecording{}).Where("id = ?", rec.ID()).Update("file_name", "../evil.jsonl")
	if _, err := LoadRecordingFromDir(db, dir, rec.ID()); err == nil {
		t.Fatal("path traversal recording filename accepted")
	}
}

func TestPruneRecordingsRemovesOldAndKeepsRecent(t *testing.T) {
	db := openAuditTestDB(t)
	dir := t.TempDir()

	oldRec, err := StartRecordingWithOptions(db, dir, 1024, "sess-old", "owner-1", "node-a")
	if err != nil {
		t.Fatal(err)
	}
	oldRec.RecordOutput([]byte("old-output\n"))
	if err := oldRec.Close("completed"); err != nil {
		t.Fatal(err)
	}
	db.Model(&models.TerminalRecording{}).Where("id = ?", oldRec.ID()).Update("started_at", time.Now().UTC().Add(-45*24*time.Hour))

	recentRec, err := StartRecordingWithOptions(db, dir, 1024, "sess-new", "owner-1", "node-a")
	if err != nil {
		t.Fatal(err)
	}
	recentRec.RecordOutput([]byte("recent-output\n"))
	if err := recentRec.Close("completed"); err != nil {
		t.Fatal(err)
	}

	res, err := PruneRecordings(db, dir, time.Now().UTC().Add(-30*24*time.Hour))
	if err != nil {
		t.Fatalf("PruneRecordings failed: %v", err)
	}
	if res.DeletedRows != 1 || res.DeletedFiles != 1 || res.FreedBytes <= 0 {
		t.Fatalf("unexpected prune result: %+v", res)
	}
	listed, err := ListRecordings(db, RecordingQuery{})
	if err != nil || listed.Total != 1 || listed.Items[0].ID != recentRec.ID() {
		t.Fatalf("expected only recent recording to remain, got err=%v listed=%+v", err, listed)
	}
}

func TestRecordingIOFailureCannotComplete(t *testing.T) {
	for _, phase := range []string{"output", "resize", "sync", "metadata"} {
		t.Run(phase, func(t *testing.T) {
			db := openAuditTestDB(t)
			r, err := StartRecordingWithOptions(db, t.TempDir(), 128, "session", "actor", "node")
			if err != nil {
				t.Fatal(err)
			}
			if err := r.RecordOutput([]byte("ok")); err != nil {
				t.Fatal(err)
			}
			if phase == "metadata" {
				if err := db.Where("id = ?", r.ID()).Delete(&models.TerminalRecording{}).Error; err != nil {
					t.Fatal(err)
				}
			} else if err := r.file.Close(); err != nil {
				t.Fatal(err)
			}
			switch phase {
			case "output":
				if r.RecordOutput([]byte("lost")) == nil || r.RecordResize(80, 24) == nil {
					t.Fatal("lost write error")
				}
			case "resize":
				if r.RecordResize(80, 24) == nil || r.RecordOutput([]byte("lost")) == nil {
					t.Fatal("lost resize error")
				}
			}
			if r.Close("completed") == nil {
				t.Fatal("failure hidden")
			}
			if phase == "metadata" {
				return
			}
			var row models.TerminalRecording
			if err := db.Where("id = ?", r.ID()).First(&row).Error; err != nil {
				t.Fatal(err)
			}
			if row.Status != "failed" || row.Bytes != 2 || row.EndedAt == nil {
				t.Fatalf("unexpected status=%s bytes=%d", row.Status, row.Bytes)
			}
		})
	}
}
