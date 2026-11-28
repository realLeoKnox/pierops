// Package docker provides a strictly read-only adapter to the local Docker
// Engine Unix socket. It never proxies arbitrary URLs or HTTP methods and
// deliberately omits container environment variables from inspect output.
package docker

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultSocketPath = "/var/run/docker.sock"
	MaxContainers     = 500
	DefaultLogTail    = 100
	MaxLogTail        = 500
	MaxLogBytes       = 64 * 1024
	maxJSONBytes      = 4 * 1024 * 1024
)

var validContainerID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

type Adapter struct {
	socketPath string
	client     *http.Client
}

type EngineInfo struct {
	EngineVersion     string `json:"engine_version"`
	APIVersion        string `json:"api_version"`
	OS                string `json:"os"`
	Arch              string `json:"arch"`
	ServerName        string `json:"server_name"`
	ContainersTotal   int    `json:"containers_total"`
	ContainersRunning int    `json:"containers_running"`
	ContainersPaused  int    `json:"containers_paused"`
	ContainersStopped int    `json:"containers_stopped"`
	Images            int    `json:"images"`
}

type PortBinding struct {
	IP          string `json:"ip,omitempty"`
	PrivatePort uint16 `json:"private_port"`
	PublicPort  uint16 `json:"public_port,omitempty"`
	Type        string `json:"type"`
}

type ContainerSummary struct {
	ID      string        `json:"id"`
	ShortID string        `json:"short_id"`
	Names   []string      `json:"names"`
	Image   string        `json:"image"`
	State   string        `json:"state"`
	Status  string        `json:"status"`
	Created int64         `json:"created"`
	Ports   []PortBinding `json:"ports,omitempty"`
}

type ContainerMount struct {
	Type        string `json:"type"`
	Source      string `json:"source"`
	Destination string `json:"destination"`
	RW          bool   `json:"rw"`
}

type ContainerInspect struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Image        string            `json:"image"`
	Created      string            `json:"created"`
	State        string            `json:"state"`
	Running      bool              `json:"running"`
	StartedAt    string            `json:"started_at,omitempty"`
	FinishedAt   string            `json:"finished_at,omitempty"`
	ExitCode     int               `json:"exit_code"`
	RestartCount int               `json:"restart_count"`
	HealthStatus string            `json:"health_status,omitempty"`
	Mounts       []ContainerMount  `json:"mounts,omitempty"`
	Networks     []string          `json:"networks,omitempty"`
	Labels       map[string]string `json:"labels,omitempty"`
}

type ContainerLogs struct {
	ID        string `json:"id"`
	Tail      int    `json:"tail"`
	Bytes     int    `json:"bytes"`
	Truncated bool   `json:"truncated"`
	Output    string `json:"output"`
}

type ContainerStats struct {
	ID           string  `json:"id"`
	ReadAt       string  `json:"read_at,omitempty"`
	CPUPercent   float64 `json:"cpu_percent"`
	MemoryUsage  uint64  `json:"memory_usage"`
	MemoryLimit  uint64  `json:"memory_limit"`
	NetworkRx    uint64  `json:"network_rx"`
	NetworkTx    uint64  `json:"network_tx"`
	PIDs         uint64  `json:"pids"`
	OnlineCPUs   uint32  `json:"online_cpus"`
	MemoryCached uint64  `json:"memory_cached,omitempty"`
}

type ContainerActionResult struct {
	ID     string `json:"id"`
	Action string `json:"action"`
	Status string `json:"status"`
}

func NewAdapter(socketPath string) *Adapter {
	path := strings.TrimSpace(socketPath)
	if path == "" {
		path = DefaultSocketPath
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", path)
		},
		DisableCompression: false,
	}
	return &Adapter{
		socketPath: path,
		client: &http.Client{
			Transport: transport,
			Timeout:   20 * time.Second,
		},
	}
}

func (a *Adapter) SocketPath() string {
	return a.socketPath
}

func (a *Adapter) doGet(ctx context.Context, endpointPath string, query url.Values) (*http.Response, error) {
	if _, err := os.Stat(a.socketPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("docker socket unavailable: %s does not exist (is Docker installed and running?)", a.socketPath)
		}
		if errors.Is(err, os.ErrPermission) {
			return nil, fmt.Errorf("docker socket permission denied: %s (check agent user permissions)", a.socketPath)
		}
		return nil, fmt.Errorf("docker socket check failed: %w", err)
	}
	u := "http://docker" + endpointPath
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := a.client.Do(req)
	if err != nil {
		if errors.Is(err, os.ErrPermission) || strings.Contains(strings.ToLower(err.Error()), "permission denied") {
			return nil, fmt.Errorf("docker socket permission denied: %s (check agent user permissions)", a.socketPath)
		}
		return nil, fmt.Errorf("docker daemon unavailable on %s: %v", a.socketPath, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer resp.Body.Close()
		msg := readDockerError(resp.Body)
		if msg != "" {
			return nil, fmt.Errorf("docker engine returned %d: %s", resp.StatusCode, msg)
		}
		return nil, fmt.Errorf("docker engine returned status %d", resp.StatusCode)
	}
	return resp, nil
}

