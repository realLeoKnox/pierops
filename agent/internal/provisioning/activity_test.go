//go:build unix

package provisioning

import (
	"bytes"
	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
	"os"
	"testing"
)

func TestCandidateOnlyRuntimeDoesNotClaimRetainedOverlay(t *testing.T) {
	dir, v, key, now := receiverFixture(t)
	fence := t.TempDir()
	os.Chmod(fence, 0700)
	r, e := OpenProtectedReceiver(dir, fence, receiverNode, v, now, true)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	if _, e = r.Accept(bytes.NewReader(receiverConfig(t, key, 0, now)), nil, nil, now); e != nil {
		t.Fatal(e)
	}
	if e = r.Activate(nil, nil, now); e != nil {
		t.Fatal(e)
	}
	base := v2.EffectiveMonitoring{ReportSeconds: 7, BasicMinutes: 3}
	report, e := r.ActivitySnapshotMode(base, nil, nil, now, false)
	if e != nil || report.ApplyStatus != "apply_disabled" || report.FailureCode != "monitoring_application_disabled" || report.Effective != base || report.ActiveRevision != 1 {
		t.Fatal(report, e)
	}
}
