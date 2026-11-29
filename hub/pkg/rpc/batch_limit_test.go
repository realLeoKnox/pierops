package rpc

import (
	"encoding/json"
	"testing"
)

func TestBatchLimitRejectsWholeBatchAndTrailingValues(t *testing.T) {
	for _, count := range []int{1, MaxBatchRequests, MaxBatchRequests + 1, 1000} {
		items := make([]*JsonRpcRequest, count)
		for i := range items {
			items[i] = NewRequest(i, "common:getNodes", nil)
		}
		raw, _ := json.Marshal(items)
		requests, err := ParseRequests(raw)
		if count > MaxBatchRequests {
			if err == nil || requests != nil {
				t.Fatal("oversized batch partially accepted")
			}
		} else if err != nil || len(requests) != count {
			t.Fatal("valid batch rejected")
		}
	}
	for _, raw := range []string{`[]`, `[{"jsonrpc":"2.0","method":"common:getNodes"}] {}`, `[{"jsonrpc":"2.0","method":"common:getNodes"}] null`} {
		if _, err := ParseRequests([]byte(raw)); err == nil {
			t.Fatal("empty or trailing batch accepted")
		}
	}
}
