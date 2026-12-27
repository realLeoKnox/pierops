package audit

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/komari-monitor/komari/database/models"
	"gorm.io/gorm"
)

const (
	DefaultRecordingDir = "./data/terminal-recordings"
	RecordingDirEnv     = "PIEROPS_RECORDING_DIR"
	MaxRecordingBytes   = 4 * 1024 * 1024
)

var validRecordingFile = regexp.MustCompile(`^[A-Za-z0-9._-]+\.jsonl$`)

// RecordingEvent is one line of a terminal session JSONL recording.
// Only output ("o") and resize ("r") events are captured; raw keyboard input
// is intentionally excluded to avoid recording hidden password prompts.
type RecordingEvent struct {
	OffsetMs int64  `json:"t"`
	Type     string `json:"e"`
	Data     string `json:"d,omitempty"`
	Cols     int    `json:"cols,omitempty"`
	Rows     int    `json:"rows,omitempty"`
}

type RecordingDetail struct {
	Recording models.TerminalRecording `json:"recording"`
	Events    []RecordingEvent         `json:"events"`
}

type RecordingQuery struct {
	Actor      string
	ClientUUID string
	Limit      int
	Offset     int
}

type RecordingListResult struct {
	Items  []models.TerminalRecording `json:"items"`
	Total  int64                      `json:"total"`
	Limit  int                        `json:"limit"`
	Offset int                        `json:"offset"`
}

type Recorder struct {
	mu        sync.Mutex
	db        *gorm.DB
	id        string
	startedAt time.Time
	file      *os.File
	maxBytes  int64
	written   int64
	truncated bool
	closed    bool
	writeErr  error
}

func RecordingDir() string {
	if dir := strings.TrimSpace(os.Getenv(RecordingDirEnv)); dir != "" {
		return dir
	}
	return DefaultRecordingDir
}

func StartRecording(db *gorm.DB, sessionID, actor, clientUUID string) (*Recorder, error) {
	return StartRecordingWithOptions(db, RecordingDir(), MaxRecordingBytes, sessionID, actor, clientUUID)
}

