//go:build !pierops_plugins && !pierops_oauth

package router

import (
	"testing"

	"github.com/gin-gonic/gin"
)

func TestTrimmedAttackSurfaceOmitsPluginAndOAuthRoutesByDefault(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r)

	registered := make(map[string]bool)
	for _, route := range r.Routes() {
		registered[route.Method+" "+route.Path] = true
	}

	for _, forbidden := range []string{
		"GET /api/oauth",
		"GET /api/oauth_callback",
		"GET /api/plugin/:short/*filepath",
		"GET /api/admin/plugin/list",
		"POST /api/admin/plugin/enabled",
		"POST /api/admin/plugin/market/install",
	} {
		if registered[forbidden] {
			t.Fatalf("trimmed default build unexpectedly registered route %q", forbidden)
		}
	}

	for _, required := range []string{
		"POST /api/login",
		"GET /api/nodes",
		"GET /api/clients/v2/rpc",
		"POST /api/clients/v2/rpc",
		"GET /api/admin/access/signing-key",
	} {
		if !registered[required] {
			t.Fatalf("core monitoring/auth route missing from trimmed default build: %q", required)
		}
	}
}
