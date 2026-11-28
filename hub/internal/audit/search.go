// Package audit provides structured operation-audit search and bounded
// terminal session recording/replay for PierOps.
package audit

import (
	"strings"
	"time"

	"github.com/komari-monitor/komari/database/models"
	"gorm.io/gorm"
)

const (
	DefaultSearchLimit = 50
	MaxSearchLimit     = 200
	MaxExportLimit     = 5000
)

type AuditQuery struct {
	Actor      string
	ClientUUID string
	Action     string
	Outcome    string
	Query      string
	From       *time.Time
	To         *time.Time
	Limit      int
	Offset     int
}

type AuditSearchResult struct {
	Items  []models.OperationAudit `json:"items"`
	Total  int64                   `json:"total"`
	Limit  int                     `json:"limit"`
	Offset int                     `json:"offset"`
}

func SearchEvents(db *gorm.DB, q AuditQuery) (*AuditSearchResult, error) {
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

	tx := db.Model(&models.OperationAudit{})
	if actor := strings.TrimSpace(q.Actor); actor != "" {
		tx = tx.Where("actor = ?", actor)
	}
	if node := strings.TrimSpace(q.ClientUUID); node != "" {
		tx = tx.Where("client_uuid = ?", node)
	}
	if action := strings.TrimSpace(q.Action); action != "" {
		tx = tx.Where("action = ?", action)
	}
	if outcome := strings.TrimSpace(q.Outcome); outcome != "" {
		tx = tx.Where("outcome = ?", outcome)
	}
	if q.From != nil && !q.From.IsZero() {
		tx = tx.Where("time >= ?", q.From.UTC())
	}
	if q.To != nil && !q.To.IsZero() {
		tx = tx.Where("time <= ?", q.To.UTC())
	}
	if keyword := strings.TrimSpace(q.Query); keyword != "" {
		like := "%" + keyword + "%"
		tx = tx.Where("reason LIKE ? OR details LIKE ? OR action LIKE ? OR actor LIKE ?", like, like, like, like)
	}

	var total int64
	if err := tx.Count(&total).Error; err != nil {
		return nil, err
	}
	items := make([]models.OperationAudit, 0, limit)
	if err := tx.Order("id desc").Limit(limit).Offset(offset).Find(&items).Error; err != nil {
		return nil, err
	}
	return &AuditSearchResult{
		Items:  items,
		Total:  total,
		Limit:  limit,
		Offset: offset,
	}, nil
}

func ExportEvents(db *gorm.DB, q AuditQuery) ([]models.OperationAudit, error) {
	limit := q.Limit
	if limit <= 0 || limit > MaxExportLimit {
		limit = MaxExportLimit
	}
	tx := db.Model(&models.OperationAudit{})
	if actor := strings.TrimSpace(q.Actor); actor != "" {
		tx = tx.Where("actor = ?", actor)
	}
	if node := strings.TrimSpace(q.ClientUUID); node != "" {
		tx = tx.Where("client_uuid = ?", node)
	}
	if action := strings.TrimSpace(q.Action); action != "" {
		tx = tx.Where("action = ?", action)
	}
	if outcome := strings.TrimSpace(q.Outcome); outcome != "" {
		tx = tx.Where("outcome = ?", outcome)
	}
	if q.From != nil && !q.From.IsZero() {
		tx = tx.Where("time >= ?", q.From.UTC())
	}
	if q.To != nil && !q.To.IsZero() {
		tx = tx.Where("time <= ?", q.To.UTC())
	}
	if keyword := strings.TrimSpace(q.Query); keyword != "" {
		like := "%" + keyword + "%"
		tx = tx.Where("reason LIKE ? OR details LIKE ? OR action LIKE ? OR actor LIKE ?", like, like, like, like)
	}
	items := make([]models.OperationAudit, 0, limit)
	if err := tx.Order("id desc").Limit(limit).Find(&items).Error; err != nil {
		return nil, err
	}
	return items, nil
}
