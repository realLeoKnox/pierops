package router

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
	fabricstore "github.com/komari-monitor/komari/internal/fabric"
)

func TestMemberRemovalRequiresOwnerConfirmationRevisionAndStepUp(t *testing.T) {
	router := operationRouter(t)
	store, err := fabricstore.Default()
	if err != nil {
		t.Fatal(err)
	}
	network, err := store.CreateNetwork("router-removal", "10.99.0.0/24", "pf98", 51898)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.AllocateNodeIP(network.ID, "node-a", ""); err != nil {
		t.Fatal(err)
	}
	network, _ = store.GetNetwork(network.ID)
	path := fmt.Sprintf("/api/admin/fabric/networks/%d/members/node-a", network.ID)
	body := map[string]any{"confirm_uuid": "node-a", "base_revision": network.Revision}
	if w := roleRequest(router, "operator", "DELETE", path, body); w.Code != 403 {
		t.Fatal("operator removal", w.Code)
	}
	if w := roleRequest(router, "owner", "DELETE", path, map[string]any{"confirm_uuid": "node-b", "base_revision": network.Revision}); w.Code != 400 {
		t.Fatal("UUID mismatch", w.Code)
	}
	if w := roleRequest(router, "owner", "DELETE", path, map[string]any{"confirm_uuid": "node-a", "base_revision": network.Revision - 1}); w.Code != 409 {
		t.Fatal("stale removal", w.Code)
	}
	req := httptest.NewRequest("DELETE", path, strings.NewReader(`{}`))
	req.AddCookie(&http.Cookie{Name: "session_token", Value: "test-session-owner"})
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.invalid")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatal("cross site removal", w.Code)
	}
	db := dbcore.GetDBInstance()
	if err := db.Model(&models.User{}).Where("uuid = ?", "owner").Update("two_factor", "JBSWY3DPEHPK3PXP").Error; err != nil {
		t.Fatal(err)
	}
	if w := roleRequest(router, "owner", "DELETE", path, body); w.Code != 401 {
		t.Fatal("missing OTP removal", w.Code)
	}
	if w := roleRequest(router, "owner", "POST", "/api/admin/fabric/nodes/node-a/rotate-key", map[string]any{"confirm": "ROTATE", "interface": "pf0"}); w.Code != 401 {
		t.Fatal("missing OTP rotation", w.Code)
	}
	db.Model(&models.User{}).Where("uuid = ?", "owner").Update("two_factor", "")
	if w := roleRequest(router, "owner", "DELETE", path, body); w.Code != 200 || !strings.Contains(w.Body.String(), `"requires_plan_apply":true`) {
		t.Fatal("owner removal failed", w.Code, w.Body.String())
	}
	members, _ := store.ListAllocations(network.ID)
	if len(members) != 0 {
		t.Fatal("member retained")
	}
	if w := roleRequest(router, "owner", "DELETE", path, body); w.Code != 409 && w.Code != 404 {
		t.Fatal("repeated removal unexpectedly succeeded", w.Code)
	}
}
