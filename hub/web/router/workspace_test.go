package router

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/internal/access"
	"github.com/komari-monitor/komari/internal/config"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	"github.com/komari-monitor/komari/web/agent"
)

func TestWorkspaceProjection(t *testing.T) {
	r := operationRouter(t)
	db := dbcore.GetDBInstance()
	const summary = "/api/admin/dashboard/summary"
	const caps = "/api/admin/access/capabilities"
	const node = "node-a"
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	grant := func(actions ...string) {
		check(db.Where("user_uuid = ?", access.Operator).Delete(&models.AccessGrant{}).Error)
		for _, action := range actions {
			check(db.Create(&models.AccessGrant{UserUUID: access.Operator, ClientUUID: node, Action: action}).Error)
		}
	}
	role := func(name string) {
		check(db.Model(&models.User{}).Where("uuid = ?", access.Operator).Update("access_role", name).Error)
	}
	get := func(user, path string, count int) map[string]any {
		t.Helper()
		w := roleRequest(r, user, "GET", path, nil)
		if w.Code != 200 {
			t.Fatalf("%s %s: %d", user, path, w.Code)
		}
		var res struct {
			Data struct {
				Nodes    []map[string]any
				HubKeyID string `json:"hub_key_id"`
			}
		}
		check(json.Unmarshal(w.Body.Bytes(), &res))
		if len(res.Data.Nodes) != count || res.Data.Nodes == nil || (res.Data.HubKeyID != "") != (user == access.Owner && path == summary) {
			t.Fatalf("unexpected scope %s %s: %s", user, path, w.Body)
		}
		for _, n := range res.Data.Nodes {
			if n["uuid"] == node {
				return n
			}
		}
		if count != 0 {
			t.Fatal("missing visible node")
		}
		return nil
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	check(err)
	check(agent.SetSigningKey(priv))
	_, key, _ := agent.SigningPublicKeyInfo()
	t.Cleanup(agent.ConfigureMachineAuthorization(terminalMachine{}))
	agent.MarkV2Client(node)
	agent.KeepAlivePresence(node, 55, time.Minute)
	t.Cleanup(func() {
		agent.SetPresence(node, 55, false)
		agent.DeleteConnectedClients(node)
		agent.DeleteLatestReport(node)
	})
	report := func(id string) {
		agent.RecordReport(v2.Report{UUID: node, Uptime: 42, ControlPolicy: &v2.ControlPolicy{Node: node, Version: v2.ControlPolicyVersion, KeyID: id, Epoch: strings.Repeat("1", 32), Capabilities: []string{access.FileRead, access.Terminal, access.DockerWrite}}})
	}
	report(key)
	if n := get(access.Owner, summary, 2); n["key_id"] != key || n["uptime"] != float64(42) {
		t.Fatal(n)
	}
	for action, module := range map[string]string{access.FileRead: "ops", access.CommandExec: "ops", access.Terminal: "terminal", access.DockerRead: "docker", access.NetworkRead: "fabric", access.NodeRead: "monitoring"} {
		grant(action)
		for _, path := range []string{summary, caps} {
			n := get(access.Operator, path, 1)
			for field, want := range map[string]string{"modules": module, "actions": action} {
				values := n[field].([]any)
				if len(values) != 1 || values[0] != want {
					t.Fatal(action, n)
				}
			}
			for field := range n {
				switch field {
				case "uuid", "name", "online", "modules", "actions":
				case "capabilities":
					for _, c := range n[field].([]any) {
						if c != action {
							t.Fatal(action, n)
						}
					}
				default:
					if path != summary || action != access.NodeRead || strings.Contains(field, "key") || field == "policy_version" {
						t.Fatal(action, field)
					}
				}
			}
			if path == summary && action == access.NodeRead && n["uptime"] != float64(42) {
				t.Fatal(n)
			}
		}
	}
	grant(access.FileRead, access.CommandExec, access.NetworkACLWrite)
	state := func() map[string]any {
		return get(access.Operator, caps+"?node=node-a", 1)["readiness"].(map[string]any)
	}
	if s := state(); len(s) != 3 || s[access.FileRead] != "ready" || s[access.CommandExec] != "not_advertised" || s[access.NetworkACLWrite] != "owner_required" {
		t.Fatal(s)
	}
	agent.SetPresence(node, 55, false)
	if s := get(access.Operator, caps+"?node=node-a", 1); s["online"] != false || s["readiness"].(map[string]any)[access.FileRead] != "offline" {
		t.Fatal(s)
	}
	agent.KeepAlivePresence(node, 55, time.Minute)
	report("different")
	if s := state(); s[access.FileRead] != "key_mismatch" {
		t.Fatal(s)
	}
	for path, code := range map[string]int{
		caps + "?node=node-b": 404, caps + "?node=missing": 404,
		caps + "?node=": 400, caps + "?node=node-a&node=node-b": 400, caps + "?other=a": 400,
		"/api/admin/client/node-a/docker/info": 403, "/api/admin/client/node-a": 403,
	} {
		if w := operatorRequest(r, "GET", path, nil); w.Code != code {
			t.Fatalf("%s: got %d want %d", path, w.Code, code)
		}
	}
	role(access.Viewer)
	if s := state(); len(s) != 1 || s[access.FileRead] == nil {
		t.Fatal(s)
	}
	grant(access.Terminal)
	get(access.Operator, summary, 0)
	if w := operatorRequest(r, "GET", caps+"?node=node-a", nil); w.Code != 404 {
		t.Fatal(w.Code)
	}
	role(access.Disabled)
	for _, path := range []string{caps, summary} {
		if w := operatorRequest(r, "GET", path, nil); w.Code != 401 && w.Code != 403 {
			t.Fatal(w.Code)
		}
	}
	if len(agent.TakeV2Events(node, nil, 4)) != 0 {
		t.Fatal("readiness dispatched an event")
	}
}

func TestWorkspaceNoBrowserTerminalForAPIKey(t *testing.T) {
	r := operationRouter(t)
	old, err := config.GetAs[string](config.ApiKeyKey, "")
	if err != nil {
		t.Fatal(err)
	}
	key := rand.Text()
	if err = config.Set(config.ApiKeyKey, key); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := config.Set(config.ApiKeyKey, old); err != nil {
			t.Error(err)
		}
	})
	req := httptest.NewRequest("GET", "/api/admin/access/capabilities?node=node-a", nil)
	req.Header.Set("Authorization", "Bearer "+key)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != 200 || strings.Contains(w.Body.String(), "terminal") || !strings.Contains(w.Body.String(), access.DockerRead) {
		t.Fatalf("unexpected API scope %d %s", w.Code, w.Body)
	}
}
