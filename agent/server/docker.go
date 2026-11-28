package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/komari-monitor/komari-agent/dnsresolver"
	localdocker "github.com/komari-monitor/komari-agent/internal/docker"
	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
)

var (
	dockerAdapterMu sync.RWMutex
	dockerAdapter   = localdocker.NewAdapter(localdocker.DefaultSocketPath)
)

// ConfigureDocker sets the local Docker Engine socket path used by the
// read-only Docker adapter.
func ConfigureDocker(socketPath string) {
	dockerAdapterMu.Lock()
	dockerAdapter = localdocker.NewAdapter(socketPath)
	dockerAdapterMu.Unlock()
}

func currentDockerAdapter() *localdocker.Adapter {
	dockerAdapterMu.RLock()
	defer dockerAdapterMu.RUnlock()
	if dockerAdapter == nil {
		return localdocker.NewAdapter(localdocker.DefaultSocketPath)
	}
	return dockerAdapter
}

// HandleDockerOperation runs one read-only Docker inspection operation and
// posts the structured result back to Hub.
func HandleDockerOperation(op v2.DockerOperation) {
	result := executeDockerOperation(op)
	postDockerResult(result)
}

func executeDockerOperation(op v2.DockerOperation) v2.DockerResult {
	res := v2.DockerResult{
		UUID:      op.UUID,
		RequestID: op.RequestID,
	}
	action := v2.DockerAction(op.Op)
	if action == "" {
		res.Error = "unsupported or forbidden docker operation rejected"
		return res
	}
	if !flags.Allows(action) {
		res.Error = "docker capability " + action + " is disabled by local policy"
		return res
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	adapter := currentDockerAdapter()
	var (
		payload any
		err     error
	)
	switch op.Op {
	case "info":
		payload, err = adapter.Info(ctx)
	case "containers":
		payload, err = adapter.ListContainers(ctx, dockerArgBool(op.Args, "all", true))
	case "inspect":
		payload, err = adapter.InspectContainer(ctx, dockerArgString(op.Args, "id"))
	case "logs":
		payload, err = adapter.ContainerLogs(
			ctx,
			dockerArgString(op.Args, "id"),
			dockerArgInt(op.Args, "tail", localdocker.DefaultLogTail),
			dockerArgBool(op.Args, "timestamps", false),
		)
	case "stats":
		payload, err = adapter.ContainerStats(ctx, dockerArgString(op.Args, "id"))
	case "start":
		payload, err = adapter.StartContainer(ctx, dockerArgString(op.Args, "id"))
	case "stop":
		payload, err = adapter.StopContainer(ctx, dockerArgString(op.Args, "id"), dockerArgInt(op.Args, "timeout", 10))
	case "restart":
		payload, err = adapter.RestartContainer(ctx, dockerArgString(op.Args, "id"), dockerArgInt(op.Args, "timeout", 10))
	default:
		err = errors.New("unsupported docker operation")
	}
	if err != nil {
		res.Error = err.Error()
		return res
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		res.Error = "failed to encode docker result"
		return res
	}
	res.OK = true
	res.Result = encoded
	return res
}

func dockerArgString(args map[string]any, key string) string {
	if args == nil {
		return ""
	}
	if s, ok := args[key].(string); ok {
		return s
	}
	return ""
}

func dockerArgBool(args map[string]any, key string, fallback bool) bool {
	if args == nil {
		return fallback
	}
	if b, ok := args[key].(bool); ok {
		return b
	}
	return fallback
}

func dockerArgInt(args map[string]any, key string, fallback int) int {
	if args == nil {
		return fallback
	}
	switch v := args[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	}
	return fallback
}

func postDockerResult(result v2.DockerResult) {
	endpoint := strings.TrimSuffix(flags.Endpoint, "/") +
		"/api/clients/v2/rpc?token=" + flags.Token
	body := v2.NewRequest(nil, v2.MethodAgentDockerResult, result)
	client := dnsresolver.GetHTTPClientWithPreference(30*time.Second, flags.PreferIPVersion)
	const maxAttempts = 3
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			log.Printf("failed to create docker result request: %v", err)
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
			log.Printf("docker result endpoint returned %s", response.Status)
			return
		}
		time.Sleep(time.Duration(attempt) * 200 * time.Millisecond)
	}
}
