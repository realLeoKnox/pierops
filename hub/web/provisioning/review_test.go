package provisioning

import "testing"

func TestReviewIsBoundToActorNodeAndDeadline(t *testing.T) {
	h := &Handler{reviews: map[string]configurationReview{"opaque-128bit-or-more": {Actor: "owner-a", Node: "node-a", Expires: 1000}}}
	for _, test := range []struct {
		id, node, actor string
		now             int64
		ok              bool
	}{{"opaque-128bit-or-more", "node-a", "owner-a", 999, true}, {"opaque-128bit-or-more", "node-a", "owner-a", 1000, false}, {"opaque-128bit-or-more", "node-b", "owner-a", 999, false}, {"opaque-128bit-or-more", "node-a", "owner-b", 999, false}, {"unknown", "node-a", "owner-a", 999, false}} {
		if _, ok := h.reviewFor(test.id, test.node, test.actor, test.now); ok != test.ok {
			t.Fatal("review scope/deadline", test)
		}
	}
}
