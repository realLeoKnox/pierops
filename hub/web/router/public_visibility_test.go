package router

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/komari-monitor/komari/database/accounts"
	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/internal/config"
	"github.com/komari-monitor/komari/internal/metricstore"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	agent "github.com/komari-monitor/komari/web/agent"
)

func publicFixture(t *testing.T) http.Handler {
	t.Helper()
	r := operationRouter(t)
	db := dbcore.GetDBInstance()
	if err := db.Model(&models.Client{}).Where("uuid = ?", "node-b").Update("hidden", true).Error; err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"node-a", "node-b", "removed-node"} {
		agent.RecordReport(v2.Report{UUID: id, Uptime: 1234, Message: "internal-message", ControlPolicy: &v2.ControlPolicy{KeyID: "internal-key"}})
		t.Cleanup(func() { agent.DeleteLatestReport(id) })
	}
	return r
}

func checkPublic(t *testing.T, body string, required ...string) {
	t.Helper()
	for _, bad := range []string{"node-b", "removed-node", "internal-key", "internal-message", "private-name", "private-target", "test-only-", "control_policy"} {
		if strings.Contains(body, bad) {
			t.Fatalf("unexpected private marker %q", bad)
		}
	}
	for _, want := range required {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in %.450s", want, body)
		}
	}
}

