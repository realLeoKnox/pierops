package fabric

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestHandoffDoesNotEmbedStorageOrFreeText(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	rows := []Overview{
		{NetworkID: 98761, Name: "private-network", Revision: 2, Members: 3, Remaining: 2, PlanRevision: 1,
			Evidence: &FabricSnapshot{ID: 98762, NetworkID: 98761, Revision: 2, Members: 3, Samples: 1, Payload: []byte("private-payload")},
			LastRun:  &PatrolRun{ID: 98763, NetworkID: 98761, Outcome: "private-error"}},
		{NetworkID: 2, Revision: 2, Members: 1, Evidence: &FabricSnapshot{NetworkID: 2, Revision: 1, Members: 1, Samples: 1}},
		{NetworkID: 3, Revision: 2, Members: 1, Evidence: &FabricSnapshot{NetworkID: 3, Revision: 2, Members: 1, Samples: 1}},
		{NetworkID: 4, Revision: 2, Members: 1, Evidence: &FabricSnapshot{NetworkID: 3, Revision: 2, Members: 1, Samples: 1}},
	}
	report := SummarizeOverview(now, rows)
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"private-", "network_id", "snapshot", "payload", "98761", "98762", "98763"} {
		if strings.Contains(string(raw), key) {
			t.Fatal("unexpected field in export", key)
		}
	}
	for i, want := range []string{"partial", "stale", "complete", "unknown"} {
		if report.Networks[i].Coverage != want || report.Networks[i].Index != i+1 {
			t.Fatal("coverage", i)
		}
	}
	if !report.Networks[0].StalePlan || report.Networks[0].LastOutcome != "unknown" {
		t.Fatal("unexpected plan state")
	}
}
