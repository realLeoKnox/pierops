package fabric

import (
	"errors"
	"testing"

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
