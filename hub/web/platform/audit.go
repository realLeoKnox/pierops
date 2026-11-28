package platform

import (
	_ "embed"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/internal/audit"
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