func readDockerError(r io.Reader) string {
	raw, _ := io.ReadAll(io.LimitReader(r, 2048))
	var payload struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &payload) == nil && strings.TrimSpace(payload.Message) != "" {
		return strings.TrimSpace(payload.Message)
	}
	return strings.TrimSpace(string(raw))
}

func validateContainerID(id string) (string, error) {
	trimmed := strings.TrimSpace(id)
	if !validContainerID.MatchString(trimmed) {
		return "", errors.New("invalid container identifier")
	}
	return trimmed, nil
}

func (a *Adapter) Info(ctx context.Context) (*EngineInfo, error) {
	var ver struct {
		Version    string `json:"Version"`
		APIVersion string `json:"ApiVersion"`
		Os         string `json:"Os"`
		Arch       string `json:"Arch"`
	}
	if err := a.getJSON(ctx, "/version", nil, &ver); err != nil {
		return nil, err
	}
	var info struct {
		Name              string `json:"Name"`
		Containers        int    `json:"Containers"`
		ContainersRunning int    `json:"ContainersRunning"`
		ContainersPaused  int    `json:"ContainersPaused"`
		ContainersStopped int    `json:"ContainersStopped"`
		Images            int    `json:"Images"`
	}
	if err := a.getJSON(ctx, "/info", nil, &info); err != nil {
		return nil, err
	}
	return &EngineInfo{
		EngineVersion:     ver.Version,
		APIVersion:        ver.APIVersion,
		OS:                ver.Os,
		Arch:              ver.Arch,
		ServerName:        info.Name,
		ContainersTotal:   info.Containers,
		ContainersRunning: info.ContainersRunning,
		ContainersPaused:  info.ContainersPaused,
		ContainersStopped: info.ContainersStopped,
		Images:            info.Images,
	}, nil
}

func (a *Adapter) ListContainers(ctx context.Context, all bool) ([]ContainerSummary, error) {
	q := url.Values{}
	if all {
		q.Set("all", "1")
	}
	var raw []struct {
		ID      string   `json:"Id"`
		Names   []string `json:"Names"`
		Image   string   `json:"Image"`
		State   string   `json:"State"`
		Status  string   `json:"Status"`
		Created int64    `json:"Created"`
		Ports   []struct {
			IP          string `json:"IP"`
			PrivatePort uint16 `json:"PrivatePort"`
			PublicPort  uint16 `json:"PublicPort"`
			Type        string `json:"Type"`
		} `json:"Ports"`
	}
	if err := a.getJSON(ctx, "/containers/json", q, &raw); err != nil {
		return nil, err
	}
	if len(raw) > MaxContainers {
		raw = raw[:MaxContainers]
	}
	out := make([]ContainerSummary, 0, len(raw))
	for _, c := range raw {
		short := c.ID
		if len(short) > 12 {
			short = short[:12]
		}
		names := make([]string, 0, len(c.Names))
		for _, n := range c.Names {
			names = append(names, strings.TrimPrefix(n, "/"))
		}
		ports := make([]PortBinding, 0, len(c.Ports))
		for _, p := range c.Ports {
			ports = append(ports, PortBinding{
				IP:          p.IP,
				PrivatePort: p.PrivatePort,
				PublicPort:  p.PublicPort,
				Type:        p.Type,
			})
		}
		out = append(out, ContainerSummary{
			ID:      c.ID,
			ShortID: short,
			Names:   names,
			Image:   c.Image,
			State:   c.State,
			Status:  c.Status,
			Created: c.Created,
			Ports:   ports,
		})
	}
	return out, nil
}

