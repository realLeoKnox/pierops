package server

import (
	"testing"
	"time"
)

func TestMonitoringScheduleChangesWithoutCatchupBurst(t *testing.T) {
	var s monitoringSchedule
	now := time.Unix(100, 0)
	if !s.due(now, 10*time.Second, true) {
		t.Fatal("initial report")
	}
	if s.due(now.Add(time.Second), 10*time.Second, true) {
		t.Fatal("early")
	}
	if !s.due(now.Add(2*time.Second), 2*time.Second, true) {
		t.Fatal("new interval not applied")
	}
	if s.due(now.Add(2*time.Second), 2*time.Second, true) {
		t.Fatal("duplicate")
	}
	if s.due(now.Add(4*time.Second), 10*time.Second, true) {
		t.Fatal("base fallback not applied")
	}
	if !s.due(now.Add(60*time.Second), 10*time.Second, true) || s.due(now.Add(60*time.Second), 10*time.Second, true) {
		t.Fatal("missed report burst")
	}
}
