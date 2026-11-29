package v2

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func configFixture() (ConfigProposal, ed25519.PrivateKey, time.Time) {
	return ConfigProposal{SchemaVersion: 1, NodeUUID: "11111111-1111-4111-8111-111111111111", Revision: 1, IssuedAt: 900, ExpiresAt: 1100, Monitoring: MonitoringConfig{ReportIntervalSeconds: 3, BasicInfoMinutes: 5}, RequestedCapabilities: []string{"file.write", "file.read"}}, ed25519.NewKeyFromSeed(bytes.Repeat([]byte{19}, 32)), time.Unix(1000, 0)
}

func TestSignedConfigRoundTripAndContext(t *testing.T) {
	p, key, now := configFixture()
	e, err := SignConfig(p, p.NodeUUID, 0, now, key)
	if err != nil {
		t.Fatal(err)
	}
	canonical, err := CanonicalConfigProposal(p, p.NodeUUID, 0, now)
	want := `{"schema_version":1,"node_uuid":"11111111-1111-4111-8111-111111111111","base_revision":0,"revision":1,"issued_at":900,"expires_at":1100,"monitoring":{"report_interval_seconds":3,"basic_info_minutes":5},"requested_capabilities":["file.read","file.write"]}`
	if err != nil || string(canonical) != want {
		t.Fatal("canonical byte contract changed")
	}
	b, _ := json.Marshal(e)
	d, err := DecodeSignedConfig(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	pub := key.Public().(ed25519.PublicKey)
	got, err := VerifyConfig(d, p.NodeUUID, 0, now, pub)
	if err != nil || got.RequestedCapabilities[0] != "file.read" || p.RequestedCapabilities[0] != "file.write" {
		t.Fatalf("roundtrip or input mutated: %v", err)
	}
	for name, mutate := range map[string]func(*SignedConfig){
		"version":   func(e *SignedConfig) { e.Version++ },
		"key id":    func(e *SignedConfig) { e.KeyID += "0" },
		"payload":   func(e *SignedConfig) { e.Payload = base64.RawURLEncoding.EncodeToString([]byte(`{}`)) },
		"signature": func(e *SignedConfig) { e.Signature = strings.Repeat("A", 86) },
		"padding":   func(e *SignedConfig) { e.Payload += "=" },
		"oversized": func(e *SignedConfig) { e.Payload = strings.Repeat("A", MaxSignedConfigBytes+1) },
	} {
		t.Run(name, func(t *testing.T) {
			bad := e
			mutate(&bad)
			if _, err := VerifyConfig(bad, p.NodeUUID, 0, now, pub); err == nil {
				t.Fatal("bad signed config accepted")
			}
		})
	}
	for _, context := range []struct {
		node string
		rev  uint64
		now  time.Time
		pub  ed25519.PublicKey
	}{
		{"22222222-2222-4222-8222-222222222222", 0, now, pub}, {p.NodeUUID, 1, now, pub},
		{p.NodeUUID, 0, time.Unix(1100, 0), pub}, {p.NodeUUID, 0, time.Unix(899, 0), pub},
		{p.NodeUUID, 0, now, ed25519.NewKeyFromSeed(bytes.Repeat([]byte{20}, 32)).Public().(ed25519.PublicKey)},
		{p.NodeUUID, 0, now, nil},
	} {
		if _, err := VerifyConfig(e, context.node, context.rev, context.now, context.pub); err == nil {
			t.Fatal("wrong verification context accepted")
		}
	}
}

func TestSignedConfigRejectsAmbiguousAndCrossDomainBytes(t *testing.T) {
	p, key, now := configFixture()
	pub := key.Public().(ed25519.PublicKey)
	e, _ := SignConfig(p, p.NodeUUID, 0, now, key)
	canonical, _ := CanonicalConfigProposal(p, p.NodeUUID, 0, now)
	for _, b := range [][]byte{
		append([]byte(" "), canonical...),
		bytes.Replace(canonical, []byte(`"revision":1`), []byte(`"revision":1,"revision":1`), 1),
		bytes.Replace(canonical, []byte(`"basic_info_minutes":5`), []byte(`"basic_info_minutes":5,"extra":1`), 1),
		bytes.Replace(canonical, []byte(`"file.read","file.write"`), []byte(`"file.write","file.read"`), 1),
	} {
		bad := e
		bad.Payload = base64.RawURLEncoding.EncodeToString(b)
		bad.Signature = base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, configSigningMessage(bad, b)))
		if _, err := VerifyConfig(bad, p.NodeUUID, 0, now, pub); err == nil {
			t.Fatal("signed noncanonical payload accepted")
		}
	}
	for _, msg := range [][]byte{canonical, append([]byte("pierops-ticket-v2\x00"), canonical...)} {
		bad := e
		bad.Signature = base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, msg))
		if _, err := VerifyConfig(bad, p.NodeUUID, 0, now, pub); err == nil {
			t.Fatal("cross-domain signature accepted")
		}
	}
	b, _ := json.Marshal(e)
	for _, input := range []string{" " + string(b), string(b) + "\n", string(b) + "{}", strings.Replace(string(b), `"version":1`, `"version":1,"version":1`, 1), strings.Replace(string(b), `"version":1`, `"version":1,"extra":1`, 1), strings.Repeat(" ", MaxSignedConfigBytes+1), "null"} {
		if _, err := DecodeSignedConfig(strings.NewReader(input)); err == nil {
			t.Fatal("ambiguous envelope accepted")
		}
	}
	badKey := append(ed25519.PrivateKey{}, key...)
	badKey[63] ^= 1
	if _, err := SignConfig(p, p.NodeUUID, 0, now, badKey); err == nil {
		t.Fatal("inconsistent private key accepted")
	}
}
