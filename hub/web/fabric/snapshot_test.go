package fabric

import (
	"errors"
	"testing"
	"time"

	fabricstore "github.com/komari-monitor/komari/internal/fabric"
)

func TestSnapshotSampleScopesAndDuplicateMembers(t *testing.T) {
	sample := fabricstore.InspectionResult{NetworkID: 18, DesiredRevision: 7, NodeUUID: "node-a", Peers: []fabricstore.PeerComparison{{State: "missing"}, {State: "match"}}}
	first := rememberSample("owner-a", sample)
	second := rememberSample("owner-a", sample)
	for _, tc := range []struct {
		actor   string
		network uint
		rev     int64
		refs    []string
	}{
		{"owner-b", 18, 7, []string{first}},
		{"owner-a", 19, 7, []string{first}},
		{"owner-a", 18, 8, []string{first}},
		{"owner-a", 18, 7, []string{first, second}},
		{"owner-a", 18, 7, []string{first, first}},
		{"owner-a", 18, 7, []string{first, ""}},
	} {
		if _, err := resolveSamples(tc.actor, tc.network, tc.rev, tc.refs); !errors.Is(err, fabricstore.ErrSnapshotEvidence) {
			t.Fatal("invalid references accepted", err)
		}
	}
	got, err := resolveSamples("owner-a", 18, 7, []string{first})
	if err != nil || got["node-a"].PeerIssues["missing"] != 1 || len(got["node-a"].PeerIssues) != 1 {
		t.Fatal("valid reference", err)
	}
}

func TestMixedExpiredReferencesRejectWholeBatch(t *testing.T) {
	sample := fabricstore.InspectionResult{NetworkID: 21, DesiredRevision: 3, NodeUUID: "node-a"}
	valid := rememberSample("owner-a", sample)
	sample.NodeUUID = "node-b"
	expired := rememberSample("owner-a", sample)
	if got, err := resolveSamples("owner-a", 21, 3, []string{valid, expired}); err != nil || len(got) != 2 {
		t.Fatal("missing initial references", err)
	}
	recent.Lock()
	for i := range recent.slots {
		if recent.slots[i].id == expired {
			recent.slots[i].expires = time.Now().Add(-time.Second)
		}
	}
	recent.Unlock()
	for _, ids := range [][]string{{valid, expired}, {expired, valid}} {
		if got, err := resolveSamples("owner-a", 21, 3, ids); !errors.Is(err, fabricstore.ErrSnapshotEvidence) || got != nil {
			t.Fatal("partial evidence accepted", err)
		}
	}
	if got, err := resolveSamples("owner-a", 21, 3, []string{valid}); err != nil || len(got) != 1 {
		t.Fatal("valid sample lost", err)
	}
}
