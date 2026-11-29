package v2

import (
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestConfigProposalContext(t *testing.T) {
	now := time.Unix(1000, 0)
	valid := ConfigProposal{
		SchemaVersion: 1, NodeUUID: "11111111-1111-4111-8111-111111111111", BaseRevision: 3, Revision: 4,
		IssuedAt: 990, ExpiresAt: 1010, Monitoring: MonitoringConfig{ReportIntervalSeconds: 3, BasicInfoMinutes: 5},
		RequestedCapabilities: []string{"file.read"},
	}
	if err := valid.ValidateFor(valid.NodeUUID, 3, now); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*ConfigProposal){
		"schema":               func(p *ConfigProposal) { p.SchemaVersion++ },
		"target":               func(p *ConfigProposal) { p.NodeUUID = "22222222-2222-4222-8222-222222222222" },
		"replay":               func(p *ConfigProposal) { p.Revision = 3 },
		"skip":                 func(p *ConfigProposal) { p.Revision = 5 },
		"stale base":           func(p *ConfigProposal) { p.BaseRevision = 2 },
		"overflow":             func(p *ConfigProposal) { p.BaseRevision = math.MaxUint64; p.Revision = 0 },
		"future":               func(p *ConfigProposal) { p.IssuedAt = 1001 },
		"expired":              func(p *ConfigProposal) { p.ExpiresAt = 1000 },
		"interval":             func(p *ConfigProposal) { p.Monitoring.ReportIntervalSeconds = 0 },
		"unknown capability":   func(p *ConfigProposal) { p.RequestedCapabilities = []string{"root.exec"} },
		"duplicate capability": func(p *ConfigProposal) { p.RequestedCapabilities = []string{"file.read", "file.read"} },
	} {
		t.Run(name, func(t *testing.T) {
			p := valid
			mutate(&p)
			if p.ValidateFor(valid.NodeUUID, 3, now) == nil {
				t.Fatal("invalid proposal accepted")
			}
		})
	}
	if !errors.Is(valid.ValidateFor(valid.NodeUUID, 2, now), ErrConfigRevision) {
		t.Fatal("missing revision conflict")
	}
}

func TestConfigProposalDraftDecoder(t *testing.T) {
	for _, input := range []string{
		`{"execution_user":"root"}`, `{"token":"example"}`, `{"file_roots":"/"}`,
		`{"monitoring":{"unknown":1}}`, `{} {}`, `{`, strings.Repeat(" ", MaxConfigProposalBytes+1),
	} {
		if _, err := DecodeConfigProposal(strings.NewReader(input)); err == nil {
			t.Fatal("unsafe or malformed draft accepted")
		}
	}
}

func TestConfigCapabilityIntersection(t *testing.T) {
	effective, blocked, err := PreviewConfigCapabilities(
		[]string{"file.write", "file.read", "docker.read"},
		[]string{"file.read", "docker.read"}, []string{"file.read", "file.write"},
	)
	if err != nil || !reflect.DeepEqual(effective, []string{"file.read"}) || !reflect.DeepEqual(blocked, []string{"docker.read", "file.write"}) {
		t.Fatalf("intersection: %v %v %v", effective, blocked, err)
	}
	if _, _, err := PreviewConfigCapabilities(nil, []string{"unknown"}, nil); err == nil {
		t.Fatal("unknown local capability accepted")
	}
}