func (a *Adapter) InspectContainer(ctx context.Context, id string) (*ContainerInspect, error) {
	cleanID, err := validateContainerID(id)
	if err != nil {
		return nil, err
	}
	var raw struct {
		ID           string `json:"Id"`
		Name         string `json:"Name"`
		Created      string `json:"Created"`
		RestartCount int    `json:"RestartCount"`
		Config       struct {
			Image  string            `json:"Image"`
			Labels map[string]string `json:"Labels"`
		} `json:"Config"`
		State struct {
			Status     string `json:"Status"`
			Running    bool   `json:"Running"`
			ExitCode   int    `json:"ExitCode"`
			StartedAt  string `json:"StartedAt"`
			FinishedAt string `json:"FinishedAt"`
			Health     *struct {
				Status string `json:"Status"`
			} `json:"Health"`
		} `json:"State"`
		Mounts []struct {
			Type        string `json:"Type"`
			Source      string `json:"Source"`
			Destination string `json:"Destination"`
			RW          bool   `json:"RW"`
		} `json:"Mounts"`
		NetworkSettings struct {
			Networks map[string]json.RawMessage `json:"Networks"`
		} `json:"NetworkSettings"`
	}
	if err := a.getJSON(ctx, "/containers/"+cleanID+"/json", nil, &raw); err != nil {
		return nil, err
	}
	mounts := make([]ContainerMount, 0, len(raw.Mounts))
	for _, m := range raw.Mounts {
		mounts = append(mounts, ContainerMount{
			Type:        m.Type,
			Source:      m.Source,
			Destination: m.Destination,
			RW:          m.RW,
		})
	}
	networks := make([]string, 0, len(raw.NetworkSettings.Networks))
	for name := range raw.NetworkSettings.Networks {
		networks = append(networks, name)
	}
	health := ""
	if raw.State.Health != nil {
		health = raw.State.Health.Status
	}
	return &ContainerInspect{
		ID:           raw.ID,
		Name:         strings.TrimPrefix(raw.Name, "/"),
		Image:        raw.Config.Image,
		Created:      raw.Created,
		State:        raw.State.Status,
		Running:      raw.State.Running,
		StartedAt:    raw.State.StartedAt,
		FinishedAt:   raw.State.FinishedAt,
		ExitCode:     raw.State.ExitCode,
		RestartCount: raw.RestartCount,
		HealthStatus: health,
		Mounts:       mounts,
		Networks:     networks,
		Labels:       raw.Config.Labels,
	}, nil
}

func (a *Adapter) ContainerLogs(ctx context.Context, id string, tail int, timestamps bool) (*ContainerLogs, error) {
	cleanID, err := validateContainerID(id)
	if err != nil {
		return nil, err
	}
	if tail <= 0 {
		tail = DefaultLogTail
	}
	if tail > MaxLogTail {
		tail = MaxLogTail
	}
	q := url.Values{}
	q.Set("stdout", "1")
	q.Set("stderr", "1")
	q.Set("tail", strconv.Itoa(tail))
	if timestamps {
		q.Set("timestamps", "1")
	}
	resp, err := a.doGet(ctx, "/containers/"+cleanID+"/logs", q)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	// Read up to MaxLogBytes+1 to detect truncation without unbounded memory.
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxLogBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read container logs: %w", err)
	}
	truncated := len(raw) > MaxLogBytes
	if truncated {
		raw = raw[:MaxLogBytes]
	}
	decoded := demuxDockerLogs(raw)
	return &ContainerLogs{
		ID:        cleanID,
		Tail:      tail,
		Bytes:     len(decoded),
		Truncated: truncated,
		Output:    string(decoded),
	}, nil
}

// demuxDockerLogs strips Docker's 8-byte multiplexed stream headers when
// present (non-TTY containers), falling back to raw output for TTY containers.
func demuxDockerLogs(raw []byte) []byte {
	if len(raw) < 8 {
		return raw
	}
	var out bytes.Buffer
	pos := 0
	frames := 0
	for pos+8 <= len(raw) {
		streamType := raw[pos]
		if (streamType != 1 && streamType != 2) || raw[pos+1] != 0 || raw[pos+2] != 0 || raw[pos+3] != 0 {
			if frames == 0 {
				return raw
			}
			out.Write(raw[pos:])
			return out.Bytes()
		}
		frameLen := int(binary.BigEndian.Uint32(raw[pos+4 : pos+8]))
		pos += 8
		if frameLen < 0 {
			return raw
		}
		if pos+frameLen > len(raw) {
			out.Write(raw[pos:])
			return out.Bytes()
		}
		out.Write(raw[pos : pos+frameLen])
		pos += frameLen
		frames++
	}
	if pos < len(raw) {
		out.Write(raw[pos:])
	}
	return out.Bytes()
}

