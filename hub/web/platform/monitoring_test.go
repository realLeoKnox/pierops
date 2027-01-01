package platform

import (
	"github.com/komari-monitor/komari/pkg/metric"
	"testing"
	"time"
)

func TestProbePointMixed(t *testing.T) {
	avg := metric.AggregatePoint{Count: 2, Value: 4.5}
	min, max := metric.AggregatePoint{Value: -1}, metric.AggregatePoint{Value: 10}
	p := probePoint(avg, metric.AggregatePoint{Count: 2, Value: 0.5}, min, max)
	if p.Value == nil || *p.Value != 10 || p.Loss == nil || *p.Loss != 50 || p.Approximate {
		t.Fatal(p)
	}
	p = probePoint(avg, metric.AggregatePoint{Count: 1}, min, max)
	if !p.Approximate || p.Value != nil || p.Loss != nil || p.Reason != "mixed_unknown_loss" {
		t.Fatal(p)
	}
}

func TestPrivateQueryBudget(t *testing.T) {
	q := historyRequest{Nodes: []string{"a", "b"}, Tasks: []uint{1, 2, 3, 4, 5}, Start: time.Now(), End: time.Now().Add(time.Hour), Limit: 1000}
	if !q.valid() {
		t.Fatal("exact point budget rejected")
	}
	q.Tasks = append(q.Tasks, 6)
	if q.valid() {
		t.Fatal("cross-product exceeded response budget")
	}
}
