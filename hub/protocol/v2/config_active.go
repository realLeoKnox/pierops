package v2

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
)

// ConfigActiveReport is a machine-authenticated claim, never remote attestation.
// Candidate ACK remains a separate unchanged protocol.
type ConfigActiveReport struct {
	PolicyReported    bool                `json:"local_policy_reported,omitempty"`
	CapabilityMask    uint16              `json:"local_capability_mask,omitempty"`
	Version           int                 `json:"version"`
	AcceptedRevision  uint64              `json:"accepted_revision"`
	ActiveRevision    uint64              `json:"active_revision"`
	ActiveDigest      string              `json:"active_envelope_digest"`
	ApplyStatus       string              `json:"apply_status"`
	Effective         EffectiveMonitoring `json:"effective_monitoring"`
	FailureCode       string              `json:"failure_code"`
	TrustGeneration   uint64              `json:"trust_generation,omitempty"`
	TrustKeyID        string              `json:"trust_key_id,omitempty"`
	BaseReportSeconds float64             `json:"base_report_interval_seconds,omitempty"`
	BaseBasicMinutes  int                 `json:"base_basic_info_minutes,omitempty"`
}
type EffectiveMonitoring struct {
	ReportSeconds float64 `json:"report_interval_seconds"`
	BasicMinutes  int     `json:"basic_info_minutes"`
}

func (r ConfigActiveReport) Validate() error {
	if r.Version != 1 || r.AcceptedRevision == 0 || r.AcceptedRevision > math.MaxInt64 || r.ActiveRevision > r.AcceptedRevision || r.Effective.ReportSeconds < 1 || math.IsNaN(r.Effective.ReportSeconds) || math.IsInf(r.Effective.ReportSeconds, 0) || r.Effective.BasicMinutes < 1 {
		return errors.New("invalid active configuration report")
	}
	if r.ActiveRevision == 0 {
		if r.ActiveDigest != "" {
			return errors.New("unexpected active digest")
		}
	} else {
		if (ConfigAck{Version: 1, Mode: ConfigCandidateAccepted, Revision: r.ActiveRevision, Digest: r.ActiveDigest}).Validate() != nil {
			return errors.New("invalid active digest")
		}
	}
	if r.CapabilityMask > 511 || !r.PolicyReported && r.CapabilityMask != 0 {
		return errors.New("invalid local policy report")
	}
	if r.TrustGeneration > math.MaxInt64 || r.TrustGeneration > 0 && r.TrustKeyID == "" || r.TrustKeyID != "" && !ValidConfigKeyID(r.TrustKeyID) {
		return ErrConfigTrust
	}
	if r.BaseReportSeconds != 0 || r.BaseBasicMinutes != 0 {
		if r.BaseReportSeconds < 1 || math.IsNaN(r.BaseReportSeconds) || math.IsInf(r.BaseReportSeconds, 0) || r.BaseBasicMinutes < 1 {
			return errors.New("invalid base monitoring report")
		}
	}
	switch r.ApplyStatus {
	case "active":
		if r.ActiveRevision == 0 || r.FailureCode != "" {
			return errors.New("invalid active claim")
		}
	case "accepted_not_applied":
		if r.ActiveRevision != 0 || r.FailureCode != "" {
			return errors.New("invalid candidate-only claim")
		}
	case "expired":
		if r.ActiveRevision == 0 || r.FailureCode != "configuration_expired" {
			return errors.New("invalid expiration claim")
		}
	case "apply_disabled":
		if r.ActiveRevision == 0 || r.FailureCode != "monitoring_application_disabled" {
			return errors.New("invalid disabled monitoring claim")
		}
	case "apply_failed":
		if r.FailureCode != "local_validation_failed" {
			return errors.New("invalid apply failure")
		}
	case "trust_update_required":
		if r.FailureCode != "configuration_key_untrusted" {
			return ErrConfigTrust
		}
	case "recovery_required":
		if r.FailureCode != "local_state_unverifiable" && r.FailureCode != "history_recovery_required" {
			return errors.New("invalid recovery claim")
		}
	default:
		return errors.New("unknown active report status")
	}
	return nil
}
func DecodeConfigActiveReport(reader io.Reader) (ConfigActiveReport, error) {
	var r ConfigActiveReport
	b, e := io.ReadAll(io.LimitReader(reader, MaxConfigAckBytes+1))
	if e != nil || len(b) > MaxConfigAckBytes {
		return r, errors.New("active report limit")
	}
	if e = json.Unmarshal(b, &r); e != nil {
		return r, e
	}
	canonical, e := json.Marshal(r)
	if e != nil || !bytes.Equal(b, canonical) {
		return r, errors.New("noncanonical active report")
	}
	return r, r.Validate()
}

var configurationCapabilityOrder = []string{"command.exec", "terminal.open", "file.read", "file.write", "docker.read", "docker.write", "network.read", "network.interface.write", "network.key.rotate"}

// Local policy telemetry is advisory machine self-report, never authorization.
func ConfigCapabilityMask(values []string) uint16 {
	var mask uint16
	for i, name := range configurationCapabilityOrder {
		for _, v := range values {
			if v == name {
				mask |= 1 << i
			}
		}
	}
	return mask
}
func ConfigCapabilityNames(mask uint16) []string {
	out := []string{}
	for i, name := range configurationCapabilityOrder {
		if mask&(1<<i) != 0 {
			out = append(out, name)
		}
	}
	return out
}
