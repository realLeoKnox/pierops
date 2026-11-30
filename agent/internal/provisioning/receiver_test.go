//go:build unix

package provisioning

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
)

const receiverNode = "11111111-1111-4111-8111-111111111111"

func receiverFixture(t *testing.T) (string, *Verifier, ed25519.PrivateKey, time.Time) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{41}, 32))
	v, err := NewVerifier(key.Public().(ed25519.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	return dir, v, key, time.Unix(1000, 0)
}

func receiverConfig(t *testing.T, key ed25519.PrivateKey, base uint64, now time.Time) []byte {
	t.Helper()
	p := v2.ConfigProposal{SchemaVersion: 1, NodeUUID: receiverNode, BaseRevision: base, Revision: base + 1, IssuedAt: now.Unix(), ExpiresAt: now.Add(time.Minute).Unix(), Monitoring: v2.MonitoringConfig{ReportIntervalSeconds: 3, BasicInfoMinutes: 5}, RequestedCapabilities: []string{"file.write"}}
	e, err := v2.SignConfig(p, receiverNode, base, now, key)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestReceiverRestartWatermarkAndPolicy(t *testing.T) {
	dir, v, key, now := receiverFixture(t)
	if _, err := OpenReceiver(dir, receiverNode, v, now); err == nil {
		t.Fatal("missing state silently initialized")
	}
	r, err := InitializeReceiver(dir, receiverNode, v, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenReceiver(dir, receiverNode, v, now); err == nil {
		t.Fatal("concurrent receiver acquired lock")
	}
	raw := receiverConfig(t, key, 0, now)
	p, err := r.Accept(bytes.NewReader(raw), nil, []string{"file.write"}, now)
	if err != nil || p.ApplySupported || !p.SignatureVerified || p.Mode != "accepted_candidate_only" || len(p.EffectiveCapabilities) != 0 {
		t.Fatalf("unsafe candidate: %+v %v", p, err)
	}
	r.Close()
	if _, err := InitializeReceiver(dir, receiverNode, v, now); err == nil {
		t.Fatal("bootstrap erased watermark")
	}
	r, err = OpenReceiver(dir, receiverNode, v, now)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := r.Accept(bytes.NewReader(raw), nil, nil, now); err == nil {
		t.Fatal("replay survived restart")
	}
	p, err = r.Current([]string{"file.write"}, []string{"file.write"}, now)
	if err != nil || len(p.EffectiveCapabilities) != 1 {
		t.Fatalf("policy not recomputed: %+v %v", p, err)
	}
	p, err = r.Current(nil, []string{"file.write"}, now)
	if err != nil || len(p.EffectiveCapabilities) != 0 {
		t.Fatal("stale capabilities reused")
	}
	if _, err := r.Current(nil, nil, now.Add(-time.Second)); err == nil {
		t.Fatal("clock rollback accepted")
	}
	r.Close()
	later := now.Add(2 * time.Minute)
	r, err = OpenReceiver(dir, receiverNode, v, later)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := r.Current(nil, nil, later); err == nil {
		t.Fatal("expired candidate usable")
	}
	if _, err := r.Accept(bytes.NewReader(raw), nil, nil, later); err == nil {
		t.Fatal("expired replay accepted")
	}
	if _, err := r.Accept(bytes.NewReader(receiverConfig(t, key, 1, later)), nil, nil, later); err != nil {
		t.Fatal("expired predecessor lost watermark", err)
	}
}

func TestReceiverRejectsUnsafeStateAndInput(t *testing.T) {
	dir, v, key, now := receiverFixture(t)
	r, err := InitializeReceiver(dir, receiverNode, v, now)
	if err != nil {
		t.Fatal(err)
	}
	raw := receiverConfig(t, key, 0, now)
	badKey := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{42}, 32))
	for _, b := range [][]byte{append(append([]byte{}, raw...), '\n'), bytes.Repeat([]byte{'x'}, v2.MaxSignedConfigBytes+1), receiverConfig(t, badKey, 0, now), receiverConfig(t, key, 1, now)} {
		if _, err := r.Accept(bytes.NewReader(b), nil, nil, now); err == nil {
			t.Fatal("invalid envelope accepted")
		}
	}
	if _, err := r.Accept(bytes.NewReader(raw), nil, nil, now); err != nil {
		t.Fatal("failed requests advanced watermark", err)
	}
	r.Close()
	wrong, _ := NewVerifier(badKey.Public().(ed25519.PublicKey))
	if _, err := OpenReceiver(dir, receiverNode, wrong, now); err == nil {
		t.Fatal("trust substitution accepted")
	}
	if _, err := OpenReceiver(dir, "22222222-2222-4222-8222-222222222222", v, now); err == nil {
		t.Fatal("node substitution accepted")
	}
	state := filepath.Join(dir, "accepted.json")
	if err := os.Chmod(state, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenReceiver(dir, receiverNode, v, now); err == nil {
		t.Fatal("public state accepted")
	}
	if err := os.Chmod(state, 0600); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(state)
	if err != nil {
		t.Fatal(err)
	}
	var s acceptedState
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	s.Revision++
	b, _ = json.Marshal(s)
	if err := os.WriteFile(state, b, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenReceiver(dir, receiverNode, v, now); err == nil {
		t.Fatal("unsigned revision tamper accepted")
	}
	if err := os.Remove(state); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("missing", state); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenReceiver(dir, receiverNode, v, now); err == nil {
		t.Fatal("symlink state accepted")
	}
}

func TestReceiverConcurrentCASAndDiskFailure(t *testing.T) {
	dir, v, key, now := receiverFixture(t)
	r, err := InitializeReceiver(dir, receiverNode, v, now)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	raw := receiverConfig(t, key, 0, now)
	var wg sync.WaitGroup
	results := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, err := r.Accept(bytes.NewReader(raw), nil, nil, now); results <- err }()
	}
	wg.Wait()
	close(results)
	successes := 0
	for err := range results {
		if err == nil {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("CAS successes: %d", successes)
	}
	// Force destination failure rather than depending on permissions (root CI).
	state := filepath.Join(dir, "accepted.json")
	if err := os.Remove(state); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(state, 0700); err != nil {
		t.Fatal(err)
	}
	if p, err := r.Accept(bytes.NewReader(receiverConfig(t, key, 1, now)), nil, nil, now); err == nil || p.SignatureVerified {
		t.Fatal("write failure returned success")
	}
	if _, err := r.Current(nil, nil, now); err == nil {
		t.Fatal("uncertain disk state remained usable")
	}
}

func TestReceiverUncertainCommitRecovery(t *testing.T) {
	for _, point := range []string{"before_rename", "after_rename"} {
		t.Run(point, func(t *testing.T) {
			dir, v, key, now := receiverFixture(t)
			r, err := InitializeReceiver(dir, receiverNode, v, now)
			if err != nil {
				t.Fatal(err)
			}
			raw := receiverConfig(t, key, 0, now)
			r.disk.hook = func(step string) error {
				if step == point {
					return os.ErrInvalid
				}
				return nil
			}
			if p, err := r.Accept(bytes.NewReader(raw), nil, nil, now); err == nil || p.SignatureVerified {
				t.Fatal("uncertain commit returned success")
			}
			r.Close()
			r, err = OpenReceiver(dir, receiverNode, v, now)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			if point == "before_rename" {
				if _, err := r.Current(nil, nil, now); err == nil {
					t.Fatal("uncommitted candidate recovered")
				}
				if _, err := r.Accept(bytes.NewReader(raw), nil, nil, now); err != nil {
					t.Fatal(err)
				}
			} else {
				if _, err := r.Current(nil, nil, now); err != nil {
					t.Fatal("atomic new state not recovered", err)
				}
				if _, err := r.Accept(bytes.NewReader(raw), nil, nil, now); err == nil {
					t.Fatal("committed candidate replayed")
				}
			}
		})
	}
}
