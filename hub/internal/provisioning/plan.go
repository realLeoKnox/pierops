// Package provisioning prepares, signs and transactionally stores P10.5 drafts.
// It is not wired into Hub startup, HTTP/RPC routes or production keys.
package provisioning

import (
	"time"

	v2 "github.com/komari-monitor/komari/protocol/v2"
)

type Draft struct {
	Mode     string            `json:"mode"`
	Proposal v2.ConfigProposal `json:"proposal"`
}

// Prepare validates against a snapshot. Store.Publish repeats revision CAS
// and writes the audit event in the same transaction before publishing anything.
func Prepare(nodeUUID string, currentRevision uint64, proposal v2.ConfigProposal, now time.Time) (Draft, error) {
	if err := proposal.ValidateFor(nodeUUID, currentRevision, now); err != nil {
		return Draft{}, err
	}
	proposal.RequestedCapabilities = append([]string{}, proposal.RequestedCapabilities...)
	return Draft{Mode: "unsigned_draft", Proposal: proposal}, nil
}
