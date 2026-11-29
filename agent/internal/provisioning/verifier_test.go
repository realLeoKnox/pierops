package provisioning

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
	"testing"
	"time"
)

func TestVerifiedPreviewStillCannotApplyOrElevate(t *testing.T) {
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{31}, 32))
	pub := key.Public().(ed25519.PublicKey)
	v, err := NewVerifier(pub)
	if err != nil {
		t.Fatal(err)
	}
	pub[0] ^= 1 // verifier must retain its own pinned snapshot
	p := v2.ConfigProposal{SchemaVersion: 1, NodeUUID: "11111111-1111-4111-8111-111111111111", Revision: 1, IssuedAt: 900, ExpiresAt: 1100, Monitoring: v2.MonitoringConfig{ReportIntervalSeconds: 3, BasicInfoMinutes: 5}, RequestedCapabilities: []string{"file.write"}}
	e, err := v2.SignConfig(p, p.NodeUUID, 0, time.Unix(1000, 0), key)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(e)
	preview, err := v.VerifyAndPlan(bytes.NewReader(b), p.NodeUUID, 0, nil, []string{"file.write"}, time.Unix(1000, 0))
	if err != nil {
		t.Fatal(err)
	}
	if !preview.SignatureVerified || preview.ApplySupported || preview.Mode != "verified_preview_only" || len(preview.EffectiveCapabilities) != 0 || len(preview.BlockedCapabilities) != 1 {
		t.Fatalf("unsafe preview: %+v", preview)
	}
	if _, err := v.VerifyAndPlan(bytes.NewReader(b), p.NodeUUID, 1, nil, nil, time.Unix(1000, 0)); err == nil {
		t.Fatal("stale revision accepted")
	}
	if _, err := NewVerifier(nil); err == nil {
		t.Fatal("missing trust accepted")
	}
}
