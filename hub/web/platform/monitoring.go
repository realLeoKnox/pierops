package platform

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/internal/access"
	"github.com/komari-monitor/komari/internal/metricstore"
	"github.com/komari-monitor/komari/pkg/metric"
	"github.com/komari-monitor/komari/web/api"
)

type historyRequest struct {
	Nodes   []string  `json:"entity_ids"`
	Metrics []string  `json:"metric_keys"`
	Tasks   []uint    `json:"task_ids"`
	Start   time.Time `json:"start"`
	End     time.Time `json:"end"`
	Limit   int       `json:"max_points"`
}

type historyPoint struct {
	Bucket      time.Time `json:"bucket"`
	Value       *float64  `json:"value"`
	Count       int       `json:"count"`
	Loss        *float64  `json:"loss,omitempty"`
	Approximate bool      `json:"loss_approximate,omitempty"`
	Reason      string    `json:"reason,omitempty"`
}

type historySeries struct {
	Node     string         `json:"entity_id"`
	Metric   string         `json:"metric_key"`
	Unit     string         `json:"unit"`
	Task     uint           `json:"task_id,omitempty"`
	Protocol string         `json:"current_protocol,omitempty"`
	After    *time.Time     `json:"history_after,omitempty"`
	Count    int            `json:"count"`
	Reason   string         `json:"reason,omitempty"`
	Points   []historyPoint `json:"points"`
}

func unique[T comparable](values []T) bool {
	seen := map[T]bool{}
	for _, v := range values {
		if seen[v] {
			return false
		}
		seen[v] = true
	}
	return true
}

func (q historyRequest) valid() bool {
	if len(q.Nodes) == 0 || len(q.Nodes) > 16 || len(q.Tasks) > 8 || len(q.Metrics) > 16 || len(q.Metrics)+len(q.Tasks) == 0 ||
		!unique(q.Nodes) || !unique(q.Tasks) || !unique(q.Metrics) || q.Limit < 2 || q.Limit > 1000 ||
		len(q.Nodes)*(len(q.Metrics)+len(q.Tasks))*q.Limit > 10000 ||
		q.Start.Unix() < 0 || q.End.Year() > 2100 || !q.Start.Before(q.End) || q.End.Sub(q.Start) > 31*24*time.Hour {
		return false
	}
	for _, node := range q.Nodes {
		if len(node) > 36 || strings.TrimSpace(node) == "" || strings.TrimSpace(node) != node {
			return false
		}
	}
	for _, id := range q.Tasks {
		if id == 0 || uint64(id) > 1<<53-1 {
			return false
		}
	}
	// Only entity-level gauges/counters; never expose arbitrary tags or device labels.
	for _, m := range q.Metrics {
		switch m {
		case metricstore.MetricCPU, metricstore.MetricGPU, metricstore.MetricRAM, metricstore.MetricSwap, metricstore.MetricLoad, metricstore.MetricDisk, metricstore.MetricNetIn, metricstore.MetricNetOut, metricstore.MetricNetTotalUp, metricstore.MetricNetTotalDown, metricstore.MetricTrafficUp, metricstore.MetricTrafficDown, metricstore.MetricProcess, metricstore.MetricConnections, metricstore.MetricConnectionsUDP:
		default:
			return false
		}
	}
	return true
}

// Require the whole batch, including currently existing hidden nodes. A grant
// for a deleted node must never unlock orphaned metric rows.
func (q historyRequest) allowed(c *gin.Context) bool {
	svc, meta := access.Default(), api.OperationMeta(c)
	for _, node := range q.Nodes {
		if svc.Check(meta, access.NodeRead, node) != nil {
			return false
		}
	}
	var ids []string
	if err := svc.DB.Model(&models.Client{}).Where("uuid IN ?", q.Nodes).Pluck("uuid", &ids).Error; err != nil {
		return false
	}
	for _, node := range q.Nodes {
		if !slices.Contains(ids, node) {
			return false
		}
	}
	return true
}

func (q historyRequest) assignments() ([]models.PingTask, bool) {
	tasks := []models.PingTask{}
	if len(q.Tasks) > 0 {
		if err := dbcore.GetDBInstance().Where("id IN ?", q.Tasks).Order("id").Find(&tasks).Error; err != nil || len(tasks) != len(q.Tasks) {
			return nil, false
		}
		for _, t := range tasks {
			if !slices.ContainsFunc(q.Nodes, t.AppliesToClient) || !slices.Contains([]string{"icmp", "tcp", "http"}, t.Type) {
				return nil, false
			}
		}
	}
	return tasks, true
}

