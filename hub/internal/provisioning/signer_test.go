package provisioning

import (
	"bytes"
	"crypto/ed25519"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	"testing"
	"time"
)

func TestSignerIsolationAndKeyCopy(t *testing.T) {
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{31}, 32))
	pub := key.Public().(ed25519.PublicKey)
	if _, err := NewSigner(key, pub); err == nil {
		t.Fatal("known ticket/CA/release key reused")
	}
	if _, err := NewSigner(nil); err == nil {
		t.Fatal("empty key accepted")
	}
	s, err := NewSigner(key)
	if err != nil {
		t.Fatal(err)
	}
	key[0] ^= 1
	p := v2.ConfigProposal{SchemaVersion: 1, NodeUUID: "11111111-1111-4111-8111-111111111111", Revision: 1, IssuedAt: 900, ExpiresAt: 1100, Monitoring: v2.MonitoringConfig{ReportIntervalSeconds: 3, BasicInfoMinutes: 5}}
	e, err := s.Sign(p.NodeUUID, 0, p, time.Unix(1000, 0))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v2.VerifyConfig(e, p.NodeUUID, 0, time.Unix(1000, 0), pub); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Sign(p.NodeUUID, 1, p, time.Unix(1000, 0)); err == nil {
		t.Fatal("stale draft signed")
	}
}
