package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/komari-monitor/komari-agent/dnsresolver"
	"github.com/komari-monitor/komari-agent/internal/wireguard"
	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
)

// HandleFabricOperation executes a read-only PierOps Fabric discovery request
// and posts the sanitized result back to Hub.
func HandleFabricOperation(op v2.FabricOperation) {
	result := executeFabricOperation(op)
	postFabricResult(result)
}

func executeFabricOperation(op v2.FabricOperation) v2.FabricResult {
	res := v2.FabricResult{
		UUID:      op.UUID,
		RequestID: op.RequestID,
	}
	action := v2.FabricAction(op.Op)
	if action != "network.read" {
		res.Error = "unsupported or forbidden fabric operation rejected"
		return res
	}
	if !flags.Allows(action) {
		res.Error = "fabric capability " + action + " is disabled by local policy"
		return res
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	report := wireguard.Discover(ctx)
	encoded, err := json.Marshal(report)
	if err != nil {
		res.Error = "failed to encode fabric discovery result"
		return res
	}
	res.OK = true
	res.Result = encoded
	return res
}

func postFabricResult(result v2.FabricResult) {
	endpoint := strings.TrimSuffix(flags.Endpoint, "/") +
		"/api/clients/v2/rpc?token=" + flags.Token
	body := v2.NewRequest(nil, v2.MethodAgentFabricResult, result)
	client := dnsresolver.GetHTTPClientWithPreference(30*time.Second, flags.PreferIPVersion)
	const maxAttempts = 3
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			log.Printf("failed to create fabric result request: %v", err)
			return
		}
		req.Header.Set("Content-Type", "application/json")
		response, err := client.Do(req)
		if response != nil {
			_, _ = io.Copy(io.Discard, response.Body)
			_ = response.Body.Close()
		}
		if err == nil && response != nil && response.StatusCode >= 200 && response.StatusCode < 300 {
			return
		}
		if response != nil && response.StatusCode >= 400 && response.StatusCode < 500 {
			log.Printf("fabric result endpoint returned %s", response.Status)
			return
		}
		time.Sleep(time.Duration(attempt) * 200 * time.Millisecond)
	}
}
