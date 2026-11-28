package platform

import (
	"bytes"
	_ "embed"
	"encoding/csv"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/internal/access"
	"github.com/komari-monitor/komari/internal/audit"
	"github.com/komari-monitor/komari/web/api"
)

//go:embed audit.html
var auditPage []byte

//go:embed audit.js
var auditScript []byte

func AuditPage(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, "text/html; charset=utf-8", auditPage)
}

func AuditScript(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, "text/javascript; charset=utf-8", auditScript)
}

func AuditEvents(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	q := audit.AuditQuery{
		Actor:      c.Query("actor"),
		ClientUUID: c.Query("client_uuid"),
		Action:     c.Query("action"),
		Outcome:    c.Query("outcome"),
		Query:      c.Query("q"),
		Limit:      parseIntParam(c.Query("limit"), audit.DefaultSearchLimit),
		Offset:     parseIntParam(c.Query("offset"), 0),
	}
	if raw := strings.TrimSpace(c.Query("from")); raw != "" {
		if t, err := time.Parse(time.RFC3339, raw); err == nil {
			q.From = &t
		}
	}
	if raw := strings.TrimSpace(c.Query("to")); raw != "" {
		if t, err := time.Parse(time.RFC3339, raw); err == nil {
			q.To = &t
		}
	}
	res, err := audit.SearchEvents(dbcore.GetDBInstance(), q)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"status": "error", "message": "failed to query audit events"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success", "data": res})
}

func AuditRecordings(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	res, err := audit.ListRecordings(dbcore.GetDBInstance(), audit.RecordingQuery{
		Actor:      c.Query("actor"),
		ClientUUID: c.Query("client_uuid"),
		Limit:      parseIntParam(c.Query("limit"), audit.DefaultSearchLimit),
		Offset:     parseIntParam(c.Query("offset"), 0),
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"status": "error", "message": "failed to list terminal recordings"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success", "data": res})
}

func AuditRecordingDetail(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	id := strings.TrimSpace(c.Param("id"))
	if id == "" {
		c.JSON(http.StatusBadRequest, gin.H{"status": "error", "message": "recording id required"})
		return
	}
	detail, err := audit.LoadRecording(dbcore.GetDBInstance(), id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"status": "error", "message": "recording not found"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success", "data": detail})
}

func parseIntParam(raw string, fallback int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil {
		return n
	}
	return fallback
}

func AuditEventsExport(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	q := audit.AuditQuery{
		Actor:      c.Query("actor"),
		ClientUUID: c.Query("client_uuid"),
		Action:     c.Query("action"),
		Outcome:    c.Query("outcome"),
		Query:      c.Query("q"),
		Limit:      audit.MaxExportLimit,
	}
	if raw := strings.TrimSpace(c.Query("from")); raw != "" {
		if t, err := time.Parse(time.RFC3339, raw); err == nil {
			q.From = &t
		}
	}
	if raw := strings.TrimSpace(c.Query("to")); raw != "" {
		if t, err := time.Parse(time.RFC3339, raw); err == nil {
			q.To = &t
		}
	}
	items, err := audit.ExportEvents(dbcore.GetDBInstance(), q)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"status": "error", "message": "failed to export audit events"})
		return
	}
	format := strings.ToLower(strings.TrimSpace(c.DefaultQuery("format", "csv")))
	_ = access.Default().Audit(api.OperationMeta(c), access.Manage, "", "ok", fmt.Sprintf("audit_export format=%s rows=%d", format, len(items)))
	stamp := time.Now().UTC().Format("20060102T150405Z")
	if format == "json" {
		c.Header("Content-Disposition", `attachment; filename="pierops-audit-`+stamp+`.json"`)
		c.JSON(http.StatusOK, gin.H{"exported_at": time.Now().UTC(), "count": len(items), "items": items})
		return
	}
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{"id", "time", "actor", "action", "client_uuid", "outcome", "reason", "details"})
	for _, ev := range items {
		_ = w.Write([]string{
			strconv.FormatUint(ev.ID, 10),
			ev.Time.UTC().Format(time.RFC3339),
			ev.Actor,
			ev.Action,
			ev.ClientUUID,
			ev.Outcome,
			ev.Reason,
			ev.Details,
		})
	}
	w.Flush()
	c.Header("Content-Disposition", `attachment; filename="pierops-audit-`+stamp+`.csv"`)
	c.Data(http.StatusOK, "text/csv; charset=utf-8", buf.Bytes())
}

func AuditRecordingsPrune(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	var req struct {
		OlderThanDays int    `json:"older_than_days"`
		Confirm       string `json:"confirm"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.Confirm) != "PRUNE" {
		c.JSON(http.StatusBadRequest, gin.H{"status": "error", "message": "explicit confirm=\"PRUNE\" is required"})
		return
	}
	if req.OlderThanDays < 1 || req.OlderThanDays > 3650 {
		c.JSON(http.StatusBadRequest, gin.H{"status": "error", "message": "older_than_days must be between 1 and 3650"})
		return
	}
	cutoff := time.Now().UTC().Add(-time.Duration(req.OlderThanDays) * 24 * time.Hour)
	res, err := audit.PruneRecordings(dbcore.GetDBInstance(), audit.RecordingDir(), cutoff)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"status": "error", "message": "failed to prune recordings"})
		return
	}
	_ = access.Default().Audit(api.OperationMeta(c), access.Manage, "", "changed", fmt.Sprintf("prune_recordings days=%d rows=%d files=%d", req.OlderThanDays, res.DeletedRows, res.DeletedFiles))
	c.JSON(http.StatusOK, gin.H{"status": "success", "data": res})
}
