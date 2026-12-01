//go:build unix

package provisioning

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"testing"

	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
)

func receiverTrust(t *testing.T, root, next ed25519.PublicKey, generation uint64, state string, raw []byte) v2.ConfigTrustPolicy {
	t.Helper()
	p := v2.ConfigTrustPolicy{Version: 1, RootKeyID: v2.ConfigSigningKeyID(root), Generation: generation, ScopeNode: receiverNode, Reason: "offline authorized rotation", Keys: []v2.ConfigTrustKey{v2.NewConfigTrustKey(root, state), v2.NewConfigTrustKey(next, "active")}, History: []v2.ConfigHistoryPin{}}
	sort.Slice(p.Keys, func(i, j int) bool { return p.Keys[i].ID < p.Keys[j].ID })
	if raw != nil {
		e, err := v2.DecodeSignedConfig(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		p.History = append(p.History, v2.ConfigHistoryPin{NodeUUID: receiverNode, Revision: 1, Digest: v2.ConfigEnvelopeDigest(e)})
	}
	return p
}
func TestAgentTrustRevocationCrossKeyAndIndependentWatermark(t *testing.T) {
	dir, v, key, now := receiverFixture(t)
	fence := t.TempDir()
	os.Chmod(fence, 0700)
	r, err := OpenProtectedReceiver(dir, fence, receiverNode, v, now, true)
	if err != nil {
		t.Fatal(err)
	}
	raw := receiverConfig(t, key, 0, now)
	if _, err = r.Accept(bytes.NewReader(raw), nil, nil, now); err != nil {
		t.Fatal(err)
	}
	if err = r.Activate(nil, nil, now); err != nil {
		t.Fatal(err)
	}
	next := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{62}, 32))
	other := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{63}, 32)).Public().(ed25519.PublicKey)
	p := receiverTrust(t, key.Public().(ed25519.PublicKey), next.Public().(ed25519.PublicKey), 1, "revoked", raw)
	if err = r.UpdateTrust(p, 0, []ed25519.PublicKey{next.Public().(ed25519.PublicKey)}, now); err == nil {
		t.Fatal("purpose collision")
	}
	withoutPins := p
	withoutPins.History = []v2.ConfigHistoryPin{}
	if err = r.UpdateTrust(withoutPins, 0, []ed25519.PublicKey{other}, now); err == nil {
		t.Fatal("revocation without retained evidence")
	}
	if err = r.UpdateTrust(p, 0, []ed25519.PublicKey{other}, now); err != nil {
		t.Fatal(err)
	}
	accepted, _ := os.ReadFile(filepath.Join(dir, "accepted.json"))
	trust1, _ := os.ReadFile(filepath.Join(dir, "trust.json"))
	base := v2.MonitoringConfig{ReportIntervalSeconds: 9, BasicInfoMinutes: 8}
	if got, _ := r.Effective(base, nil, nil, now); got != base {
		t.Fatal("revoked active remained effective")
	}
	report, err := r.ActivitySnapshot(v2.EffectiveMonitoring{ReportSeconds: 9, BasicMinutes: 8}, nil, nil, now)
	if err != nil || report.ApplyStatus != "trust_update_required" || report.TrustGeneration != 1 {
		t.Fatal(report, err)
	}
	if err = r.UpdateTrust(p, 0, []ed25519.PublicKey{other}, now); err == nil {
		t.Fatal("generation rollback")
	}
	r.Close()
	r, err = OpenProtectedReceiver(dir, fence, receiverNode, v, now, false)
	if err != nil {
		t.Fatal("revoked archive restart", err)
	}
	if got, _ := r.Effective(base, nil, nil, now); got != base {
		t.Fatal("restart resurrected revoked state")
	}
	e1, _ := v2.DecodeSignedConfig(bytes.NewReader(raw))
	e2, _ := v2.DecodeSignedConfig(bytes.NewReader(receiverConfig(t, next, 1, now)))
	batch := v2.ConfigSync{Version: 1, NodeUUID: receiverNode, BaseRevision: 1, HeadRevision: 2, Configs: []v2.SignedConfig{e1, e2}}
	body, _ := json.Marshal(batch)
	if _, err = r.AcceptSync(bytes.NewReader(body), nil, nil, now); err != nil {
		t.Fatal("cross-key sync", err)
	}
	if err = r.Activate(nil, nil, now); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.Effective(base, nil, nil, now); got.ReportIntervalSeconds != 3 {
		t.Fatal("new key not activated")
	}
	status, _ := r.Status()
	if status.Revision != 2 {
		t.Fatal("rotation reset revision")
	}
	p2 := p
	p2.Generation = 2
	if err = r.UpdateTrust(p2, 1, []ed25519.PublicKey{other}, now); err != nil {
		t.Fatal(err)
	}
	r.Close()
	trust2, _ := os.ReadFile(filepath.Join(dir, "trust.json"))
	for name, mutate := range map[string]func(){
		"old_trust":     func() { os.WriteFile(filepath.Join(dir, "trust.json"), trust1, 0600) },
		"missing_trust": func() { os.Remove(filepath.Join(dir, "trust.json")) },
		"old_candidate": func() { os.WriteFile(filepath.Join(dir, "accepted.json"), accepted, 0600) },
	} {
		t.Run(name, func(t *testing.T) {
			current, _ := os.ReadFile(filepath.Join(dir, "accepted.json"))
			os.WriteFile(filepath.Join(dir, "trust.json"), trust2, 0600)
			mutate()
			opened, e := OpenProtectedReceiver(dir, fence, receiverNode, v, now, false)
			if e == nil {
				opened.Close()
				t.Fatal("independent watermark bypass")
			}
			os.WriteFile(filepath.Join(dir, "accepted.json"), current, 0600)
		})
	}
}
func TestAgentTrustAtomicCrashAndPlainRefusal(t *testing.T) {
	for _, point := range []string{"before_rename", "after_rename"} {
		t.Run(point, func(t *testing.T) {
			dir, v, key, now := receiverFixture(t)
			fence := t.TempDir()
			os.Chmod(fence, 0700)
			r, err := OpenProtectedReceiver(dir, fence, receiverNode, v, now, true)
			if err != nil {
				t.Fatal(err)
			}
			next := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{65}, 32))
			other := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{66}, 32)).Public().(ed25519.PublicKey)
			p := receiverTrust(t, key.Public().(ed25519.PublicKey), next.Public().(ed25519.PublicKey), 1, "revoked", nil)
			r.disk.hook = func(at string) error {
				if at == point {
					return errors.New("simulated power loss")
				}
				return nil
			}
			if err = r.UpdateTrust(p, 0, []ed25519.PublicKey{other}, now); err == nil {
				t.Fatal("fault not reached")
			}
			r.Close()
			reopened, err := OpenProtectedReceiver(dir, fence, receiverNode, v, now, false)
			if point == "before_rename" {
				if err == nil {
					reopened.Close()
					t.Fatal("ambiguous old state adopted")
				}
				return
			}
			if err != nil {
				t.Fatal("forward recovery", err)
			}
			defer reopened.Close()
			epoch, _, err := reopened.TrustStatus()
			if err != nil || epoch != 1 {
				t.Fatal(epoch, err)
			}
		})
	}
	dir, v, key, now := receiverFixture(t)
	r, err := InitializeReceiver(dir, receiverNode, v, now)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	next := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{67}, 32))
	p := receiverTrust(t, key.Public().(ed25519.PublicKey), next.Public().(ed25519.PublicKey), 1, "overlap", nil)
	if err = r.UpdateTrust(p, 0, []ed25519.PublicKey{next.Public().(ed25519.PublicKey)}, now); err == nil {
		t.Fatal("unfenced trust lifecycle")
	}
}