func publicCall(t *testing.T, r http.Handler, role, method string, params any) string {
	t.Helper()
	w := roleRequest(r, role, "POST", "/api/rpc2", map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"result"`) {
		t.Fatalf("%s: %d %.200s", method, w.Code, w.Body.String())
	}
	return w.Body.String()
}

func TestPublicSnapshotsExcludeHiddenAndRemovedNodes(t *testing.T) {
	r := publicFixture(t)
	for _, role := range []string{"guest", "operator", "owner"} {
		t.Run(role, func(t *testing.T) {
			checkPublic(t, roleRequest(r, role, "GET", "/api/nodes", nil).Body.String(), "node-a")
			checkPublic(t, publicCall(t, r, role, "common:getNodes", map[string]any{}), "node-a")
			checkPublic(t, publicCall(t, r, role, "common:getNodesLatestStatus", map[string]any{}), "node-a")
			checkPublic(t, roleRequest(r, role, "GET", "/api/recent/node-a", nil).Body.String(), "1234")
			for _, id := range []string{"node-b", "removed-node"} {
				for _, path := range []string{"/api/recent/" + id, "/api/records/load?uuid=" + id} {
					w := roleRequest(r, role, "GET", path, nil)
					if w.Code == 200 || strings.Contains(w.Body.String(), "1234") {
						t.Fatalf("private history returned for %s", path)
					}
				}
			}
		})
	}
	if !strings.Contains(roleRequest(r, "owner", "GET", "/api/admin/dashboard/summary", nil).Body.String(), "node-b") {
		t.Fatal("owner lost private dashboard")
	}
	if agent.GetLatestReport()["node-a"].ControlPolicy == nil {
		t.Fatal("public projection modified private report")
	}
}

func TestPublicSocketRechecksVisibleSet(t *testing.T) {
	r := publicFixture(t)
	server := httptest.NewServer(r)
	defer server.Close()
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/api/clients", http.Header{"Origin": {server.URL}, "Cookie": {"session_token=test-session-owner"}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	read := func() string {
		t.Helper()
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		if err := c.WriteMessage(websocket.TextMessage, []byte("get")); err != nil {
			t.Fatal(err)
		}
		_, b, err := c.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	checkPublic(t, read(), "node-a", "1234")
	if err := dbcore.GetDBInstance().Model(&models.Client{}).Where("uuid = ?", "node-a").Update("hidden", true).Error; err != nil {
		t.Fatal(err)
	}
	if strings.Contains(read(), "node-a") {
		t.Fatal("socket kept stale visibility")
	}
}

func TestPublicProbeProjections(t *testing.T) {
	r := publicFixture(t)
	db := dbcore.GetDBInstance()
	old, _ := config.GetAs[string](metricstore.MetricDBDSNKey, "")
	if err := config.Set(metricstore.MetricDBDSNKey, filepath.Join(t.TempDir(), "metrics.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = metricstore.CloseStoreContext(context.Background())
		_ = config.Set(metricstore.MetricDBDSNKey, old)
	})
	if err := metricstore.InitializeStore(); err != nil {
		t.Fatal(err)
	}
	for i, nodes := range []models.StringArray{{"node-a", "node-b", "removed-node"}, {"node-b"}, {"removed-node"}} {
		task := models.PingTask{Id: uint(41 + i), Name: "private-name", Target: "private-target", Clients: nodes, Type: "icmp", Interval: 30}
		if err := db.Create(&task).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Delete(&task) })
	}
	for _, rec := range []models.PingRecord{{Client: "node-a", TaskId: 41, Value: 21}, {Client: "node-b", TaskId: 41, Value: 999}, {Client: "removed-node", TaskId: 41, Value: -1}, {Client: "node-a", TaskId: 42, Value: 999}, {Client: "node-a", TaskId: 44, Value: 999}} {
		rec.Time = time.Now().UTC().Add(-time.Minute)
		if err := metricstore.WritePingRecord(context.Background(), rec); err != nil {
			t.Fatal(err)
		}
	}
	for _, role := range []string{"guest", "owner", "operator"} {
		t.Run(role, func(t *testing.T) {
			tasks := roleRequest(r, role, "GET", "/api/task/ping", nil).Body.String()
			checkPublic(t, tasks, `"clients":["node-a"]`, "Probe #41")
			if strings.Contains(tasks, `"id":42`) || strings.Contains(tasks, `"id":43`) {
				t.Fatal("private-only task visible")
			}
			for _, body := range []string{
				roleRequest(r, role, "GET", "/api/records/ping?task_id=41", nil).Body.String(),
				publicCall(t, r, role, "public:getPingRecords", map[string]any{"task_id": "41"}),
				publicCall(t, r, role, "common:getRecords", map[string]any{"type": "ping", "task_id": 41}),
			} {
				checkPublic(t, body, `"count":1`, `"clients":["node-a"]`, `"total":1`, `"max":21`, `"loss":0`)
			}
			ids := []string{"node-a", "node-b", "removed-node"}
			for _, method := range []string{"public:getPingMetricStats", "public:queryMetrics"} {
				body := publicCall(t, r, role, method, map[string]any{"entity_ids": ids, "metric_key": "ping.latency_ms", "hours": 1})
				checkPublic(t, body, "node-a", `"task_id":"41"`)
				if strings.Contains(body, `"task_id":"42"`) || strings.Contains(body, `"task_id":"44"`) {
					t.Fatal("inactive assignment leaked through " + method)
				}
			}
			var result struct{ Result struct{ Count int } }
			body := publicCall(t, r, role, "common:getRecords", map[string]any{"type": "ping"})
			checkPublic(t, body, "node-a")
			if json.Unmarshal([]byte(body), &result) != nil || result.Result.Count != 1 {
				t.Fatal("unfiltered historical records")
			}
		})
	}
}

func TestPrivateStreamsRecheckCredentials(t *testing.T) {
	r := publicFixture(t)
	old, _ := config.GetAs[bool](config.PrivateSiteKey, false)
	if err := config.Set(config.PrivateSiteKey, true); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = config.Set(config.PrivateSiteKey, old) })
	server := httptest.NewServer(r)
	defer server.Close()
	for _, path := range []string{"/api/clients", "/api/rpc2"} {
		t.Run(path, func(t *testing.T) {
			if err := config.Set("tempory_share_token", "temporary-share-fixture"); err != nil {
				t.Fatal(err)
			}
			if err := config.Set("tempory_share_token_expire_at", time.Now().Add(time.Minute).Unix()); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_ = config.Set("tempory_share_token", "")
				_ = config.Set("tempory_share_token_expire_at", int64(0))
			})
			c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+path, http.Header{"Origin": {server.URL}, "Cookie": {"temp_key=temporary-share-fixture"}})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			msg := "get"
			if path == "/api/rpc2" {
				msg = `{"jsonrpc":"2.0","method":"public:getNodesInformation","id":1,"params":{}}`
			}
			read := func() (string, error) {
				_ = c.SetReadDeadline(time.Now().Add(4 * time.Second))
				if err := c.WriteMessage(websocket.TextMessage, []byte(msg)); err != nil {
					t.Fatal(err)
				}
				_, b, err := c.ReadMessage()
				return string(b), err
			}
			if body, err := read(); err != nil || !strings.Contains(body, "node-a") {
				t.Fatal("active share denied", err)
			}
			if err := config.Set("tempory_share_token_expire_at", time.Now().Add(-time.Minute).Unix()); err != nil {
				t.Fatal(err)
			}
			body, err := read()
			if path == "/api/rpc2" {
				if err != nil || !strings.Contains(body, `"error"`) || strings.Contains(body, "node-a") {
					t.Fatal("RPC retained expired share", err)
				}
			} else if !websocket.IsCloseError(err, websocket.CloseAbnormalClosure, websocket.CloseNormalClosure, websocket.CloseGoingAway, websocket.ClosePolicyViolation) {
				t.Fatal("expected revoked share stream to close", err)
			}
		})
	}
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/api/clients", http.Header{"Origin": {server.URL}, "Cookie": {"session_token=test-session-owner"}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(4 * time.Second))
	if err := c.WriteMessage(websocket.TextMessage, []byte("get")); err != nil {
		t.Fatal(err)
	}
	if _, b, err := c.ReadMessage(); err != nil || !strings.Contains(string(b), "node-a") {
		t.Fatal("active session denied", err)
	}
	if err := accounts.DeleteSession("test-session-owner"); err != nil {
		t.Fatal(err)
	}
	if err := c.WriteMessage(websocket.TextMessage, []byte("get")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.ReadMessage(); !websocket.IsCloseError(err, websocket.CloseAbnormalClosure, websocket.CloseNormalClosure, websocket.CloseGoingAway, websocket.ClosePolicyViolation) {
		t.Fatal("private stream survived logout", err)
	}
}
