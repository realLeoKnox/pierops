//go:build unix

package provisioning

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"os"
	"testing"
	"time"

	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
)

func syncBytes(t *testing.T, key ed25519.PrivateKey, base, head uint64, issued time.Time) []byte {
	t.Helper()
	batch := v2.ConfigSync{Version: 1, NodeUUID: receiverNode, BaseRevision: base, HeadRevision: head, Configs: []v2.SignedConfig{}}
	first := base
	if first == 0 {
		first = 1
	}
	for i := first; i <= head; i++ {
		b := receiverConfig(t, key, i-1, issued.Add(time.Duration(i-1)*2*time.Minute))
		e, err := v2.DecodeSignedConfig(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		batch.Configs = append(batch.Configs, e)
	}
	b, err := json.Marshal(batch)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSyncOfflineAtomicRecoveryAndIdempotentStatus(t *testing.T) {
	dir, v, key, now := receiverFixture(t)
	r, err := InitializeReceiver(dir, receiverNode, v, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Accept(bytes.NewReader(receiverConfig(t, key, 0, now)), nil, nil, now); err != nil {
		t.Fatal(err)
	}
	before, _ := r.Status()
	if before.Revision != 1 || before.Digest == "" || before.Mode != "accepted_candidate_only" {
		t.Fatal(before)
	}
	later := now.Add(4 * time.Minute)
	raw := syncBytes(t, key, 1, 3, now)
	p, err := r.AcceptSync(bytes.NewReader(raw), nil, []string{"file.write"}, later)
	if err != nil || p.Revision != 3 || p.ApplySupported || !p.SignatureVerified || len(p.EffectiveCapabilities) != 0 {
		t.Fatal(p, err)
	}
	after, _ := r.Status()
	if after.Revision != 3 || before.Digest == after.Digest {
		t.Fatal(after)
	}
	r.Close()
	r, err = OpenReceiver(dir, receiverNode, v, later)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	// A same-head retry rechecks the exact anchor and today's local policy.
	r.disk.hook = func(string) error { return os.ErrInvalid }
	p, err = r.AcceptSync(bytes.NewReader(syncBytes(t, key, 3, 3, now)), []string{"file.write"}, []string{"file.write"}, later)
	if err != nil || len(p.EffectiveCapabilities) != 1 {
		t.Fatal("idempotent sync wrote disk or missed policy", p, err)
	}
	again, _ := r.Status()
	if again != after {
		t.Fatal("retry changed durable status")
	}
	if _, err := r.AcceptSync(bytes.NewReader(raw), nil, nil, later); err == nil {
		t.Fatal("stale base accepted")
	}
}

func TestSyncRejectsEquivocationAndNeverPartiallyCommits(t *testing.T) {
	dir, v, key, now := receiverFixture(t)
	r, err := InitializeReceiver(dir, receiverNode, v, now)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	first := receiverConfig(t, key, 0, now)
	if _, err := r.Accept(bytes.NewReader(first), nil, nil, now); err != nil {
		t.Fatal(err)
	}
	status, _ := r.Status()
	raw := syncBytes(t, key, 1, 3, now)
	var batch v2.ConfigSync
	if err := json.Unmarshal(raw, &batch); err != nil {
		t.Fatal(err)
	}
	batch.Configs[2].Signature = "broken"
	bad, _ := json.Marshal(batch)
	if _, err := r.AcceptSync(bytes.NewReader(bad), nil, nil, now.Add(4*time.Minute)); err == nil {
		t.Fatal("bad tail accepted")
	}
	same, _ := r.Status()
	if same != status {
		t.Fatal("partial advancement")
	}
	// A correctly signed but different envelope at the accepted revision is an
	// equivocation; signer possession does not authorize rewriting local history.
	raw = syncBytes(t, key, 1, 1, now.Add(time.Second))
	if _, err := r.AcceptSync(bytes.NewReader(raw), nil, nil, now.Add(time.Second)); err == nil {
		t.Fatal("anchor equivocation accepted")
	}
	same, _ = r.Status()
	if same != status {
		t.Fatal("equivocation changed state")
	}
	r.disk.hook = func(step string) error {
		if step == "after_rename" {
			return os.ErrInvalid
		}
		return nil
	}
	if _, err := r.AcceptSync(bytes.NewReader(syncBytes(t, key, 1, 3, now)), nil, nil, now.Add(4*time.Minute)); err == nil {
		t.Fatal("uncertain sync commit succeeded")
	}
	r.Close()
	r, err = OpenReceiver(dir, receiverNode, v, now.Add(4*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	recovered, _ := r.Status()
	if recovered.Revision != 3 {
		t.Fatal("atomic final state not recovered", recovered)
	}
}

func TestFreshReceiverCanRecoverWithoutApplyingHistory(t *testing.T) {
	dir, v, key, now := receiverFixture(t)
	r, err := InitializeReceiver(dir, receiverNode, v, now)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	later := now.Add(4 * time.Minute)
	p, err := r.AcceptSync(bytes.NewReader(syncBytes(t, key, 0, 3, now)), nil, []string{"file.write"}, later)
	if err != nil || p.Revision != 3 || p.ApplySupported || len(p.EffectiveCapabilities) != 0 {
		t.Fatal(p, err)
	}
	status, _ := r.Status()
	if status.Revision != 3 {
		t.Fatal(status)
	}
}
