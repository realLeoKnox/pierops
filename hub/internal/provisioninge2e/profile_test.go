package provisioninge2e

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func releaseProfileEnabled() bool { return os.Getenv("PIEROPS_RELEASE_PROFILE") == "1" }
func switchProfileAgent(t *testing.T, ctx context.Context, process **exec.Cmd, manifest string) {
	t.Helper()
	old := *process
	args := []string{}
	for i := 1; i < len(old.Args); i++ {
		if old.Args[i] == "--provisioning-manifest" {
			i++
			continue
		}
		args = append(args, old.Args[i])
	}
	if manifest != "" {
		args = append(args, "--provisioning-manifest", manifest)
	}
	old.Process.Signal(syscall.SIGTERM)
	if e := old.Wait(); e != nil {
		t.Fatal("profile Agent shutdown", e)
	}
	next := exec.CommandContext(ctx, old.Path, args...)
	next.Dir = old.Dir
	next.Env = old.Env
	next.Stdout = old.Stdout
	next.Stderr = old.Stderr
	if e := next.Start(); e != nil {
		t.Fatal(e)
	}
	*process = next
}

// This is an explicitly requested manual Linux measurement of an actual release
// Agent, not the race binary or an in-process model. Ordinary monitoring remains
// enabled in every mode; RSS is sampled, and CPU is the Agent's own counters.
func sampleReleaseAgent(t *testing.T, ctx context.Context, process *exec.Cmd, mode string, duration time.Duration) {
	t.Helper()
	if !releaseProfileEnabled() {
		return
	}
	hzRaw, e := exec.CommandContext(ctx, "getconf", "CLK_TCK").Output()
	if e != nil {
		t.Fatal(e)
	}
	hz, e := strconv.ParseFloat(strings.TrimSpace(string(hzRaw)), 64)
	if e != nil || hz <= 0 {
		t.Fatal("profile clock")
	}
	counters := func() (uint64, uint64) {
		raw, e := os.ReadFile(fmt.Sprintf("/proc/%d/stat", process.Process.Pid))
		if e != nil {
			t.Fatal(e)
		}
		fields := strings.Fields(string(raw)[strings.LastIndex(string(raw), ")")+1:])
		if len(fields) < 13 {
			t.Fatal("profile process counters")
		}
		user, e := strconv.ParseUint(fields[11], 10, 64)
		if e != nil {
			t.Fatal(e)
		}
		system, e := strconv.ParseUint(fields[12], 10, 64)
		if e != nil {
			t.Fatal(e)
		}
		raw, e = os.ReadFile(fmt.Sprintf("/proc/%d/status", process.Process.Pid))
		if e != nil {
			t.Fatal(e)
		}
		var rss uint64
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(line, "VmRSS:") {
				f := strings.Fields(line)
				rss, _ = strconv.ParseUint(f[1], 10, 64)
			}
		}
		return user + system, rss
	}
	// A short uniform settle window excludes process startup in all comparisons.
	time.Sleep(2 * time.Second)
	startCPU, _ := counters()
	start := time.Now()
	var peak uint64
	for time.Since(start) < duration {
		select {
		case <-ctx.Done():
			t.Fatal("release profile cancelled")
		case <-time.After(200 * time.Millisecond):
		}
		_, rss := counters()
		peak = max(peak, rss)
	}
	endCPU, lastRSS := counters()
	t.Logf("RELEASE_AGENT_PROFILE mode=%s wall_seconds=%.3f cpu_seconds=%.6f rss_last_kib=%d rss_sample_peak_kib=%d sample_interval_ms=200 build=nonrace_trimpath_stripped_agent_cgo_disabled", mode, time.Since(start).Seconds(), float64(endCPU-startCPU)/hz, lastRSS, peak)
}
