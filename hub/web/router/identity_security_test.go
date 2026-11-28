package router

import (
	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/internal/machine"
	"github.com/komari-monitor/komari/internal/pki"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestIdentityCenterAuthorizationAndStrictMutations(t *testing.T) {
	router := operationRouter(t)
	db := dbcore.GetDBInstance()
	pk, err := pki.NewService(db, nil)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := machine.New(db, pk, filepath.Join(t.TempDir(), "identity"))
	if err != nil {
		t.Fatal(err)
	}
	if err = svc.ConfigureEnrollment(nil); err != nil {
		t.Fatal(err)
	}
	machine.SetDefault(svc)
	defer func() { machine.SetDefault(nil); svc.Close() }()
	for _, path := range []string{"/api/admin/identity/ui", "/api/admin/identity/ui.js", "/api/admin/identity/nodes", "/api/admin/identity/nodes/node-a/audits"} {
		for _, role := range []string{"operator", "owner"} {
			response := roleRequest(router, role, "GET", path, nil)
			want := 200
			if role == "operator" {
				want = 403
			}
			if response.Code != want {
				t.Fatalf("%s %s: %d %s", role, path, response.Code, response.Body)
			}
			if role == "owner" && strings.Contains(response.Body.String(), "test-only-token-") {
				t.Fatal("identity listing exposed old token")
			}
		}
	}
	for _, body := range []string{`{} {}`, `null`, `{"action":"freeze","confirm_uuid":"node-a","reason":"test","now":"fake"}`} {
		req := httptest.NewRequest("POST", "/api/admin/identity/nodes/node-a/manage", strings.NewReader(body))
		req.AddCookie(&http.Cookie{Name: "session_token", Value: "test-session-owner"})
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https://example.com")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		if response.Code != 400 {
			t.Fatalf("invalid body accepted: %d %s", response.Code, response.Body)
		}
	}
	if err = db.Model(&models.User{}).Where("uuid = ?", "owner").Update("two_factor", "JBSWY3DPEHPK3PXP").Error; err != nil {
		t.Fatal(err)
	}
	response := roleRequest(router, "owner", "POST", "/api/admin/identity/nodes/node-a/manage", map[string]string{"action": "freeze", "confirm_uuid": "node-a", "reason": "test"})
	if response.Code != 401 {
		t.Fatalf("sensitive operation bypassed 2FA: %d", response.Code)
	}
}
