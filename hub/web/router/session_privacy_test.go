package router

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/komari-monitor/komari/database/accounts"
	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
)

func TestSessionManagementUsesNonCredentialHandles(t *testing.T) {
	r := operationRouter(t)
	const list = "/api/admin/session/get"
	if operatorRequest(r, "GET", list, nil).Code != 403 {
		t.Fatal("operator accessed session list")
	}
	w := roleRequest(r, "owner", "GET", list, nil)
	var result struct {
		Current string
		Data    []models.Session
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result.Data) != 2 || strings.Contains(w.Body.String(), "test-session-") {
		t.Fatal("unsafe or missing session listing")
	}
	var handles = map[string]string{}
	for _, s := range result.Data {
		if s.Session == "" {
			t.Fatal("missing management handle")
		}
		if _, err := accounts.GetSession(s.Session); err == nil {
			t.Fatal("management handle authenticates")
		}
		handles[s.UUID] = s.Session
	}
	if handles["owner"] != result.Current || handles["operator"] == result.Current {
		t.Fatal("current session is not identified unambiguously")
	}
	payload := map[string]any{"jsonrpc": "2.0", "id": 1, "method": "admin:getSessions", "params": map[string]any{}}
	rpc := roleRequest(r, "owner", "POST", "/api/rpc2", payload)
	if rpc.Code != 200 || strings.Contains(rpc.Body.String(), "test-session-") || !strings.Contains(rpc.Body.String(), handles["operator"]) {
		t.Fatal("RPC session projection differs")
	}
	remove := func(id string) bool {
		res := roleRequest(r, "owner", "POST", "/api/admin/session/remove", map[string]string{"session": id})
		return res.Code == 200 && strings.Contains(res.Body.String(), `"status":"success"`)
	}
	if remove("test-session-operator") {
		t.Fatal("raw credential accepted as handle")
	}
	if _, err := accounts.GetSession("test-session-operator"); err != nil {
		t.Fatal("invalid handle revoked session")
	}
	if !remove(handles["operator"]) {
		t.Fatal("handle deletion failed")
	}
	if _, err := accounts.GetSession("test-session-operator"); err == nil {
		t.Fatal("session not revoked")
	}
	if _, err := accounts.GetSession("test-session-owner"); err != nil {
		t.Fatal("wrong session revoked")
	}
}

func TestExpiredSessionCannotResolveUser(t *testing.T) {
	operationRouter(t)
	if err := dbcore.GetDBInstance().Model(&models.Session{}).Where("uuid = ?", "owner").Update("expires", time.Now().UTC().Add(-time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := accounts.GetUserBySession("test-session-owner"); err == nil {
		t.Fatal("expired session resolved a user")
	}
}
