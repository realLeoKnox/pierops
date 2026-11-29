package jsonrpc

import (
	"context"
	"encoding/json"
	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/pkg/rpc"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestOversizedRPCBatchHasNoPartialDispatchAndCancellationStopsWork(t *testing.T) {
	var calls atomic.Int32
	method := "common:auditBudgetProbe"
	if err := Register("auditBudgetProbe", func(context.Context, *rpc.JsonRpcRequest) (any, *rpc.JsonRpcError) { calls.Add(1); return true, nil }); err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	router.POST("/api/rpc2", NewHandler())
	items := make([]*rpc.JsonRpcRequest, rpc.MaxBatchRequests+1)
	for i := range items {
		items[i] = rpc.NewRequest(i, method, nil)
	}
	raw, _ := json.Marshal(items)
	req := httptest.NewRequest("POST", "/api/rpc2", strings.NewReader(string(raw)))
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	if response.Code != 400 || calls.Load() != 0 {
		t.Fatal("oversized batch dispatched a partial prefix", response.Code, calls.Load())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result := Dispatch(ctx, &rpc.ContextMeta{Principal: rpc.NewAnonymousPrincipal()}, rpc.NewRequest(1, method, nil))
	if result.Error == nil || result.Error.Code != rpc.DeadlineExceeded || calls.Load() != 0 {
		t.Fatal("canceled dispatch executed business method")
	}
}
