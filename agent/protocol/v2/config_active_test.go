package v2

import (
	"bytes"
	"encoding/json"
	"math"
	"testing"
)

func TestConfigActiveReportStrictIndependentContract(t *testing.T) {
	report := ConfigActiveReport{Version: 1, AcceptedRevision: 2, ActiveRevision: 1, ActiveDigest: "abababababababababababababababababababababababababababababababab", ApplyStatus: "active", Effective: EffectiveMonitoring{ReportSeconds: 3, BasicMinutes: 5}}
	raw, _ := json.Marshal(report)
	if _, e := DecodeConfigActiveReport(bytes.NewReader(raw)); e != nil {
		t.Fatal(e)
	}
	for _, bad := range [][]byte{append(append([]byte{}, raw...), '\n'), bytes.Replace(raw, []byte(`"version":1`), []byte(`"version":1,"version":1`), 1), bytes.Replace(raw, []byte(`"version":1`), []byte(`"version":1,"node_uuid":"self-selected"`), 1), bytes.Replace(raw, []byte(`"active"`), []byte(`"applied"`), 1)} {
		if _, e := DecodeConfigActiveReport(bytes.NewReader(bad)); e == nil {
			t.Fatal("noncanonical/unknown input accepted")
		}
	}
	for _, mutate := range []func(*ConfigActiveReport){func(r *ConfigActiveReport) { r.ActiveRevision = 3 }, func(r *ConfigActiveReport) { r.ActiveDigest = "" }, func(r *ConfigActiveReport) { r.Effective.ReportSeconds = math.Inf(1) }, func(r *ConfigActiveReport) { r.Effective.ReportSeconds = 0 }, func(r *ConfigActiveReport) { r.FailureCode = "arbitrary" }, func(r *ConfigActiveReport) { r.ApplyStatus = "accepted_not_applied" }} {
		bad := report
		mutate(&bad)
		if bad.Validate() == nil {
			t.Fatal("invalid activity accepted")
		}
	}
	if (ConfigAck{Version: 1, Mode: ConfigCandidateAccepted, Revision: 2, Digest: report.ActiveDigest}).Validate() != nil {
		t.Fatal("candidate ACK changed")
	}
	for _, code := range []string{"local_state_unverifiable", "history_recovery_required"} {
		r := report
		r.ApplyStatus = "recovery_required"
		r.FailureCode = code
		if r.Validate() != nil {
			t.Fatal("known recovery code rejected", code)
		}
	}

}

func TestLocalPolicyTelemetryAndDisabledApplication(t *testing.T) {
	names := ConfigCapabilityNames(511)
	if len(names) != 9 || ConfigCapabilityMask(names) != 511 {
		t.Fatal("capability telemetry mismatch")
	}
	r := ConfigActiveReport{Version: 1, AcceptedRevision: 1, ActiveRevision: 1, ActiveDigest: "abababababababababababababababababababababababababababababababababababababababababab", ApplyStatus: "apply_disabled", FailureCode: "monitoring_application_disabled", Effective: EffectiveMonitoring{ReportSeconds: 7, BasicMinutes: 3}, PolicyReported: true}
	r.ActiveDigest = string(bytes.Repeat([]byte{'a'}, 64))
	if r.Validate() != nil {
		t.Fatal("disabled application rejected")
	}
	r.CapabilityMask = 512
	if r.Validate() == nil {
		t.Fatal("unknown capability mask")
	}
	r.CapabilityMask = 1
	r.PolicyReported = false
	if r.Validate() == nil {
		t.Fatal("unattributed policy")
	}
}
