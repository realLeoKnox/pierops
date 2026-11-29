// Package provisioning verifies and previews P10.5 drafts without persistently
// accepting or applying them. No runtime configuration writer uses this package.
package provisioning

import (
	"time"

	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
)

type Preview struct {
	Mode                  string              `json:"mode"`
	SignatureVerified     bool                `json:"signature_verified"`
	ApplySupported        bool                `json:"apply_supported"`
	Revision              uint64              `json:"revision"`
	Monitoring            v2.MonitoringConfig `json:"monitoring"`
	EffectiveCapabilities []string            `json:"effective_capabilities"`
	BlockedCapabilities   []string            `json:"blocked_capabilities"`
}

// Plan uses caller-supplied snapshots. The result is advisory, not trusted
// accepted state, a runtime capability advertisement or an operation ticket.
func Plan(nodeUUID string, currentRevision uint64, proposal v2.ConfigProposal, local, supported []string, now time.Time) (Preview, error) {
	if err := proposal.ValidateFor(nodeUUID, currentRevision, now); err != nil {
		return Preview{}, err
	}
	effective, blocked, err := v2.PreviewConfigCapabilities(proposal.RequestedCapabilities, local, supported)
	if err != nil {
		return Preview{}, err
	}
	return Preview{
		Mode: "preview_only", Revision: proposal.Revision, Monitoring: proposal.Monitoring,
		EffectiveCapabilities: effective, BlockedCapabilities: blocked,
	}, nil
}
