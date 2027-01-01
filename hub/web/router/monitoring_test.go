package router

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/database/tasks"
	"github.com/komari-monitor/komari/internal/access"
	"github.com/komari-monitor/komari/internal/config"
	"github.com/komari-monitor/komari/internal/metricstore"
	"github.com/komari-monitor/komari/pkg/metric"
)

func TestPrivateMonitoring(t *testing.T) {
	r := publicFixture(t)
	db := dbcore.GetDBInstance()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	old, _ := config.GetAs[string](metricstore.MetricDBDSNKey, "")
	check(config.Set(metricstore.MetricDBDSNKey, filepath.Join(t.TempDir(), "private.db")))
	t.Cleanup(func() {
		_ = metricstore.CloseStoreContext(context.Background())
		_ = config.Set(metricstore.MetricDBDSNKey, old)
	})
	check(metricstore.InitializeStore())
	const path = "/api/admin/monitoring/query"
	const probes = "/api/admin/monitoring/probes/"
	now := time.Now().UTC().Truncate(time.Minute)
	at := now.Add(-3 * time.Minute)
	var first models.PingTask
	for i, kind := range []string{"icmp", "tcp", "http", "icmp", "icmp"} {
		task := models.PingTask{Id: uint(741 + i), Name: "private-name", Target: "private-target", Clients: models.StringArray{"node-a", "node-b"}, Type: kind}
		if i == 4 {
			task.Clients = models.StringArray{"node-b"}
		}
		check(db.Create(&task).Error)
		if i == 0 {
			first = task
		}
		t.Cleanup(func() { db.Delete(&task) })
	}
	for _, rec := range []models.PingRecord{{Client: "node-a", TaskId: 741, Value: 0}, {Client: "node-b", TaskId: 741, Value: 33}, {Client: "node-a", TaskId: 742, Value: -1}} {
		rec.Time = at
		check(metricstore.WritePingRecord(context.Background(), rec))
	}
	check(metricstore.GetStore().WriteBatch(context.Background(), []metric.Point{
		{MetricName: metricstore.MetricPingLatency, Tags: map[string]string{"task_id": "744"}, Timestamp: at, EntityID: "node-a", Value: -1},
		{MetricName: metricstore.MetricCPU, Timestamp: at, EntityID: "node-b", Value: 12},
	}))
	body := map[string]any{"entity_ids": []string{"node-a", "node-b"}, "metric_keys": []string{"cpu.usage"}, "task_ids": []uint{741, 742, 743, 744}, "start": now.Add(-8 * time.Minute), "end": now, "max_points": 10}
	query := func(role string, want int) string {
		t.Helper()
		w := roleRequest(r, role, "POST", path, body)
		raw := w.Body.String()
		if w.Code != want || strings.Contains(raw, "private-") || strings.Contains(raw, "clients") || want != 200 && strings.Contains(raw, "series") {
			t.Fatalf("%d want %d %.450s", w.Code, want, raw)
		}
		if want == 200 && !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatal("cacheable private response")
		}
		return raw
	}
	query("operator", 403)
	query("owner", 200)
	if operatorRequest(r, "GET", probes+"node-b", nil).Code != 403 {
		t.Fatal("ungranted discovery")
	}
	w := operatorRequest(r, "GET", probes+"node-a?after=742", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "743") || strings.Contains(w.Body.String(), "745") || strings.Contains(w.Body.String(), "private-") || strings.Contains(w.Body.String(), "node-b") {
		t.Fatal(w.Body.String())
	}
	check(db.Create(&models.AccessGrant{UserUUID: "operator", ClientUUID: "node-b", Action: access.NodeRead}).Error)
	type point struct {
		Value, Loss *float64
		Reason      string
		Approx      bool `json:"loss_approximate"`
	}
	type series struct {
		Node     string `json:"entity_id"`
		Task     int    `json:"task_id"`
		Protocol string `json:"current_protocol"`
		Count    int
		Reason   string
		Points   []point
	}
	read := func() map[string]map[int]series {
		var res struct{ Data struct{ Series []series } }
		raw := query("operator", 200)
		check(json.Unmarshal([]byte(raw), &res))
		out := map[string]map[int]series{"node-a": {}, "node-b": {}}
		for _, s := range res.Data.Series {
			if len(s.Points) > body["max_points"].(int) {
				t.Fatal("excess points")
			}
			out[s.Node][s.Task] = s
		}
		return out
	}
	result := read()
	a, b := result["node-a"], result["node-b"]
	if len(a) != 5 || len(b) != 5 || a[741].Count != 1 || b[741].Count != 1 || b[0].Count != 1 {
		t.Fatal(query("operator", 200))
	}
	if *a[741].Points[0].Value != 0 || *b[741].Points[0].Value != 33 || *b[0].Points[0].Value != 12 || a[0].Reason != "no_samples" {
		t.Fatal("mixed sources or missing zero")
	}
	if a[742].Protocol != "tcp" || a[743].Protocol != "http" || a[743].Reason != "no_samples" || a[742].Points[0].Value != nil || *a[742].Points[0].Loss != 100 || a[742].Points[0].Approx || !a[744].Points[0].Approx {
		t.Fatal(query("operator", 200))
	}
	first.Target = "changed"
	check(tasks.EditPingTask([]*models.PingTask{&first}))
	if s := read()["node-a"][741]; s.Count != 0 || s.Reason != "history_boundary" {
		t.Fatal("old measurement relabeled", s)
	}
	for field, value := range map[string]any{"entity_ids": []string{"node-a", "node-a"}, "max_points": 1001, "task_ids": []int{1, 1}, "metric_keys": []string{"ping.latency_ms"}, "start": now.Add(-32 * 24 * time.Hour), "end": now.Add(-time.Hour)} {
		old := body[field]
		body[field] = value
		query("operator", 400)
		body[field] = old
	}
	body["entity_ids"] = []string{"node-a"}
	body["task_ids"] = []uint{745}
	query("operator", 403)
	body["task_ids"] = []uint{741}
	check(db.Where("action = ?", access.NodeRead).Delete(&models.AccessGrant{}).Error)
	query("operator", 403)
	body["entity_ids"] = []string{"removed-node"}
	query("owner", 403)
}
