//go:build unix

package provisioning

import (
	"context"
	"github.com/komari-monitor/komari/database/models"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	"testing"
	"time"
)

func TestActivityIndependentIdempotentAndFenced(t *testing.T) {
	s, base, _, _ := fenceFixture(t)
	ctx := context.Background()
	p, e := s.Publish(ctx, configTestNode, "owner-test", "active-publish-one", configAt(0))
	if e != nil {
		t.Fatal(e)
	}
	report := v2.ConfigActiveReport{Version: 1, AcceptedRevision: 1, ActiveRevision: 1, ActiveDigest: p.Digest, ApplyStatus: "active", Effective: v2.EffectiveMonitoring{ReportSeconds: 3, BasicMinutes: 5}}
	if _, e = s.RecordActivity(ctx, configTestNode, ackSerial, ackFingerprint, report); e == nil {
		t.Fatal("activity without candidate ACK")
	}
	if _, e = s.Acknowledge(ctx, configTestNode, ackSerial, ackFingerprint, publicationAck(p)); e != nil {
		t.Fatal(e)
	}
	a, e := s.RecordActivity(ctx, configTestNode, ackSerial, ackFingerprint, report)
	if e != nil {
		t.Fatal(e)
	}
	if a.Report != report || a.AuditID == 0 || a.ActiveExpiresAt != 1100 {
		t.Fatal(a)
	}
	seq := s.fence.ledger.Committed.Sequence
	repeat, e := s.RecordActivity(ctx, configTestNode, ackSerial, ackFingerprint, report)
	if e != nil || repeat != a || s.fence.ledger.Committed.Sequence != seq {
		t.Fatal("identical heartbeat changed durable audit", e)
	}
	if _, e = base.Activity(ctx, configTestNode); e == nil {
		t.Fatal("unfenced read bypass")
	}
	if _, e = base.RecordActivity(ctx, configTestNode, ackSerial, ackFingerprint, report); e == nil {
		t.Fatal("unfenced write bypass")
	}
	bad := report
	bad.Effective.ReportSeconds = 2
	if _, e = s.RecordActivity(ctx, configTestNode, ackSerial, ackFingerprint, bad); e == nil {
		t.Fatal("false effective signed parameters")
	}
	bad = report
	bad.ActiveDigest = "abababababababababababababababababababababababababababababababab"
	if _, e = s.RecordActivity(ctx, configTestNode, ackSerial, ackFingerprint, bad); e == nil {
		t.Fatal("wrong envelope digest")
	}
	state, e := s.Activity(ctx, configTestNode)
	if e != nil || state.Activity == nil || *state.Activity != a {
		t.Fatal(state, e)
	}
	// Active reports are covered by the same external digest, not a side table
	// or audit namespace omitted from rollback checks.
	if e = s.db.Model(&models.OperationAudit{}).Where("id = ?", a.AuditID).Update("details", "{}").Error; e != nil {
		t.Fatal(e)
	}
	if _, e = s.Activity(ctx, configTestNode); e == nil {
		t.Fatal("tampered activity bypassed fence")
	}
}
func TestActivityExpirationAndMonotoneAcceptedRevision(t *testing.T) {
	s, db, _, now := storeFixture(t)
	ctx := context.Background()
	p, e := s.Publish(ctx, configTestNode, "owner-test", "active-first", configAt(0))
	if e != nil {
		t.Fatal(e)
	}
	s.Acknowledge(ctx, configTestNode, ackSerial, ackFingerprint, publicationAck(p))
	r := v2.ConfigActiveReport{Version: 1, AcceptedRevision: 1, ActiveRevision: 1, ActiveDigest: p.Digest, ApplyStatus: "active", Effective: v2.EffectiveMonitoring{ReportSeconds: 3, BasicMinutes: 5}}
	if _, e = s.RecordActivity(ctx, configTestNode, ackSerial, ackFingerprint, r); e != nil {
		t.Fatal(e)
	}
	*now = time.Unix(1101, 0)
	if _, e = s.RecordActivity(ctx, configTestNode, ackSerial, ackFingerprint, r); e == nil {
		t.Fatal("expired active success claim")
	}
	r.ApplyStatus = "expired"
	r.FailureCode = "configuration_expired"
	r.Effective.ReportSeconds = 7
	if _, e = s.RecordActivity(ctx, configTestNode, ackSerial, ackFingerprint, r); e != nil {
		t.Fatal(e)
	}
	p2 := configAt(1)
	p2.IssuedAt = 1101
	p2.ExpiresAt = 1200
	second, e := s.Publish(ctx, configTestNode, "owner-test", "active-second", p2)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Acknowledge(ctx, configTestNode, ackSerial, ackFingerprint, publicationAck(second)); e != nil {
		t.Fatal(e)
	}
	if _, e = s.RecordActivity(ctx, configTestNode, ackSerial, ackFingerprint, r); e == nil {
		t.Fatal("old accepted revision report after successor ACK")
	}
	r.AcceptedRevision = 2
	if _, e = s.RecordActivity(ctx, configTestNode, ackSerial, ackFingerprint, r); e != nil {
		t.Fatal("valid old expired activity with new candidate", e)
	}
	var count int64
	db.Model(&models.OperationAudit{}).Where("action = ?", "config.active").Count(&count)
	if count != 3 {
		t.Fatal("unexpected activity audit growth", count)
	}
}
