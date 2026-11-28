package docker

import (
	"bytes"
	"context"
	"encoding/binary"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func startMockDockerSocket(t *testing.T, handler http.Handler) string {
	t.Helper()
	// Use a short /tmp dir so Unix sun_path stays well under macOS's 104-byte limit.
	dir, err := os.MkdirTemp("/tmp", "dkr-")
	if err != nil {
		dir = t.TempDir()
	} else {
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
	}
	sockPath := filepath.Join(dir, "d.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix socket: %v", err)
	}
	srv := &http.Server{Handler: handler}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = ln.Close()
	})
	return sockPath
}

func muxLogFrame(stream byte, msg string) []byte {
	hdr := make([]byte, 8)
	hdr[0] = stream
	binary.BigEndian.PutUint32(hdr[4:8], uint32(len(msg)))
	return append(hdr, msg...)
}

func TestReadOnlyDockerAdapterOperations(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/version", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("non-GET method %s", r.Method)
		}
		_, _ = w.Write([]byte(`{"Version":"29.9.3","ApiVersion":"1.48","Os":"linux","Arch":"amd64"}`))
	})
	mux.HandleFunc("/info", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"Name":"node-1","Containers":3,"ContainersRunning":2,"ContainersPaused":0,"ContainersStopped":1,"Images":5}`))
	})
	mux.HandleFunc("/containers/json", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"Id":"abcdef1234567890","Names":["/web"],"Image":"nginx:alpine","State":"running","Status":"Up 2 hours","Created":1700000000,"Ports":[{"PrivatePort":80,"PublicPort":8080,"Type":"tcp"}]}]`))
	})
	mux.HandleFunc("/containers/abcdef123456/json", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"Id":"abcdef1234567890","Name":"/web","Created":"2026-11-28T00:00:00Z","RestartCount":1,"Config":{"Image":"nginx:alpine","Env":["SECRET_TOKEN=must-not-leak"],"Labels":{"app":"demo"}},"State":{"Status":"running","Running":true,"ExitCode":0},"Mounts":[{"Type":"volume","Source":"vol1","Destination":"/data","RW":true}],"NetworkSettings":{"Networks":{"bridge":{}}}}`))
	})
	mux.HandleFunc("/containers/abcdef123456/logs", func(w http.ResponseWriter, r *http.Request) {
		var buf bytes.Buffer
		buf.Write(muxLogFrame(1, "line-one\n"))
		buf.Write(muxLogFrame(2, "line-err\n"))
		_, _ = w.Write(buf.Bytes())
	})
	mux.HandleFunc("/containers/biglogs/logs", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("A"), MaxLogBytes+1024))
	})
	mux.HandleFunc("/containers/abcdef123456/stats", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"read":"2026-11-28T00:00:00Z","cpu_stats":{"cpu_usage":{"total_usage":2000},"system_cpu_usage":10000,"online_cpus":2},"precpu_stats":{"cpu_usage":{"total_usage":1000},"system_cpu_usage":5000},"memory_stats":{"usage":1048576,"limit":1073741824,"stats":{"cache":4096}},"networks":{"eth0":{"rx_bytes":100,"tx_bytes":200}},"pids_stats":{"current":4}}`))
	})

	sock := startMockDockerSocket(t, mux)
	adapter := NewAdapter(sock)
	ctx := context.Background()

	info, err := adapter.Info(ctx)
	if err != nil {
		t.Fatalf("Info failed: %v", err)
	}
	if info.EngineVersion != "29.9.3" || info.ContainersRunning != 2 || info.Images != 5 {
		t.Fatalf("unexpected info: %+v", info)
	}

	containers, err := adapter.ListContainers(ctx, true)
	if err != nil || len(containers) != 1 || containers[0].ShortID != "abcdef123456" || containers[0].Names[0] != "web" {
		t.Fatalf("unexpected containers: err=%v list=%+v", err, containers)
	}

	inspected, err := adapter.InspectContainer(ctx, "abcdef123456")
	if err != nil {
		t.Fatalf("InspectContainer failed: %v", err)
	}
	if inspected.Name != "web" || inspected.Image != "nginx:alpine" || len(inspected.Mounts) != 1 {
		t.Fatalf("unexpected inspect: %+v", inspected)
	}

	logs, err := adapter.ContainerLogs(ctx, "abcdef123456", 50, false)
	if err != nil {
		t.Fatalf("ContainerLogs failed: %v", err)
	}
	if logs.Truncated || logs.Output != "line-one\nline-err\n" {
		t.Fatalf("unexpected logs: %+v", logs)
	}

	bigLogs, err := adapter.ContainerLogs(ctx, "biglogs", 9999, false)
	if err != nil {
		t.Fatalf("big logs failed: %v", err)
	}
	if !bigLogs.Truncated || bigLogs.Tail != MaxLogTail || bigLogs.Bytes > MaxLogBytes {
		t.Fatalf("expected truncated logs capped at MaxLogBytes/MaxLogTail, got %+v", bigLogs)
	}

	stats, err := adapter.ContainerStats(ctx, "abcdef123456")
	if err != nil {
		t.Fatalf("ContainerStats failed: %v", err)
	}
	if stats.CPUPercent <= 0 || stats.MemoryUsage != 1048576 || stats.NetworkRx != 100 || stats.PIDs != 4 {
		t.Fatalf("unexpected stats: %+v", stats)
	}

	for _, badID := range []string{"", "../images/json", "abc/def", "id?force=1", "id with space"} {
		if _, err := adapter.InspectContainer(ctx, badID); err == nil {
			t.Fatalf("invalid container ID accepted: %q", badID)
		}
	}
}

func TestMissingSocketReturnsExplainableError(t *testing.T) {
	adapter := NewAdapter(filepath.Join(t.TempDir(), "missing.sock"))
	_, err := adapter.Info(context.Background())
	if err == nil || !strings.Contains(err.Error(), "docker socket unavailable") {
		t.Fatalf("expected explainable missing-socket error, got %v", err)
	}
}

func TestControlledDockerLifecycleOperations(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/containers/abcdef123456/start", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("expected POST for start, got %s", r.Method)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/containers/abcdef123456/stop", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Query().Get("t") != "10" {
			t.Errorf("unexpected stop request: %s %s", r.Method, r.URL.RawQuery)
		}
		w.WriteHeader(http.StatusNotModified)
	})
	mux.HandleFunc("/containers/abcdef123456/restart", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Query().Get("t") != "60" {
			t.Errorf("unexpected restart request: %s %s", r.Method, r.URL.RawQuery)
		}
		w.WriteHeader(http.StatusNoContent)
	})

	sock := startMockDockerSocket(t, mux)
	adapter := NewAdapter(sock)
	ctx := context.Background()

	res, err := adapter.StartContainer(ctx, "abcdef123456")
	if err != nil || res.Status != "ok" {
		t.Fatalf("StartContainer failed: err=%v res=%+v", err, res)
	}
	res, err = adapter.StopContainer(ctx, "abcdef123456", 0)
	if err != nil || res.Status != "not_modified" {
		t.Fatalf("StopContainer failed: err=%v res=%+v", err, res)
	}
	res, err = adapter.RestartContainer(ctx, "abcdef123456", 999)
	if err != nil || res.Status != "ok" {
		t.Fatalf("RestartContainer failed: err=%v res=%+v", err, res)
	}
	if _, err := adapter.StopContainer(ctx, "../escape", 5); err == nil {
		t.Fatal("invalid container id accepted by StopContainer")
	}
}
