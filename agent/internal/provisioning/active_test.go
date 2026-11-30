//go:build unix

package provisioning

import (
	"bytes"
	"errors"
	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestActiveFenceLifecycleAndRollback(t *testing.T) {
	dir, v, key, now := receiverFixture(t)
	fence := t.TempDir()
	os.Chmod(fence, 0700)
	r, e := OpenProtectedReceiver(dir, fence, receiverNode, v, now, true)
	if e != nil {
		t.Fatal(e)
	}
	base := v2.MonitoringConfig{ReportIntervalSeconds: 9, BasicInfoMinutes: 8}
	if got, status := r.Effective(base, nil, nil, now); got != base || status != "local_base" {
		t.Fatal(got, status)
	}
	before, _ := os.ReadFile(filepath.Join(dir, "accepted.json"))
	if _, e = r.Accept(bytes.NewReader(receiverConfig(t, key, 0, now)), nil, []string{"file.write"}, now); e != nil {
		t.Fatal(e)
	}
	candidate, _ := os.ReadFile(filepath.Join(dir, "accepted.json"))
	if got, _ := r.Effective(base, nil, nil, now); got != base {
		t.Fatal("candidate implicitly active")
	}
	if e = r.Activate(nil, []string{"file.write"}, now); e != nil {
		t.Fatal(e)
	}
	active, _ := os.ReadFile(filepath.Join(dir, "active.json"))
	ledger, _ := os.ReadFile(filepath.Join(fence, "fence.json"))
	if e = r.Activate(nil, nil, now.Add(time.Second)); e != nil {
		t.Fatal(e)
	}
	same, _ := os.ReadFile(filepath.Join(fence, "fence.json"))
	if !bytes.Equal(ledger, same) {
		t.Fatal("duplicate activation wrote state")
	}
	if got, status := r.Effective(base, nil, nil, now); got.ReportIntervalSeconds != 3 || status != "active" {
		t.Fatal(got, status)
	}
	if p, e := r.Current(nil, []string{"file.write"}, now); e != nil || len(p.EffectiveCapabilities) != 0 {
		t.Fatal("capabilities widened", p, e)
	}
	r.Close()
	if plain, e := OpenReceiver(dir, receiverNode, v, now); e == nil {
		plain.Close()
		t.Fatal("unfenced bypass")
	}
	r, e = OpenProtectedReceiver(dir, fence, receiverNode, v, now, false)
	if e != nil {
		t.Fatal(e)
	}
	if got, _ := r.Effective(base, nil, nil, now); got.ReportIntervalSeconds != 3 {
		t.Fatal("restart lost active")
	}
	if _, e = r.Accept(bytes.NewReader(receiverConfig(t, key, 0, now)), nil, nil, now); e == nil {
		t.Fatal("replay")
	}
	if got, status := r.Effective(base, nil, nil, now.Add(61*time.Second)); got != base || status != "expired_or_invalid" {
		t.Fatal("expired overlay", got, status)
	}
	if status, e := r.Status(); e != nil || status.Revision != 1 {
		t.Fatal("expiry reset watermark")
	}
	r.Close()
	for name, mutate := range map[string]func(){
		"old_candidate":     func() { os.WriteFile(filepath.Join(dir, "accepted.json"), before, 0600) },
		"missing_active":    func() { os.Remove(filepath.Join(dir, "active.json")) },
		"missing_candidate": func() { os.Remove(filepath.Join(dir, "accepted.json")) },
		"old_full_snapshot": func() {
			os.WriteFile(filepath.Join(dir, "accepted.json"), before, 0600)
			os.Remove(filepath.Join(dir, "active.json"))
		},
		"missing_fence": func() { os.Remove(filepath.Join(fence, "fence.json")) },
	} {
		t.Run(name, func(t *testing.T) {
			os.WriteFile(filepath.Join(dir, "accepted.json"), candidate, 0600)
			os.WriteFile(filepath.Join(dir, "active.json"), active, 0600)
			os.WriteFile(filepath.Join(fence, "fence.json"), ledger, 0600)
			mutate()
			if r, e := OpenProtectedReceiver(dir, fence, receiverNode, v, now, false); e == nil {
				r.Close()
				t.Fatal("rollback silently adopted")
			}
		})
	}
}
func TestActiveFenceCrashBoundaries(t *testing.T) {
	for _, point := range []string{"before_rename", "after_rename"} {
		t.Run(point, func(t *testing.T) {
			dir, v, key, now := receiverFixture(t)
			fence := t.TempDir()
			os.Chmod(fence, 0700)
			r, e := OpenProtectedReceiver(dir, fence, receiverNode, v, now, true)
			if e != nil {
				t.Fatal(e)
			}
			if _, e = r.Accept(bytes.NewReader(receiverConfig(t, key, 0, now)), nil, nil, now); e != nil {
				t.Fatal(e)
			}
			r.disk.hook = func(at string) error {
				if at == point {
					return errors.New("simulated power loss")
				}
				return nil
			}
			if e = r.Activate(nil, nil, now); e == nil {
				t.Fatal("fault not reached")
			}
			r.Close()
			recovered, e := OpenProtectedReceiver(dir, fence, receiverNode, v, now, false)
			if point == "before_rename" {
				if e == nil {
					recovered.Close()
					t.Fatal("pending old state auto-aborted")
				}
				return
			}
			if e != nil {
				t.Fatal("forward recovery", e)
			}
			defer recovered.Close()
			if got, status := recovered.Effective(v2.MonitoringConfig{}, nil, nil, now); status != "active" || got.ReportIntervalSeconds != 3 {
				t.Fatal(got, status)
			}
		})
	}
}
func TestActiveRuntimeDeletionFailsToBase(t *testing.T) {
	dir, v, key, now := receiverFixture(t)
	fence := t.TempDir()
	os.Chmod(fence, 0700)
	r, e := OpenProtectedReceiver(dir, fence, receiverNode, v, now, true)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	r.Accept(bytes.NewReader(receiverConfig(t, key, 0, now)), nil, nil, now)
	if e = r.Activate(nil, nil, now); e != nil {
		t.Fatal(e)
	}
	os.Remove(filepath.Join(fence, "fence.json"))
	base := v2.MonitoringConfig{ReportIntervalSeconds: 11, BasicInfoMinutes: 4}
	if got, status := r.Effective(base, nil, nil, now); got != base || status != "recovery_required" {
		t.Fatal(got, status)
	}
	if _, e = r.Status(); e == nil {
		t.Fatal("poisoned receiver still ACKs")
	}
}

func TestActiveRejectedSuccessorKeepsValidOverlay(t *testing.T) {
	dir, v, key, now := receiverFixture(t)
	fence := t.TempDir()
	os.Chmod(fence, 0700)
	r, e := OpenProtectedReceiver(dir, fence, receiverNode, v, now, true)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	if _, e = r.Accept(bytes.NewReader(receiverConfig(t, key, 0, now)), nil, nil, now); e != nil {
		t.Fatal(e)
	}
	if e = r.Activate(nil, nil, now); e != nil {
		t.Fatal(e)
	}
	bad := receiverConfig(t, key, 1, now)
	bad[len(bad)-4] ^= 1
	if _, e = r.Accept(bytes.NewReader(bad), nil, nil, now); e == nil {
		t.Fatal("bad signed successor")
	}
	if got, status := r.Effective(v2.MonitoringConfig{}, nil, nil, now); status != "active" || got.ReportIntervalSeconds != 3 {
		t.Fatal("last known good lost", got, status)
	}
	p, e := r.Current([]string{"file.write"}, []string{"file.write"}, now)
	if e != nil || len(p.EffectiveCapabilities) != 1 {
		t.Fatal(p, e)
	}
	p, e = r.Current(nil, []string{"file.write"}, now)
	if e != nil || len(p.EffectiveCapabilities) != 0 {
		t.Fatal("local policy not rechecked")
	}
	// Candidate 2 is durable; failed activation must retain watermark and old
	// active state. Simulate expired candidate without changing old live config.
	raw := receiverConfig(t, key, 1, now.Add(time.Second))
	if _, e = r.Accept(bytes.NewReader(raw), nil, nil, now.Add(time.Second)); e != nil {
		t.Fatal(e)
	}
	if e = r.Activate([]string{"not-a-capability"}, nil, now.Add(time.Second)); e == nil {
		t.Fatal("invalid local policy should reject application")
	}
	if status, e := r.Status(); e != nil || status.Revision != 2 {
		t.Fatal("apply failure discarded candidate")
	}
	if got, status := r.Effective(v2.MonitoringConfig{}, nil, nil, now.Add(time.Second)); status != "active" || got.ReportIntervalSeconds != 3 {
		t.Fatal("old active overlay lost")
	}
}

func TestActiveExternalFenceWriteBoundaries(t *testing.T) {
	for _, phase := range []string{"pending_before", "pending_after", "commit_before", "commit_after"} {
		t.Run(phase, func(t *testing.T) {
			dir, v, key, now := receiverFixture(t)
			fence := t.TempDir()
			os.Chmod(fence, 0700)
			r, e := OpenProtectedReceiver(dir, fence, receiverNode, v, now, true)
			if e != nil {
				t.Fatal(e)
			}
			if _, e = r.Accept(bytes.NewReader(receiverConfig(t, key, 0, now)), nil, nil, now); e != nil {
				t.Fatal(e)
			}
			writes := 0
			r.fence.disk.hook = func(at string) error {
				if at == "before_rename" {
					writes++
				}
				wanted := 1
				if phase == "commit_before" || phase == "commit_after" {
					wanted = 2
				}
				point := "before_rename"
				if phase == "pending_after" || phase == "commit_after" {
					point = "after_rename"
				}
				if writes == wanted && at == point {
					return errors.New("external fsync/rename failure")
				}
				return nil
			}
			if e = r.Activate(nil, nil, now); e == nil {
				t.Fatal("fault not reached")
			}
			r.Close()
			recovered, e := OpenProtectedReceiver(dir, fence, receiverNode, v, now, false)
			if phase == "pending_after" {
				if e == nil {
					recovered.Close()
					t.Fatal("pending old state automatically cleared")
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			defer recovered.Close()
			_, status := recovered.Effective(v2.MonitoringConfig{}, nil, nil, now)
			if phase == "pending_before" && status != "local_base" {
				t.Fatal("uncommitted active leaked")
			}
			if phase != "pending_before" && status != "active" {
				t.Fatal("durable active not forward recovered")
			}
		})
	}
}

func TestActivitySnapshotSeparatesCandidateActiveAndExpiry(t *testing.T) {
	dir, v, key, now := receiverFixture(t)
	fence := t.TempDir()
	os.Chmod(fence, 0700)
	r, e := OpenProtectedReceiver(dir, fence, receiverNode, v, now, true)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	base := v2.EffectiveMonitoring{ReportSeconds: 7.5, BasicMinutes: 3}
	if _, e = r.ActivitySnapshot(base, nil, nil, now); e == nil {
		t.Fatal("invented candidate")
	}
	if _, e = r.Accept(bytes.NewReader(receiverConfig(t, key, 0, now)), nil, nil, now); e != nil {
		t.Fatal(e)
	}
	a, e := r.ActivitySnapshot(base, nil, nil, now)
	if e != nil || a.ApplyStatus != "accepted_not_applied" || a.Effective != base {
		t.Fatal(a, e)
	}
	if e = r.Activate(nil, nil, now); e != nil {
		t.Fatal(e)
	}
	a, e = r.ActivitySnapshot(base, nil, nil, now)
	if e != nil || a.ApplyStatus != "active" || a.ActiveRevision != 1 || a.Effective.ReportSeconds != 3 || a.ActiveDigest == "" {
		t.Fatal(a, e)
	}
	r.mu.Lock()
	r.historyRecovery = true
	r.mu.Unlock()
	history, e := r.ActivitySnapshot(base, nil, nil, now)
	if e != nil || history.ApplyStatus != "recovery_required" || history.FailureCode != "history_recovery_required" || history.Effective.ReportSeconds != 3 {
		t.Fatal("valid LKG lost during history gap", history, e)
	}
	if effective, status := r.Effective(v2.MonitoringConfig{ReportIntervalSeconds: 7, BasicInfoMinutes: 3}, nil, nil, now); status != "active" || effective.ReportIntervalSeconds != 3 {
		t.Fatal("history gap incorrectly invalidated valid LKG")
	}
	r.mu.Lock()
	r.historyRecovery = false
	r.mu.Unlock()
	a, e = r.ActivitySnapshot(base, nil, nil, now.Add(61*time.Second))
	if e != nil || a.ApplyStatus != "expired" || a.Effective != base || a.AcceptedRevision != 1 {
		t.Fatal(a, e)
	}
	os.Remove(filepath.Join(fence, "fence.json"))
	a, e = r.ActivitySnapshot(base, nil, nil, now.Add(62*time.Second))
	if e != nil || a.ApplyStatus != "recovery_required" || a.FailureCode != "local_state_unverifiable" || a.Effective != base {
		t.Fatal(a, e)
	}
}
