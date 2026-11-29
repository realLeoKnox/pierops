package provisioning

import (
	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
	"testing"
	"time"
)

func TestPreviewCannotAuthorizeOrElevate(t *testing.T) {
	p := v2.ConfigProposal{SchemaVersion: 1, NodeUUID: "11111111-1111-4111-8111-111111111111", Revision: 1, IssuedAt: 900, ExpiresAt: 1100, Monitoring: v2.MonitoringConfig{ReportIntervalSeconds: 3, BasicInfoMinutes: 5}, RequestedCapabilities: []string{"file.write"}}
	preview, err := Plan(p.NodeUUID, 0, p, nil, []string{"file.write"}, time.Unix(1000, 0))
	if err != nil {
		t.Fatal(err)
	}
	if preview.ApplySupported || preview.SignatureVerified || preview.Mode != "preview_only" || len(preview.EffectiveCapabilities) != 0 || len(preview.BlockedCapabilities) != 1 {
		t.Fatalf("unsafe preview: %+v", preview)
	}
}
