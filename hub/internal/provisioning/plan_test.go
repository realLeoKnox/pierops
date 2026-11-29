package provisioning

import (
	v2 "github.com/komari-monitor/komari/protocol/v2"
	"testing"
	"time"
)

func TestDraftDoesNotAliasCallerOrPublish(t *testing.T) {
	p := v2.ConfigProposal{SchemaVersion: 1, NodeUUID: "11111111-1111-4111-8111-111111111111", Revision: 1, IssuedAt: 900, ExpiresAt: 1100, Monitoring: v2.MonitoringConfig{ReportIntervalSeconds: 3, BasicInfoMinutes: 5}, RequestedCapabilities: []string{"file.read"}}
	d, err := Prepare(p.NodeUUID, 0, p, time.Unix(1000, 0))
	if err != nil {
		t.Fatal(err)
	}
	p.RequestedCapabilities[0] = "file.write"
	if d.Mode != "unsigned_draft" || d.Proposal.RequestedCapabilities[0] != "file.read" {
		t.Fatal("draft mutated through caller or mislabeled")
	}
	if _, err := Prepare(p.NodeUUID, 1, p, time.Unix(1000, 0)); err == nil {
		t.Fatal("stale snapshot accepted")
	}
}
