package v2

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"testing"
	"time"
)

func TestConfigSyncHistoricalEvidenceAndLiveHead(t *testing.T) {
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{61}, 32))
	pub := key.Public().(ed25519.PublicKey)
	node := "11111111-1111-4111-8111-111111111111"
	batch := ConfigSync{Version: 1, NodeUUID: node, HeadRevision: 3, Configs: []SignedConfig{}}
	for i := uint64(0); i < 3; i++ {
		at := int64(900 + 100*i)
		p := ConfigProposal{SchemaVersion: 1, NodeUUID: node, BaseRevision: i, Revision: i + 1, IssuedAt: at, ExpiresAt: at + 80, Monitoring: MonitoringConfig{ReportIntervalSeconds: 3, BasicInfoMinutes: 5}}
		e, err := SignConfig(p, node, i, time.Unix(at, 0), key)
		if err != nil {
			t.Fatal(err)
		}
		batch.Configs = append(batch.Configs, e)
	}
	now := time.Unix(1150, 0)
	p, err := VerifyConfigSync(batch, node, 0, now, pub)
	if err != nil || p.Revision != 3 {
		t.Fatal(p, err)
	}
	b, _ := json.Marshal(batch)
	if _, err := DecodeConfigSync(bytes.NewReader(b)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]byte{append(append([]byte{}, b...), '\n'), []byte(`{"version":1,"version":1}`), bytes.Repeat([]byte{'x'}, MaxConfigSyncBytes+1)} {
		if _, err := DecodeConfigSync(bytes.NewReader(bad)); err == nil {
			t.Fatal("noncanonical sync accepted")
		}
	}

	excessive := batch
	excessive.Configs = make([]SignedConfig, MaxConfigSyncRevisions+2)
	oversizedList, _ := json.Marshal(excessive)
	if _, err := DecodeConfigSync(bytes.NewReader(oversizedList)); err == nil {
		t.Fatal("excess list entries accepted")
	}
	clone := func() ConfigSync { c := batch; c.Configs = append([]SignedConfig{}, batch.Configs...); return c }
	cases := []ConfigSync{}
	c := clone()
	c.Configs = c.Configs[1:]
	cases = append(cases, c)
	c = clone()
	c.Configs[0], c.Configs[1] = c.Configs[1], c.Configs[0]
	cases = append(cases, c)
	c = clone()
	c.Configs[0].Signature = "invalid"
	cases = append(cases, c)
	c = clone()
	c.HeadRevision++
	cases = append(cases, c)
	c = clone()
	c.NodeUUID = "22222222-2222-4222-8222-222222222222"
	cases = append(cases, c)
	c = clone()
	c.HeadRevision = MaxConfigSyncRevisions + 1
	cases = append(cases, c)
	for _, c := range cases {
		if _, err := VerifyConfigSync(c, node, 0, now, pub); err == nil {
			t.Fatal("invalid history accepted")
		}
	}
	if _, err := VerifyConfigSync(batch, node, 0, time.Unix(1200, 0), pub); err == nil {
		t.Fatal("expired final head accepted")
	}
	if _, err := VerifyConfigSync(batch, node, 0, time.Unix(1000, 0), pub); err == nil {
		t.Fatal("future history accepted")
	}
	// With a durable revision of 2, revision 2 must be included as the anchor.
	c = clone()
	c.BaseRevision = 2
	c.Configs = c.Configs[1:]
	if _, err := VerifyConfigSync(c, node, 2, now, pub); err != nil {
		t.Fatal(err)
	}
	c.BaseRevision = 3
	c.Configs = c.Configs[1:]
	if _, err := VerifyConfigSync(c, node, 3, now, pub); err != nil {
		t.Fatal("equal head verification failed", err)
	}
}
