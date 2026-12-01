package provisioning

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/komari-monitor/komari-agent/internal/mtlstransport"
	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
)

// ActivitySnapshot reports monitoring only. It grants no operational capability
// and a successful authenticated report is never proof of runtime memory.
func (r *Receiver) ActivitySnapshot(base v2.EffectiveMonitoring, local, supported []string, now time.Time) (v2.ConfigActiveReport, error) {
	return r.ActivitySnapshotMode(base, local, supported, now, true)
}

// ActivitySnapshotMode describes this process's actual monitoring opt-in. A
// retained active.json is evidence of a prior activation, not proof this process
// currently applies that overlay when local ApplyMonitoring has been disabled.
func (r *Receiver) ActivitySnapshotMode(base v2.EffectiveMonitoring, local, supported []string, now time.Time, apply bool) (v2.ConfigActiveReport, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	protection := r.checkProtection()
	report := v2.ConfigActiveReport{PolicyReported: true, CapabilityMask: v2.ConfigCapabilityMask(local), TrustGeneration: r.verifier.epoch(), TrustKeyID: v2.ConfigSigningKeyID(r.verifier.pinned), BaseReportSeconds: base.ReportSeconds, BaseBasicMinutes: base.BasicMinutes, Version: 1, AcceptedRevision: r.state.Revision, ApplyStatus: "accepted_not_applied", Effective: base}
	if p := r.verifier.policy(); p != nil {
		report.TrustKeyID = p.ActiveKeyID()
	}
	if report.AcceptedRevision == 0 {
		return report, errors.New("no accepted candidate")
	}
	if r.active != nil {
		report.ActiveRevision = r.active.Revision
		sum := sha256.Sum256(r.active.Envelope)
		report.ActiveDigest = hex.EncodeToString(sum[:])
	}
	if protection != nil || now.Unix() < r.state.AcceptedAt {
		report.ApplyStatus = "recovery_required"
		report.FailureCode = "local_state_unverifiable"
	} else if r.active != nil {
		p, e := r.validateActive(now, true, local, supported)
		if e == nil {
			report.ApplyStatus = "active"
			report.Effective = v2.EffectiveMonitoring{ReportSeconds: float64(p.Monitoring.ReportIntervalSeconds), BasicMinutes: p.Monitoring.BasicInfoMinutes}
		} else {
			envelope, e := v2.DecodeSignedConfig(bytes.NewReader(r.active.Envelope))
			var proposal v2.ConfigProposal
			if e == nil {
				proposal, e = r.verifier.verify(envelope, r.node, r.active.Revision-1, time.Unix(r.active.ActivatedAt, 0), true)
			}
			if e == nil && now.Unix() >= proposal.ExpiresAt {
				report.ApplyStatus = "expired"
				report.FailureCode = "configuration_expired"
			} else if e == nil && !r.verifier.canUse(envelope) {
				report.ApplyStatus = "trust_update_required"
				report.FailureCode = "configuration_key_untrusted"
			} else {
				report.ApplyStatus = "recovery_required"
				report.FailureCode = "local_state_unverifiable"
			}
		}
	}
	if protection == nil && r.applyFailed && report.ApplyStatus != "expired" && report.ApplyStatus != "recovery_required" && report.ApplyStatus != "trust_update_required" {
		report.ApplyStatus = "apply_failed"
		report.FailureCode = "local_validation_failed"
	}
	if protection == nil && now.Unix() >= r.state.AcceptedAt && r.historyRecovery && report.ApplyStatus != "recovery_required" && report.ApplyStatus != "trust_update_required" {
		report.ApplyStatus = "recovery_required"
		report.FailureCode = "history_recovery_required"
	}
	if !apply && report.ApplyStatus == "active" {
		report.ApplyStatus = "apply_disabled"
		report.FailureCode = "monitoring_application_disabled"
		report.Effective = base
	}
	return report, report.Validate()
}
func (r *Receiver) ReportActivity(ctx context.Context, transport *mtlstransport.Client, report v2.ConfigActiveReport) error {
	if transport == nil || transport.Metadata().NodeUUID != r.node || report.Validate() != nil {
		return errors.New("invalid activity transport or report")
	}
	b, _ := json.Marshal(report)
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, transport.URL("/api/agent/config/active"), bytes.NewReader(b))
	if e != nil {
		return e
	}
	req.Header.Set("Content-Type", "application/json")
	res, e := transport.HTTPClient(15 * time.Second).Do(req)
	if e != nil {
		return errors.New("activity report unavailable")
	}
	defer res.Body.Close()
	body, e := io.ReadAll(io.LimitReader(res.Body, 4097))
	if e != nil || len(body) > 4096 || res.StatusCode != http.StatusNoContent {
		return errors.New("activity report rejected")
	}
	return ctx.Err()
}
