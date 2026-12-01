//go:build unix

package provisioning

import (
	"context"
	"testing"

	v2 "github.com/komari-monitor/komari/protocol/v2"
)

func TestRecoveryFixedTargetOriginalBranchAndBudgets(t *testing.T) {
	s, _, _, _ := fenceFixture(t)
	ctx := context.Background()
	var first Publication
	for i := uint64(0); i < 35; i++ {
		p, e := s.Publish(ctx, configTestNode, "owner", "recovery-"+stringRevision(i), configAt(i))
		if e != nil {
			t.Fatal(e)
		}
		if i == 0 {
			first = p
		}
	}
	if _, e := s.Sync(ctx, configTestNode, 1); e == nil {
		t.Fatal("original short sync gap bypass")
	}
	q := v2.ConfigRecoveryRequest{Version: 1, BaseRevision: 1, AnchorDigest: v2.ConfigEnvelopeDigest(first.Signed), Cursor: 1, CursorDigest: v2.ConfigEnvelopeDigest(first.Signed)}
	page, e := s.Recovery(ctx, configTestNode, q)
	if e != nil {
		t.Fatal(e)
	}
	if page.TargetRevision != 35 || page.Page.HeadRevision != 17 {
		t.Fatal(page.TargetRevision, page.Page.HeadRevision)
	}
	if _, e := s.Publish(ctx, configTestNode, "owner", "recovery-new-publish", configAt(35)); e != nil {
		t.Fatal(e)
	}
	h := v2.NewConfigHistoryHash()
	for _, e := range page.Page.Configs {
		v2.WriteConfigHistory(h, e)
	}
	for page.Page.HeadRevision < page.TargetRevision {
		q.TargetRevision = page.TargetRevision
		q.TargetDigest = page.TargetDigest
		q.HistoryDigest = page.HistoryDigest
		q.Cursor = page.Page.HeadRevision
		q.CursorDigest = v2.ConfigEnvelopeDigest(page.Page.Configs[len(page.Page.Configs)-1])
		page, e = s.Recovery(ctx, configTestNode, q)
		if e != nil {
			t.Fatal(e)
		}
		if page.TargetRevision != 35 {
			t.Fatal("moving target")
		}
		for i, e := range page.Page.Configs {
			if i > 0 {
				v2.WriteConfigHistory(h, e)
			}
		}
	}
	if page.TargetDigest != q.TargetDigest || v2.ConfigHistoryHash(h) != page.HistoryDigest {
		t.Fatal("branch mismatch")
	}
	for name, mutate := range map[string]func(*v2.ConfigRecoveryRequest){
		"anchor":     func(q *v2.ConfigRecoveryRequest) { q.AnchorDigest = page.TargetDigest },
		"target":     func(q *v2.ConfigRecoveryRequest) { q.TargetDigest = q.AnchorDigest },
		"branch":     func(q *v2.ConfigRecoveryRequest) { q.HistoryDigest = q.AnchorDigest },
		"cursor":     func(q *v2.ConfigRecoveryRequest) { q.CursorDigest = q.AnchorDigest },
		"generation": func(q *v2.ConfigRecoveryRequest) { q.TrustGeneration++ },
		"overflow":   func(q *v2.ConfigRecoveryRequest) { q.TargetRevision = 5000 },
	} {
		t.Run(name, func(t *testing.T) {
			bad := q
			mutate(&bad)
			if _, e := s.Recovery(ctx, configTestNode, bad); e == nil {
				t.Fatal("bad binding accepted")
			}
		})
	}
}