func (a *Adapter) ContainerStats(ctx context.Context, id string) (*ContainerStats, error) {
	cleanID, err := validateContainerID(id)
	if err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Set("stream", "false")
	var raw struct {
		Read     string `json:"read"`
		CPUStats struct {
			CPUUsage struct {
				TotalUsage uint64 `json:"total_usage"`
			} `json:"cpu_usage"`
			SystemCPUUsage uint64 `json:"system_cpu_usage"`
			OnlineCPUs     uint32 `json:"online_cpus"`
		} `json:"cpu_stats"`
		PreCPUStats struct {
			CPUUsage struct {
				TotalUsage uint64 `json:"total_usage"`
			} `json:"cpu_usage"`
			SystemCPUUsage uint64 `json:"system_cpu_usage"`
		} `json:"precpu_stats"`
		MemoryStats struct {
			Usage uint64            `json:"usage"`
			Limit uint64            `json:"limit"`
			Stats map[string]uint64 `json:"stats"`
		} `json:"memory_stats"`
		Networks map[string]struct {
			RxBytes uint64 `json:"rx_bytes"`
			TxBytes uint64 `json:"tx_bytes"`
		} `json:"networks"`
		PIDsStats struct {
			Current uint64 `json:"current"`
		} `json:"pids_stats"`
	}
	if err := a.getJSON(ctx, "/containers/"+cleanID+"/stats", q, &raw); err != nil {
		return nil, err
	}
	cpuPercent := 0.0
	cpuDelta := float64(raw.CPUStats.CPUUsage.TotalUsage) - float64(raw.PreCPUStats.CPUUsage.TotalUsage)
	systemDelta := float64(raw.CPUStats.SystemCPUUsage) - float64(raw.PreCPUStats.SystemCPUUsage)
	if systemDelta > 0 && cpuDelta > 0 {
		cpus := float64(raw.CPUStats.OnlineCPUs)
		if cpus <= 0 {
			cpus = 1
		}
		cpuPercent = (cpuDelta / systemDelta) * cpus * 100.0
	}
	var rx, tx uint64
	for _, n := range raw.Networks {
		rx += n.RxBytes
		tx += n.TxBytes
	}
	cached := raw.MemoryStats.Stats["cache"]
	if cached == 0 {
		cached = raw.MemoryStats.Stats["inactive_file"]
	}
	return &ContainerStats{
		ID:           cleanID,
		ReadAt:       raw.Read,
		CPUPercent:   cpuPercent,
		MemoryUsage:  raw.MemoryStats.Usage,
		MemoryLimit:  raw.MemoryStats.Limit,
		MemoryCached: cached,
		NetworkRx:    rx,
		NetworkTx:    tx,
		PIDs:         raw.PIDsStats.Current,
		OnlineCPUs:   raw.CPUStats.OnlineCPUs,
	}, nil
}

func (a *Adapter) getJSON(ctx context.Context, endpointPath string, query url.Values, target any) error {
	resp, err := a.doGet(ctx, endpointPath, query)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	limited := io.LimitReader(resp.Body, maxJSONBytes)
	if err := json.NewDecoder(limited).Decode(target); err != nil {
		return fmt.Errorf("decode docker response: %w", err)
	}
	return nil
}

func clampLifecycleTimeout(seconds int) int {
	if seconds <= 0 {
		return 10
	}
	if seconds > 60 {
		return 60
	}
	return seconds
}

func (a *Adapter) doLifecyclePost(ctx context.Context, action, id string, query url.Values) (*ContainerActionResult, error) {
	cleanID, err := validateContainerID(id)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(a.socketPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("docker socket unavailable: %s does not exist (is Docker installed and running?)", a.socketPath)
		}
		if errors.Is(err, os.ErrPermission) {
			return nil, fmt.Errorf("docker socket permission denied: %s (check agent user permissions)", a.socketPath)
		}
		return nil, fmt.Errorf("docker socket check failed: %w", err)
	}
	u := "http://docker/containers/" + cleanID + "/" + action
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := a.client.Do(req)
	if err != nil {
		if errors.Is(err, os.ErrPermission) || strings.Contains(strings.ToLower(err.Error()), "permission denied") {
			return nil, fmt.Errorf("docker socket permission denied: %s (check agent user permissions)", a.socketPath)
		}
		return nil, fmt.Errorf("docker daemon unavailable on %s: %v", a.socketPath, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		return &ContainerActionResult{ID: cleanID, Action: action, Status: "not_modified"}, nil
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return &ContainerActionResult{ID: cleanID, Action: action, Status: "ok"}, nil
	}
	msg := readDockerError(resp.Body)
	if msg != "" {
		return nil, fmt.Errorf("docker engine returned %d: %s", resp.StatusCode, msg)
	}
	return nil, fmt.Errorf("docker engine returned status %d", resp.StatusCode)
}

func (a *Adapter) StartContainer(ctx context.Context, id string) (*ContainerActionResult, error) {
	return a.doLifecyclePost(ctx, "start", id, nil)
}

func (a *Adapter) StopContainer(ctx context.Context, id string, timeoutSec int) (*ContainerActionResult, error) {
	q := url.Values{}
	q.Set("t", strconv.Itoa(clampLifecycleTimeout(timeoutSec)))
	return a.doLifecyclePost(ctx, "stop", id, q)
}

func (a *Adapter) RestartContainer(ctx context.Context, id string, timeoutSec int) (*ContainerActionResult, error) {
	q := url.Values{}
	q.Set("t", strconv.Itoa(clampLifecycleTimeout(timeoutSec)))
	return a.doLifecyclePost(ctx, "restart", id, q)
}
