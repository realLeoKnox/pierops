package router

import (
	"strings"
	"testing"
)

func TestDefaultConfigurationRoutesRemainDisabled(t *testing.T) {
	r := operationRouter(t)
	for _, methodPath := range []struct{ method, path string }{
		{"POST", "/api/admin/config/nodes/node-a/publish"},
		{"POST", "/api/admin/config/nodes/node-a/preview"},
		{"POST", "/api/admin/config/nodes/node-a/review-publish"},
		{"GET", "/api/admin/config/nodes/node-a/context"},
		{"GET", "/api/admin/config/nodes/node-a/current"},
		{"GET", "/api/admin/config/nodes/node-a/receipt"},
	} {
		if response := roleRequest(r, "owner", methodPath.method, methodPath.path, map[string]any{}); response.Code != 503 {
			t.Fatalf("default config service unexpectedly active: %d", response.Code)
		}
		if response := roleRequest(r, "operator", methodPath.method, methodPath.path, map[string]any{}); response.Code != 403 {
			t.Fatalf("non-owner config access: %d", response.Code)
		}
	}
	for _, route := range r.Routes() {
		if strings.HasPrefix(route.Path, "/api/agent/config") {
			t.Fatal("machine config route registered on management listener")
		}
	}
}
