//go:build unix

package provisioning

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
)

func recoveryEnvelopes(t *testing.T, key ed25519.PrivateKey, now time.Time, count int) []v2.SignedConfig {
	t.Helper()
	out := []v2.SignedConfig{}
	for i := 0; i < count; i++ {
		e, err := v2.DecodeSignedConfig(bytes.NewReader(receiverConfig(t, key, uint64(i), now)))
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
	}
	return out
}
func recoveryPage(t *testing.T, q v2.ConfigRecoveryRequest, entries []v2.SignedConfig) []byte {
	t.Helper()
	first := q.BaseRevision
	if first == 0 {
		first = 1
	}
	h := v2.NewConfigHistoryHash()
	for _, e := range entries[first-1:] {
		v2.WriteConfigHistory(h, e)
	}
	end := min(q.Cursor+16, uint64(len(entries)))
	start := q.Cursor
	if start == 0 {
		start = 1
	}
	p := v2.ConfigRecoveryPage{Version: 1, NodeUUID: receiverNode, BaseRevision: q.BaseRevision, AnchorDigest: q.AnchorDigest, TargetRevision: uint64(len(entries)), TargetDigest: v2.ConfigEnvelopeDigest(entries[len(entries)-1]), HistoryDigest: v2.ConfigHistoryHash(h), TrustGeneration: q.TrustGeneration, Page: v2.ConfigSync{Version: 1, NodeUUID: receiverNode, BaseRevision: q.Cursor, HeadRevision: end, Configs: entries[start-1 : end]}}
	raw, e := json.Marshal(p)
	if e != nil {
		t.Fatal(e)
	}
	return raw
}
func TestRecoveryInterruptedNoIntermediateAcceptance(t *testing.T) {
	dir, v, key, now := receiverFixture(t)
	fence := t.TempDir()
	os.Chmod(fence, 0700)
	r, e := OpenProtectedReceiver(dir, fence, receiverNode, v, now, true)
	if e != nil {
		t.Fatal(e)
	}
	entries := recoveryEnvelopes(t, key, now, 35)
	raw, _ := json.Marshal(entries[0])
	if _, e = r.Accept(bytes.NewReader(raw), nil, nil, now); e != nil {
		t.Fatal(e)
	}
	if e = r.Activate(nil, nil, now); e != nil {
		t.Fatal(e)
	}
	before, _ := os.ReadFile(filepath.Join(dir, "accepted.json"))
	active, _ := os.ReadFile(filepath.Join(dir, "active.json"))
	q, e := r.RecoveryRequest(now)
	if e != nil {
		t.Fatal(e)
	}
	page := recoveryPage(t, q, entries)
	if _, done, e := r.AcceptRecovery(page, nil, nil, now); e != nil || done {
		t.Fatal("partial acceptance", done, e)
	}
	after, _ := os.ReadFile(filepath.Join(dir, "accepted.json"))
	if !bytes.Equal(before, after) {
		t.Fatal("intermediate page changed watermark")
	}
	progress1, _ := os.ReadFile(filepath.Join(dir, "recovery.json"))
	r.Close()
	r, e = OpenProtectedReceiver(dir, fence, receiverNode, v, now, false)
	if e != nil {
		t.Fatal(e)
	}
	q, e = r.RecoveryRequest(now)
	if e != nil || q.Cursor != 17 {
		t.Fatal("resume cursor", q, e)
	}
	if _, done, e := r.AcceptRecovery(recoveryPage(t, q, entries), nil, nil, now); e != nil || done {
		t.Fatal(done, e)
	}
	q, e = r.RecoveryRequest(now)
	if e != nil {
		t.Fatal(e)
	}
	if _, done, e := r.AcceptRecovery(recoveryPage(t, q, entries), nil, nil, now); e != nil || !done {
		t.Fatal(done, e)
	}
	status, e := r.Status()
	if e != nil || status.Revision != 35 {
		t.Fatal(status, e)
	}
	sameActive, _ := os.ReadFile(filepath.Join(dir, "active.json"))
	if !bytes.Equal(active, sameActive) {
		t.Fatal("recovery implicitly activated")
	}
	if e = r.Activate(nil, nil, now); e != nil {
		t.Fatal(e)
	}
	r.Close()
	os.WriteFile(filepath.Join(dir, "recovery.json"), progress1, 0600)
	if reopened, e := OpenProtectedReceiver(dir, fence, receiverNode, v, now, false); e == nil {
		reopened.Close()
		t.Fatal("progress budget rollback adopted")
	}
}
func TestRecoveryRejectsForkTimeRetryAndExpiredHead(t *testing.T) {
	for _, kind := range []string{"fork", "anchor", "generation", "page_corrupt", "expiry", "retry", "timeout"} {
		t.Run(kind, func(t *testing.T) {
			dir, v, key, now := receiverFixture(t)
			fence := t.TempDir()
			os.Chmod(fence, 0700)
			r, e := OpenProtectedReceiver(dir, fence, receiverNode, v, now, true)
			if e != nil {
				t.Fatal(e)
			}
			defer r.Close()
			entries := recoveryEnvelopes(t, key, now, 18)
			raw, _ := json.Marshal(entries[0])
			r.Accept(bytes.NewReader(raw), nil, nil, now)
			q, e := r.RecoveryRequest(now)
			if e != nil {
				t.Fatal(e)
			}
			if kind == "retry" {
				for i := 1; i < v2.MaxConfigRecoveryAttempts; i++ {
					if _, e = r.RecoveryRequest(now); e != nil {
						t.Fatal(e)
					}
				}
				if _, e = r.RecoveryRequest(now); e == nil {
					t.Fatal("unbounded retry")
				}
				return
			}
			if kind == "timeout" {
				if _, e = r.RecoveryRequest(now.Add(1801 * time.Second)); e == nil {
					t.Fatal("wall-time budget")
				}
				return
			}
			page := recoveryPage(t, q, entries)
			if _, done, e := r.AcceptRecovery(page, nil, nil, now); e != nil || done {
				t.Fatal(done, e)
			}
			q, e = r.RecoveryRequest(now)
			if e != nil {
				t.Fatal(e)
			}
			page = recoveryPage(t, q, entries)
			var p v2.ConfigRecoveryPage
			json.Unmarshal(page, &p)
			switch kind {
			case "fork":
				p.HistoryDigest = q.AnchorDigest
			case "anchor":
				p.AnchorDigest = p.TargetDigest
			case "generation":
				p.TrustGeneration++
			case "page_corrupt":
				progress, _ := r.recoveryState(now)
				os.WriteFile(filepath.Join(dir, recoveryPageName(progress.Pages[0])), []byte("{}"), 0600)
			case "expiry":
				now = now.Add(61 * time.Second)
			}
			page, _ = json.Marshal(p)
			if _, done, e := r.AcceptRecovery(page, nil, nil, now); e == nil || done {
				t.Fatal("invalid recovery accepted", kind, done, e)
			}
			status, e := r.Status()
			if e != nil || status.Revision != 1 {
				t.Fatal("failure changed accepted", status, e)
			}
		})
	}
}