func StartRecordingWithOptions(db *gorm.DB, dir string, maxBytes int64, sessionID, actor, clientUUID string) (*Recorder, error) {
	if db == nil {
		return nil, errors.New("database unavailable")
	}
	if maxBytes <= 0 {
		maxBytes = MaxRecordingBytes
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, err
	}
	id := "rec-" + hex.EncodeToString(raw[:])
	fileName := id + ".jsonl"
	fullPath := filepath.Join(dir, fileName)

	f, err := os.OpenFile(fullPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	meta := models.TerminalRecording{
		ID:         id,
		SessionID:  sessionID,
		Actor:      actor,
		ClientUUID: clientUUID,
		StartedAt:  now,
		Status:     "recording",
		FileName:   fileName,
	}
	if err := db.Create(&meta).Error; err != nil {
		_ = f.Close()
		_ = os.Remove(fullPath)
		return nil, err
	}
	return &Recorder{
		db:        db,
		id:        id,
		startedAt: now,
		file:      f,
		maxBytes:  maxBytes,
	}, nil
}

func (r *Recorder) ID() string {
	if r == nil {
		return ""
	}
	return r.id
}

func (r *Recorder) RecordOutput(data []byte) error {
	if r == nil {
		return os.ErrClosed
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.file == nil {
		return os.ErrClosed
	}
	if r.writeErr != nil || r.truncated || len(data) == 0 {
		return r.writeErr
	}
	if remaining := r.maxBytes - r.written; int64(len(data)) > remaining {
		r.truncated = true
		if remaining <= 0 {
			return nil
		}
		data = data[:remaining]
	}
	if err := r.writeEventLocked(RecordingEvent{
		OffsetMs: time.Since(r.startedAt).Milliseconds(), Type: "o", Data: sanitizeUTF8(data),
	}); err != nil {
		return err
	}
	r.written += int64(len(data))
	return nil
}

func (r *Recorder) RecordResize(cols, rows int) error {
	if r == nil {
		return os.ErrClosed
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.file == nil {
		return os.ErrClosed
	}
	if r.writeErr != nil || r.truncated || cols <= 0 || rows <= 0 {
		return r.writeErr
	}
	return r.writeEventLocked(RecordingEvent{
		OffsetMs: time.Since(r.startedAt).Milliseconds(), Type: "r", Cols: cols, Rows: rows,
	})
}

func (r *Recorder) writeEventLocked(ev RecordingEvent) error {
	line, err := json.Marshal(ev)
	if err == nil {
		_, err = r.file.Write(append(line, '\n'))
	}
	r.writeErr = err
	return err
}

func (r *Recorder) Close(status string) error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	f := r.file
	r.file = nil
	recordErr := r.writeErr
	written := r.written
	truncated := r.truncated
	started := r.startedAt
	id := r.id
	db := r.db
	r.mu.Unlock()

	if f != nil {
		recordErr = errors.Join(recordErr, f.Sync(), f.Close())
	}
	if recordErr != nil {
		status = "failed"
	} else if status == "" {
		status = "completed"
	}
	ended := time.Now().UTC()
	result := db.Model(&models.TerminalRecording{}).Where("id = ?", id).Updates(map[string]any{
		"ended_at":    &ended,
		"duration_ms": ended.Sub(started).Milliseconds(),
		"bytes":       written,
		"truncated":   truncated,
		"status":      status,
	})
	if result.Error == nil && result.RowsAffected != 1 {
		return errors.Join(recordErr, gorm.ErrRecordNotFound)
	}
	return errors.Join(recordErr, result.Error)
}

func ListRecordings(db *gorm.DB, q RecordingQuery) (*RecordingListResult, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = DefaultSearchLimit
	}
	if limit > MaxSearchLimit {
		limit = MaxSearchLimit
	}
	offset := q.Offset
	if offset < 0 {
		offset = 0
	}

	tx := db.Model(&models.TerminalRecording{})
	if actor := strings.TrimSpace(q.Actor); actor != "" {
		tx = tx.Where("actor = ?", actor)
	}
	if node := strings.TrimSpace(q.ClientUUID); node != "" {
		tx = tx.Where("client_uuid = ?", node)
	}
	var total int64
	if err := tx.Count(&total).Error; err != nil {
		return nil, err
	}
	items := make([]models.TerminalRecording, 0, limit)
	if err := tx.Order("started_at desc").Limit(limit).Offset(offset).Find(&items).Error; err != nil {
		return nil, err
	}
	return &RecordingListResult{
		Items:  items,
		Total:  total,
		Limit:  limit,
		Offset: offset,
	}, nil
}

func LoadRecording(db *gorm.DB, id string) (*RecordingDetail, error) {
	return LoadRecordingFromDir(db, RecordingDir(), id)
}

func LoadRecordingFromDir(db *gorm.DB, dir, id string) (*RecordingDetail, error) {
	var rec models.TerminalRecording
	if err := db.Where("id = ?", strings.TrimSpace(id)).First(&rec).Error; err != nil {
		return nil, err
	}
	if !validRecordingFile.MatchString(rec.FileName) {
		return nil, errors.New("invalid recording file reference")
	}
	fullPath := filepath.Join(dir, rec.FileName)
	f, err := os.Open(fullPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	events := make([]RecordingEvent, 0, 64)
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 2*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ev RecordingEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			continue
		}
		events = append(events, ev)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return &RecordingDetail{
		Recording: rec,
		Events:    events,
	}, nil
}

func sanitizeUTF8(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	return strings.ToValidUTF8(string(b), "\uFFFD")
}

type PruneResult struct {
	DeletedRows  int   `json:"deleted_rows"`
	DeletedFiles int   `json:"deleted_files"`
	FreedBytes   int64 `json:"freed_bytes"`
}

// PruneRecordings removes completed terminal recordings started before cutoff
// along with their on-disk JSONL files. Active ("recording") sessions are kept.
func PruneRecordings(db *gorm.DB, dir string, cutoff time.Time) (*PruneResult, error) {
	if db == nil {
		return nil, errors.New("database unavailable")
	}
	if strings.TrimSpace(dir) == "" {
		dir = RecordingDir()
	}
	var stale []models.TerminalRecording
	if err := db.Where("status <> ? AND started_at < ?", "recording", cutoff.UTC()).Find(&stale).Error; err != nil {
		return nil, err
	}
	res := &PruneResult{}
	for _, rec := range stale {
		if validRecordingFile.MatchString(rec.FileName) {
			fullPath := filepath.Join(dir, rec.FileName)
			if info, err := os.Stat(fullPath); err == nil {
				if os.Remove(fullPath) == nil {
					res.DeletedFiles++
					res.FreedBytes += info.Size()
				}
			}
		}
		if err := db.Delete(&models.TerminalRecording{}, "id = ?", rec.ID).Error; err == nil {
			res.DeletedRows++
		}
	}
	return res, nil
}
