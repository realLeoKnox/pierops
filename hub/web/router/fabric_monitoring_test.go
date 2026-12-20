package router

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/internal/access"
	"github.com/komari-monitor/komari/internal/config"
	fabricstore "github.com/komari-monitor/komari/internal/fabric"
	"github.com/pquerna/otp/totp"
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

func TestPatrolActivationStepUpAndDisable(t *testing.T) {
	t.Setenv("PIEROPS_FABRIC_PAUSED", "false")
	router := operationRouter(t)
	s, err := fabricstore.Default()
	if err != nil {
		t.Fatal(err)
	}
	n, err := s.CreateNetwork("router-patrol", "10.97.0.0/24", "pf97", 51897)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AllocateNodeIP(n.ID, "node-a", ""); err != nil {
		t.Fatal(err)
	}
	n, err = s.GetNetwork(n.ID)
	if err != nil {
		t.Fatal(err)
	}
	key, err := totp.Generate(totp.GenerateOpts{Issuer: "fixture", AccountName: "owner"})
	if err != nil {
		t.Fatal(err)
	}
	db := dbcore.GetDBInstance()
	if err := db.Model(&models.User{}).Where("uuid = ?", "owner").Update("two_factor", key.Secret()).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Model(&models.User{}).Where("uuid = ?", "owner").Update("two_factor", "") })
	path := fmt.Sprintf("/api/admin/fabric/networks/%d/patrol", n.ID)
	activate := func(code string) int {
		body := fmt.Sprintf(`{"enabled":true,"base_revision":%d,"version":0,"minutes":15,"rounds":1}`, n.Revision)
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.AddCookie(&http.Cookie{Name: "session_token", Value: "test-session-owner"})
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-2FA-Code", code)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w.Code
	}
	for _, invalid := range []string{"", "invalid"} {
		if status := activate(invalid); status != 401 {
			t.Fatal("invalid step-up status", status)
		}
		if p, _, err := s.PatrolStatus(n.ID); err != nil || p.Version != 0 || p.Remaining != 0 {
			t.Fatal("unexpected plan mutation", err)
		}
	}
	code, err := totp.GenerateCode(key.Secret(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if status := activate(code); status != 422 {
		t.Fatal("single-member patrol should be rejected after step-up", status)
	}
	if _, err := s.AllocateNodeIP(n.ID, "node-core", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConfigureMember(n.ID, "node-core", fabricstore.RoleHub, "203.0.113.1:51897", 51897); err != nil {
		t.Fatal(err)
	}
	for i, node := range []string{"node-a", "node-core"} {
		raw := [32]byte{byte(i + 1)}
		if err := s.RecordNodePublicKey(n.ID, node, base64.StdEncoding.EncodeToString(raw[:])); err != nil {
			t.Fatal(err)
		}
	}
	n, err = s.GetNetwork(n.ID)
	if err != nil {
		t.Fatal(err)
	}
	code, err = totp.GenerateCode(key.Secret(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if status := activate(code); status != 200 {
		t.Fatal("valid step-up rejected", status)
	}
	p, _, err := s.PatrolStatus(n.ID)
	if err != nil || p.Remaining != 1 || p.Owner != "owner" {
		t.Fatal("schedule not created", err)
	}
	if w := roleRequest(router, "owner", http.MethodPost, path, map[string]any{"enabled": false, "version": p.Version}); w.Code != 200 {
		t.Fatal("cannot disable", w.Code)
	}
}

func TestFabricAutomationRequiresOwnerSessionEvenWithValidAPIKey(t *testing.T) {
	r := operationRouter(t)
	old, err := config.GetAs[string](config.ApiKeyKey, "")
	if err != nil {
		t.Fatal(err)
	}
	key := rand.Text()
	if err := config.Set(config.ApiKeyKey, key); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := config.Set(config.ApiKeyKey, old); err != nil {
			t.Error(err)
		}
	})
	request := func(method, path, body string, withSession bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/admin/fabric/networks/1/"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+key)
		if withSession {
			req.AddCookie(&http.Cookie{Name: "session_token", Value: "test-session-owner"})
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	// A rejected invalid credential would not demonstrate the session-only gate.
	if w := request(http.MethodGet, "patrol", "", false); w.Code != http.StatusOK {
		t.Fatal("API key not authenticated", w.Code)
	}
	for _, path := range []string{"patrol", "notices"} {
		for _, enabled := range []bool{true, false} {
			for _, mixed := range []bool{true, false} {
				w := request(http.MethodPost, path, fmt.Sprintf(`{"enabled":%t,"version":0}`, enabled), mixed)
				if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "owner session required") {
					t.Errorf("%s enabled=%t mixed=%t status=%d", path, enabled, mixed, w.Code)
				}
			}
		}
	}
}

func TestNoticeStatusDoesNotSeedGlobalSettings(t *testing.T) {
	r := operationRouter(t)
	db := dbcore.GetDBInstance()
	keys := []string{config.NotificationEnabledKey, config.NotificationMethodKey}
	var original []config.ConfigItem
	if err := db.Where("key IN ?", keys).Find(&original).Error; err != nil {
		t.Fatal(err)
	}
	clearSettings := func() {
		t.Helper()
		if err := db.Where("key IN ?", keys).Delete(&config.ConfigItem{}).Error; err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		clearSettings()
		if len(original) > 0 {
			if err := db.Create(&original).Error; err != nil {
				t.Error(err)
			}
		}
	})
	clearSettings()
	for _, enabled := range []bool{false, true} {
		if enabled {
			if err := db.Create(&config.ConfigItem{Key: config.NotificationEnabledKey, Value: "true"}).Error; err != nil {
				t.Fatal(err)
			}
		}
		w := roleRequest(r, "owner", http.MethodGet, "/api/admin/fabric/networks/1/notices", nil)
		if w.Code != http.StatusOK {
			t.Fatal("status lookup failed", w.Code)
		}
		var rows []config.ConfigItem
		if err := db.Where("key IN ?", keys).Find(&rows).Error; err != nil {
			t.Fatal(err)
		}
		if !enabled && len(rows) != 0 {
			t.Fatal("lookup seeded notification settings")
		}
		if enabled && (len(rows) != 1 || rows[0].Key != config.NotificationEnabledKey || rows[0].Value != "true") {
			t.Fatal("lookup changed notification settings")
		}
	}
}