func TestRecoveryCrossRetiredKeysWithExpiredIntermediates(t *testing.T) {
	dir, v, a, now := receiverFixture(t)
	fence := t.TempDir()
	os.Chmod(fence, 0700)
	r, e := OpenProtectedReceiver(dir, fence, receiverNode, v, now, true)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	b := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{81}, 32))
	c := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{82}, 32))
	entries := []v2.SignedConfig{}
	policy := receiverTrust(t, a.Public().(ed25519.PublicKey), c.Public().(ed25519.PublicKey), 1, "revoked", nil)
	policy.Keys = append(policy.Keys, v2.NewConfigTrustKey(b.Public().(ed25519.PublicKey), "retired"))
	sort.Slice(policy.Keys, func(i, j int) bool { return policy.Keys[i].ID < policy.Keys[j].ID })
	for i := uint64(0); i < 35; i++ {
		key := b
		at := now.Add(-120 * time.Second)
		if i == 0 {
			key = a
			at = now
		}
		if i >= 18 {
			key = c
			at = now
		}
		raw := receiverConfig(t, key, i, at)
		signed, _ := v2.DecodeSignedConfig(bytes.NewReader(raw))
		entries = append(entries, signed)
		if i < 18 {
			policy.History = append(policy.History, v2.ConfigHistoryPin{NodeUUID: receiverNode, Revision: i + 1, Digest: v2.ConfigEnvelopeDigest(signed)})
		}
	}
	raw, _ := json.Marshal(entries[0])
	if _, e = r.Accept(bytes.NewReader(raw), nil, nil, now); e != nil {
		t.Fatal(e)
	}
	other := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{83}, 32)).Public().(ed25519.PublicKey)
	if e = r.UpdateTrust(policy, 0, []ed25519.PublicKey{other}, now); e != nil {
		t.Fatal(e)
	}
	for {
		q, e := r.RecoveryRequest(now)
		if e != nil {
			t.Fatal(e)
		}
		_, done, e := r.AcceptRecovery(recoveryPage(t, q, entries), nil, nil, now)
		if e != nil {
			t.Fatal(e)
		}
		if done {
			break
		}
		status, _ := r.Status()
		if status.Revision != 1 {
			t.Fatal("expired history accepted")
		}
	}
	status, _ := r.Status()
	if status.Revision != 35 {
		t.Fatal(status)
	}
}
