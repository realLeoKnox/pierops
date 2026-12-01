package provisioning

import (
	"context"
	"crypto/ed25519"
	"testing"
	"time"

	v2 "github.com/komari-monitor/komari/protocol/v2"
)

func TestReviewUnsignedCASIdempotenceAndRollbackNewRevision(t *testing.T) {
	s, _, _, _ := storeFixture(t)
	ctx := context.Background()
	basis, e := s.ReviewContext(ctx, configTestNode)
	if e != nil || basis.Revision != 0 || basis.Current != nil || basis.Activity != nil {
		t.Fatal(basis, e)
	}
	if _, e = Prepare(configTestNode, basis.Revision, configAt(0), s.clock()); e != nil {
		t.Fatal(e)
	}
	if current, _ := s.ReviewContext(ctx, configTestNode); current.Revision != 0 {
		t.Fatal("preview published")
	}
	id := v2.ConfigSigningKeyID(s.signer.key.Public().(ed25519.PublicKey))
	if _, e = s.PublishReviewed(ctx, configTestNode, "owner", "expired-preview", configAt(0), 0, id, 1000, 0); e == nil {
		t.Fatal("expired preview accepted")
	}
	first, e := s.PublishReviewed(ctx, configTestNode, "owner", "review-first", configAt(0), 0, id, 1100, 0)
	if e != nil {
		t.Fatal(e)
	}
	if retry, e := s.PublishReviewed(ctx, configTestNode, "owner", "review-first", configAt(0), 0, id, 1100, 0); e != nil || retry != first {
		t.Fatal("retry", retry, e)
	}
	if _, e = s.PublishReviewed(ctx, configTestNode, "owner", "review-conflict", configAt(0), 0, id, 1100, 0); e == nil {
		t.Fatal("stale base")
	}
	if _, e = s.PublishReviewed(ctx, configTestNode, "owner", "review-trust", configAt(1), 1, id, 1100, 0); e == nil {
		t.Fatal("stale trust")
	}
	if _, e = s.PublishReviewed(ctx, configTestNode, "owner", "review-key", configAt(1), 0, id+"0", 1100, 0); e == nil {
		t.Fatal("wrong key")
	}
	p := configAt(1)
	p.Monitoring.ReportIntervalSeconds = 7
	if _, e = s.PublishReviewed(ctx, configTestNode, "owner", "review-change", p, 0, id, 1100, 0); e != nil {
		t.Fatal(e)
	}
	basis, e = s.ReviewContext(ctx, configTestNode)
	if e != nil || len(basis.History) != 2 {
		t.Fatal(basis, e)
	}
	rollback := basis.History[1]
	rollback.BaseRevision = 2
	rollback.Revision = 3
	restored, e := s.PublishReviewed(ctx, configTestNode, "owner", "review-rollback", rollback, 0, id, 1100, 0)
	if e != nil || restored.Revision != 3 {
		t.Fatal(restored, e)
	}
	if restored.Signed == first.Signed {
		t.Fatal("replayed historical signature")
	}
}

func TestReviewDeadlineRecheckedImmediatelyBeforeSigning(t *testing.T) {
	s, _, _, _ := storeFixture(t)
	calls := int64(0)
	s.clock = func() time.Time { at := time.Unix(1000+calls, 0); calls++; return at }
	id := v2.ConfigSigningKeyID(s.signer.key.Public().(ed25519.PublicKey))
	if _, e := s.PublishReviewed(context.Background(), configTestNode, "owner", "deadline-boundary", configAt(0), 0, id, 1001, 0); e == nil {
		t.Fatal("review expired while preparing transaction was signed")
	}
	var count int64
	s.db.Model(&configRevision{}).Count(&count)
	if count != 0 {
		t.Fatal("expired review persisted")
	}
}

func TestReviewRejectsChangedMachineBasis(t *testing.T) {
	s, _, _, _ := storeFixture(t)
	ctx := context.Background()
	first, e := s.Publish(ctx, configTestNode, "owner", "review-activity-first", configAt(0))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Acknowledge(ctx, configTestNode, ackSerial, ackFingerprint, publicationAck(first)); e != nil {
		t.Fatal(e)
	}
	before, e := s.ReviewContext(ctx, configTestNode)
	if e != nil || before.Activity != nil {
		t.Fatal(before, e)
	}
	report := v2.ConfigActiveReport{Version: 1, AcceptedRevision: 1, ActiveRevision: 1, ActiveDigest: first.Digest, ApplyStatus: "active", Effective: v2.EffectiveMonitoring{ReportSeconds: 3, BasicMinutes: 5}}
	activity, e := s.RecordActivity(ctx, configTestNode, ackSerial, ackFingerprint, report)
	if e != nil {
		t.Fatal(e)
	}
	id := v2.ConfigSigningKeyID(s.signer.key.Public().(ed25519.PublicKey))
	if _, e = s.PublishReviewed(ctx, configTestNode, "owner", "changed-local-basis", configAt(1), 0, id, 1100, 0); e == nil {
		t.Fatal("machine basis changed during review but published")
	}
	if _, e = s.PublishReviewed(ctx, configTestNode, "owner", "fresh-local-basis", configAt(1), 0, id, 1100, activity.AuditID); e != nil {
		t.Fatal(e)
	}
}
