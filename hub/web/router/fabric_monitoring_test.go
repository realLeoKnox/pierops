package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/internal/access"
	fabricstore "github.com/komari-monitor/komari/internal/fabric"
)

func TestFabricMonitoringAdminRoutes(t *testing.T) {
	r := operationRouter(t)
	db := dbcore.GetDBInstance()
	if err := db.Create(&models.AccessGrant{UserUUID: "operator", ClientUUID: "node-a", Action: access.NetworkRead}).Error; err != nil {
		t.Fatal(err)
	}
	const prefix = "/api/admin/fabric/"
	for _, p := range []string{"overview", "overview/handoff", "networks/1/snapshots", "networks/1/snapshots/1", "networks/1/alerts", "networks/1/patrol", "networks/1/notices"} {
		if w := operatorRequest(r, http.MethodGet, prefix+p, nil); w.Code != http.StatusForbidden {
			t.Errorf("GET %s status %d", p, w.Code)
		}
	}
	for _, p := range []string{"snapshots", "alerts/1/ack", "patrol", "notices"} {
		path := prefix + "networks/1/" + p
		if w := operatorRequest(r, http.MethodPost, path, map[string]any{}); w.Code != http.StatusForbidden {
			t.Errorf("POST %s status %d", p, w.Code)
		}
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("{}"))
		req.AddCookie(&http.Cookie{Name: "session_token", Value: "test-session-owner"})
		req.Header.Set("Origin", "https://origin.invalid")
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Errorf("cross-origin %s status %d", p, w.Code)
		}
	}
	w := roleRequest(r, "owner", http.MethodGet, prefix+"overview/handoff", nil)
	var report fabricstore.Handoff
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &report) != nil || report.Schema != "pierops.fabric.handoff.v1" {
		t.Fatal("handoff unavailable", w.Code)
	}
	var events int64
	if err := db.Model(&models.OperationAudit{}).Where("actor = ? AND action = ?", "owner", "network.overview.export").Count(&events).Error; err != nil || events != 1 {
		t.Fatal("missing export audit", err)
	}
	if err := db.Model(&models.User{}).Where("uuid = ?", "owner").Update("two_factor", "fixture").Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Model(&models.User{}).Where("uuid = ?", "owner").Update("two_factor", "") })
	for _, p := range []string{"patrol", "notices"} {
		if w := roleRequest(r, "owner", http.MethodPost, prefix+"networks/1/"+p, map[string]any{"enabled": true}); w.Code != 401 {
			t.Errorf("missing second factor %s status %d", p, w.Code)
		}
	}
}

func TestFabricHandoffRequiresSuccessfulExportAudit(t *testing.T) {
	r := operationRouter(t)
	db := dbcore.GetDBInstance()
	if err := db.Exec(`CREATE TRIGGER reject_fabric_export BEFORE INSERT ON operation_audits
 WHEN NEW.action='network.overview.export'
 BEGIN SELECT RAISE(ABORT,'fixture export failure'); END`).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Exec("DROP TRIGGER IF EXISTS reject_fabric_export").Error; err != nil {
			t.Error(err)
		}
	})
	w := roleRequest(r, "owner", http.MethodGet, "/api/admin/fabric/overview/handoff", nil)
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Content-Disposition") != "" || !strings.Contains(w.Body.String(), "audit unavailable") {
		t.Fatal("export did not fail closed", w.Code)
	}
	for _, forbidden := range []string{"pierops.fabric.handoff", "\"networks\"", "fixture export failure"} {
		if strings.Contains(w.Body.String(), forbidden) {
			t.Fatal("export or internal error leaked")
		}
	}
}
