package v2

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"sort"
	"testing"
	"time"
)

func trustFixture(t *testing.T) (ConfigTrustPolicy, ConfigSync, ed25519.PrivateKey, ed25519.PrivateKey) {
	t.Helper()
	a := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{71}, 32))
	b := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{72}, 32))
	node := "11111111-1111-4111-8111-111111111111"
	p := ConfigTrustPolicy{Version: 1, RootKeyID: ConfigSigningKeyID(a.Public().(ed25519.PublicKey)), Generation: 1, Reason: "planned rotation", Keys: []ConfigTrustKey{NewConfigTrustKey(a.Public().(ed25519.PublicKey), "retired"), NewConfigTrustKey(b.Public().(ed25519.PublicKey), "active")}, History: []ConfigHistoryPin{}}
	sort.Slice(p.Keys, func(i, j int) bool { return p.Keys[i].ID < p.Keys[j].ID })
	batch := ConfigSync{Version: 1, NodeUUID: node, HeadRevision: 3, Configs: []SignedConfig{}}
	for i := uint64(0); i < 3; i++ {
		at := int64(900 + 100*i)
		proposal := ConfigProposal{SchemaVersion: 1, NodeUUID: node, BaseRevision: i, Revision: i + 1, IssuedAt: at, ExpiresAt: at + 80, Monitoring: MonitoringConfig{ReportIntervalSeconds: 3, BasicInfoMinutes: 5}}
		key := a
		if i == 2 {
			key = b
		}
		e, err := SignConfig(proposal, node, i, time.Unix(at, 0), key)
		if err != nil {
			t.Fatal(err)
		}
		batch.Configs = append(batch.Configs, e)
		if i < 2 {
			p.History = append(p.History, ConfigHistoryPin{NodeUUID: node, Revision: i + 1, Digest: ConfigEnvelopeDigest(e)})
		}
	}
	return p, batch, a, b
}
func TestTrustCrossKeyRevokedExactHistory(t *testing.T) {
	p, batch, a, _ := trustFixture(t)
	now := time.Unix(1150, 0)
	if p.Validate() != nil {
		t.Fatal("fixture policy")
	}
	for _, state := range []string{"overlap", "retired", "revoked"} {
		k, _ := p.Key(p.RootKeyID)
		k.State = state
		for i := range p.Keys {
			if p.Keys[i].ID == k.ID {
				p.Keys[i] = k
			}
		}
		if _, err := VerifyConfigSyncTrust(batch, batch.NodeUUID, 0, now, p); err != nil {
			t.Fatal(state, err)
		}
		if _, err := p.Verify(batch.Configs[1], batch.NodeUUID, 1, time.Unix(1050, 0), false); (err == nil) != (state == "overlap") {
			t.Fatal("current authorization", state, err)
		}
	}
	// Compromised A can create mathematically valid, backdated signatures. Only
	// the exact archived bytes, not the supplied issue time, remain authorized.
	forged, _ := VerifyConfig(batch.Configs[1], batch.NodeUUID, 1, time.Unix(1050, 0), a.Public().(ed25519.PublicKey))
	forged.Monitoring.ReportIntervalSeconds = 1
	envelope, err := SignConfig(forged, batch.NodeUUID, 1, time.Unix(forged.IssuedAt, 0), a)
	if err != nil {
		t.Fatal(err)
	}
	bad := batch
	bad.Configs = append([]SignedConfig{}, batch.Configs...)
	bad.Configs[1] = envelope
	if _, err := VerifyConfigSyncTrust(bad, batch.NodeUUID, 0, now, p); err == nil {
		t.Fatal("unknown revoked history accepted")
	}
	if _, err := VerifyConfigSyncTrust(batch, batch.NodeUUID, 0, time.Unix(1200, 0), p); err == nil {
		t.Fatal("expired new head accepted")
	}
	p.ScopeNode = "22222222-2222-4222-8222-222222222222"
	if _, err := VerifyConfigSyncTrust(batch, batch.NodeUUID, 0, now, p); err == nil {
		t.Fatal("cross-node scope")
	}
}
func TestTrustPolicyMonotoneAndStrict(t *testing.T) {
	old, _, a, _ := trustFixture(t)
	root := a.Public().(ed25519.PublicKey)
	clone := func() ConfigTrustPolicy {
		b, _ := json.Marshal(old)
		p, e := DecodeConfigTrust(bytes.NewReader(b))
		if e != nil {
			t.Fatal(e)
		}
		p.Generation++
		return p
	}
	next := clone()
	if ValidateConfigTrustUpdate(&old, next, root, "") != nil {
		t.Fatal("legitimate update")
	}
	for name, mutate := range map[string]func(*ConfigTrustPolicy){
		"rollback": func(p *ConfigTrustPolicy) { p.Generation = old.Generation },
		"resurrect_retired": func(p *ConfigTrustPolicy) {
			for i := range p.Keys {
				if p.Keys[i].ID == p.RootKeyID {
					p.Keys[i].State = "overlap"
				}
			}
		},
		"lost_pin":      func(p *ConfigTrustPolicy) { p.History = p.History[1:] },
		"changed_pin":   func(p *ConfigTrustPolicy) { p.History[0].Digest = string(bytes.Repeat([]byte{'0'}, 64)) },
		"root_rebind":   func(p *ConfigTrustPolicy) { p.RootKeyID = p.ActiveKeyID() },
		"duplicate_key": func(p *ConfigTrustPolicy) { p.Keys = append(p.Keys, p.Keys[0]) },
		"scope_drift":   func(p *ConfigTrustPolicy) { p.ScopeNode = "11111111-1111-4111-8111-111111111111" },
	} {
		t.Run(name, func(t *testing.T) {
			p := clone()
			mutate(&p)
			if ValidateConfigTrustUpdate(&old, p, root, "") == nil {
				t.Fatal("unsafe update")
			}
		})
	}
	for i := range old.Keys {
		if old.Keys[i].ID == old.RootKeyID {
			old.Keys[i].State = "revoked"
		}
	}
	next = clone()
	for i := range next.Keys {
		if next.Keys[i].ID == next.RootKeyID {
			next.Keys[i].State = "retired"
		}
	}
	if ValidateConfigTrustUpdate(&old, next, root, "") == nil {
		t.Fatal("revoked resurrection")
	}
	raw, _ := json.Marshal(old)
	for _, raw := range [][]byte{append(append([]byte{}, raw...), '\n'), []byte(`{"version":1,"version":1}`), bytes.Repeat([]byte{'x'}, MaxConfigTrustBytes+1)} {
		if _, err := DecodeConfigTrust(bytes.NewReader(raw)); err == nil {
			t.Fatal("noncanonical trust")
		}
	}
}
