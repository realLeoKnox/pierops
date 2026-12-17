package router

import (
	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/internal/password"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOperatorFactorRoutes(t *testing.T) {
	r := operationRouter(t)
	const path = "/api/admin/2fa/"
	hash, err := password.Hash("fixture-pass")
	if err != nil {
		t.Fatal(err)
	}
	if err := dbcore.GetDBInstance().Model(&models.User{}).Where("uuid = ?", "operator").Update("passwd", hash).Error; err != nil {
		t.Fatal(err)
	}
	if w := operatorRequest(r, "GET", path+"status", nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"enabled":false`) {
		t.Fatal(w.Code)
	}
	if w := operatorRequest(r, "POST", path+"generate", map[string]string{"password": "wrong"}); w.Code != 401 {
		t.Fatal(w.Code)
	}
	req := httptest.NewRequest("POST", path+"generate", strings.NewReader(`{"password":"fixture-pass"}`))
	req.Header.Set("Origin", "https://foreign.invalid")
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: "session_token", Value: "test-session-operator"})
	cross := httptest.NewRecorder()
	r.ServeHTTP(cross, req)
	if cross.Code != 403 {
		t.Fatal("cross origin")
	}
	w := operatorRequest(r, "POST", path+"generate", map[string]string{"password": "fixture-pass", "uuid": "owner"})
	id := w.Header().Get("X-Binding-ID")
	if w.Code != 200 || id == "" || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Set-Cookie") != "" || http.DetectContentType(w.Body.Bytes()) != "image/png" {
		t.Fatalf("QR response %d", w.Code)
	}
	if w := operatorRequest(r, "POST", path+"enable?code=123456", nil); w.Code != 400 {
		t.Fatal(w.Code)
	}
	if w := operatorRequest(r, "POST", path+"disable", nil); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if w := operatorRequest(r, "GET", "/api/admin/fabric/networks", nil); w.Code != 403 {
		t.Fatal("management granted")
	}
	req = httptest.NewRequest("POST", path+"cancel", nil)
	req.Header.Set("X-Binding-ID", id)
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: "session_token", Value: "test-session-operator"})
	result := httptest.NewRecorder()
	r.ServeHTTP(result, req)
	if result.Code != 204 {
		t.Fatal(result.Code)
	}
}