func MonitoringQuery(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	var q historyRequest
	d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 16384))
	d.DisallowUnknownFields()
	if c.Request.URL.RawQuery != "" || d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF || !q.valid() {
		api.RespondError(c, 400, "Invalid monitoring query")
		return
	}
	if !q.allowed(c) {
		api.RespondError(c, 403, "Monitoring scope unavailable")
		return
	}
	tasks, ok := q.assignments()
	if !ok {
		api.RespondError(c, 403, "Monitoring scope unavailable")
		return
	}
	store := metricstore.GetStore()
	if store == nil {
		api.RespondError(c, 503, "Metric store unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	now := time.Now().UTC()
	// One extra bucket can intersect an unaligned time window.
	bins := time.Duration(q.Limit - 1)
	width := (q.End.Sub(q.Start) + bins*time.Millisecond - 1) / (bins * time.Millisecond)
	step := store.CompatibleSeriesInterval(q.Start, now, width*time.Millisecond)
	series, err := q.read(ctx, store, tasks, now, step)
	if err != nil {
		api.RespondError(c, 503, "Monitoring query unavailable")
		return
	}
	// Recheck scope after potentially slow rollup reads, including task edits.
	current, ok := q.assignments()
	if !ok || !q.allowed(c) || !slices.EqualFunc(tasks, current, func(a, b models.PingTask) bool {
		return a.Id == b.Id && a.PrivateHistoryAfter == b.PrivateHistoryAfter && a.Type == b.Type && a.Target == b.Target && slices.Equal(a.Clients, b.Clients)
	}) {
		api.RespondError(c, 403, "Monitoring scope unavailable")
		return
	}
	api.RespondSuccess(c, gin.H{"series": series, "start": q.Start.UTC(), "end": q.End.UTC(), "interval_ms": step.Milliseconds(), "generated_at": now})
}

func (q historyRequest) read(ctx context.Context, store *metric.Store, tasks []models.PingTask, now time.Time, step time.Duration) ([]historySeries, error) {
	out := []historySeries{}
	spec := func(key string, aggs ...metric.Aggregation) metric.BatchSeriesSpec {
		return metric.BatchSeriesSpec{MetricName: key, Aggregations: aggs, Interval: step, PreserveSeries: true}
	}
	batch := metric.BatchSeriesQuery{EntityIDs: q.Nodes, Start: q.Start, End: q.End, Order: metric.OrderAsc}
	for _, m := range q.Metrics {
		batch.Specs = append(batch.Specs, spec(m, metric.AggAvg))
	}
	if len(batch.Specs) > 0 {
		data, err := store.SeriesBatch(ctx, batch, now)
		if err != nil {
			return nil, err
		}
		for _, node := range q.Nodes {
			for _, m := range q.Metrics {
				s := historySeries{Node: node, Metric: m, Unit: data.Definitions[m].Unit, Points: []historyPoint{}, Reason: "no_samples"}
				for _, p := range data.Values[m][metric.AggAvg] {
					if p.EntityID == node && len(p.Tags) == 0 && p.Count > 0 {
						s.add(historyPoint{Bucket: p.Bucket, Count: p.Count, Value: &p.Value})
					}
				}
				out = append(out, s)
			}
		}
	}
	const latency, loss = metricstore.MetricPingLatency, metricstore.MetricPingLoss
	for _, task := range tasks {
		batch.Specs = []metric.BatchSeriesSpec{spec(latency, metric.AggAvg, metric.AggMin, metric.AggMax), spec(loss, metric.AggAvg)}
		batch.Tags = map[string]string{"task_id": strconv.FormatUint(uint64(task.Id), 10)}
		batch.EntityIDs = nil
		for _, node := range q.Nodes {
			if task.AppliesToClient(node) {
				batch.EntityIDs = append(batch.EntityIDs, node)
			}
		}
		data, err := store.SeriesBatch(ctx, batch, now)
		if err != nil {
			return nil, err
		}
		for _, node := range batch.EntityIDs {
			s := historySeries{Node: node, Metric: latency, Unit: "ms", Task: task.Id, Protocol: task.Type, Points: []historyPoint{}, Reason: "no_samples"}
			if task.PrivateHistoryAfter > 0 {
				after := time.UnixMilli(task.PrivateHistoryAfter).UTC()
				s.After = &after
				if q.Start.Before(after) {
					s.Reason = "history_boundary"
				}
			}
			buckets := func(points []metric.AggregatePoint) map[time.Time]metric.AggregatePoint {
				result := map[time.Time]metric.AggregatePoint{}
				for _, p := range points {
					if p.EntityID == node && len(p.Tags) == 1 && p.Tags["task_id"] == batch.Tags["task_id"] && p.Count > 0 {
						result[p.Bucket] = p
					}
				}
				return result
			}
			values := data.Values[latency]
			losses, minima, maxima := buckets(data.Values[loss][metric.AggAvg]), buckets(values[metric.AggMin]), buckets(values[metric.AggMax])
			for _, p := range values[metric.AggAvg] {
				if p.EntityID != node || len(p.Tags) != 1 || p.Tags["task_id"] != batch.Tags["task_id"] || p.Count <= 0 || s.After != nil && p.Bucket.Before(*s.After) {
					continue
				}
				s.add(probePoint(p, losses[p.Bucket], minima[p.Bucket], maxima[p.Bucket]))
			}
			out = append(out, s)
		}
	}
	return out, nil
}

func (s *historySeries) add(p historyPoint) {
	s.Count += p.Count
	s.Points = append(s.Points, p)
	s.Reason = ""
}

// A failed attempt is stored as negative latency. Never present its sentinel
// as a measurement or silently treat missing loss data as zero loss.
func probePoint(avg, loss, min, max metric.AggregatePoint) historyPoint {
	p := historyPoint{Bucket: avg.Bucket, Count: avg.Count}
	rate := loss.Value * 100
	if loss.Count != avg.Count {
		p.Approximate = true
		rate = 0
		if max.Value < 0 {
			rate = 100
		} else if min.Value < 0 {
			p.Reason = "mixed_unknown_loss"
			return p
		}
	}
	rate = math.Max(0, math.Min(100, rate))
	p.Loss = &rate
	switch {
	case rate == 100:
		p.Reason = "all_failed"
	case min.Value >= 0 && rate == 0:
		p.Value = &avg.Value
	case min.Value == -1 && !p.Approximate:
		// When the minimum is -1 all failed integer samples equal -1.
		// Remove those sentinels before averaging successful attempts.
		lost := int(math.Round(loss.Value * float64(avg.Count)))
		if lost < avg.Count {
			v := (avg.Value*float64(avg.Count) + float64(lost)) / float64(avg.Count-lost)
			p.Value = &v
		} else {
			p.Reason = "all_failed"
		}
	default:
		p.Reason = "mixed_failures"
	}
	return p
}

// MonitoringProbes lets a node reader discover task IDs without granting the
// owner-only task editor or exposing targets, names or other assignments.
func MonitoringProbes(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	node := c.Param("uuid")
	q := historyRequest{Nodes: []string{node}}
	if !q.allowed(c) {
		api.RespondError(c, 403, "Monitoring scope unavailable")
		return
	}
	var after uint64
	if c.Request.URL.RawQuery != "" {
		values, parseErr := url.ParseQuery(c.Request.URL.RawQuery)
		n, err := strconv.ParseUint(values.Get("after"), 10, 53)
		if parseErr != nil || err != nil || len(values) != 1 || len(values["after"]) != 1 {
			api.RespondError(c, 400, "Invalid cursor")
			return
		}
		after = n
	}
	items := []gin.H{}
	var next uint
	for {
		var rows []models.PingTask
		if err := dbcore.GetDBInstance().WithContext(c.Request.Context()).Select("id", "type", "clients").Where("id > ?", after).Order("id").Limit(128).Find(&rows).Error; err != nil {
			api.RespondError(c, 503, "Probe list unavailable")
			return
		}
		for _, t := range rows {
			after = uint64(t.Id)
			if !t.AppliesToClient(node) || !slices.Contains([]string{"icmp", "tcp", "http"}, t.Type) {
				continue
			}
			if len(items) == 100 {
				next = items[99]["task_id"].(uint)
				break
			}
			items = append(items, gin.H{"task_id": t.Id, "current_protocol": t.Type})
		}
		if next != 0 || len(rows) < 128 {
			break
		}
	}
	if !q.allowed(c) {
		api.RespondError(c, 403, "Monitoring scope unavailable")
		return
	}
	api.RespondSuccess(c, gin.H{"entity_id": node, "tasks": items, "next_after": next})
}
