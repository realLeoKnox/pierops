package agent

import (
	"encoding/json"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	"strings"
	"testing"
)

func TestHubRedactsLegacyAgentResponseBeforePendingDelivery(t *testing.T) {
	id := "test-redaction-request"
	response := make(chan v2.StartupConfigResult, 1)
	startupConfigMu.Lock()
	startupConfigPending[id] = startupConfigCall{uuid: "node-a", response: response}
	startupConfigMu.Unlock()
	defer func() { startupConfigMu.Lock(); delete(startupConfigPending, id); startupConfigMu.Unlock() }()
	result := v2.StartupConfigResult{RequestID: id, Config: map[string]any{"token": "test-only-legacy-secret", "auto_discovery_key": "test-only-shared-secret", "node_uuid": "node-a"}}
	if ResolveStartupConfig("node-b", result) {
		t.Fatal("different node resolved request")
	}
	if !ResolveStartupConfig("node-a", result) {
		t.Fatal("owner node response rejected")
	}
	got := <-response
	raw, err := json.Marshal(got.Config)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "test-only-legacy-secret") || strings.Contains(string(raw), "test-only-shared-secret") {
		t.Fatal("Hub delivered legacy credential to browser request")
	}
}
