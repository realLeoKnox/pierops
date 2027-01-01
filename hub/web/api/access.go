package api

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/internal/access"
	"github.com/komari-monitor/komari/pkg/rpc"
)

func OperationMeta(c *gin.Context) *rpc.ContextMeta {
	p := GetPrincipal(c)
	if p == nil {
		p = IdentifyPrincipal(c)
	}
	session, _ := c.Cookie("session_token")
	return &rpc.ContextMeta{Principal: p, SessionToken: session, APIKeyToken: strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer ")}
}

func AuthorizeOperation(c *gin.Context, action, node string) bool {
	meta := OperationMeta(c)
	if access.Default().Authorize(meta, action, node) != nil {
		RespondError(c, http.StatusForbidden, "Operation not permitted")
		return false
	}
	c.Request = c.Request.WithContext(rpc.NewContextWithMeta(c.Request.Context(), meta))
	return true
}

// Administrative REST endpoints are owner-only except this exact route list.
// Each listed handler performs its own node/action check before doing any work.
func RequirePlatformAccess() gin.HandlerFunc {
	operations := map[string]bool{
		"GET /api/admin/2fa/status":                                  true,
		"POST /api/admin/2fa/generate":                               true,
		"POST /api/admin/2fa/enable":                                 true,
		"POST /api/admin/2fa/cancel":                                 true,
		"POST /api/admin/client/:uuid/terminal/prepare":              true,
		"GET /api/admin/client/:uuid/terminal":                       true,
		"POST /api/admin/client/:uuid/file/upload":                   true,
		"GET /api/admin/client/:uuid/file/download":                  true,
		"HEAD /api/admin/client/:uuid/file/download":                 true,
		"GET /api/admin/client/:uuid/file/preview-token":             true,
		"POST /api/admin/task/exec":                                  true,
		"GET /api/admin/task/:task_id/result/:uuid":                  true,
		"GET /api/admin/client/list":                                 true,
		"GET /api/admin/client/:uuid":                                true,
		"GET /api/admin/access/capabilities":                         true,
		"GET /api/admin/access/self":                                 true,
		"GET /api/admin/dashboard/ui":                                true,
		"GET /api/admin/dashboard/ui.js":                             true,
		"GET /api/admin/monitoring/probes/:uuid":                     true,
		"POST /api/admin/monitoring/query":                           true,
		"GET /api/admin/dashboard/summary":                           true,
		"GET /api/admin/ops/ui":                                      true,
		"GET /api/admin/ops/ui.js":                                   true,
		"GET /api/admin/docker/ui":                                   true,
		"GET /api/admin/docker/ui.js":                                true,
		"GET /api/admin/client/:uuid/docker/info":                    true,
		"GET /api/admin/client/:uuid/docker/containers":              true,
		"GET /api/admin/client/:uuid/docker/containers/:id":          true,
		"GET /api/admin/client/:uuid/docker/containers/:id/logs":     true,
		"GET /api/admin/client/:uuid/docker/containers/:id/stats":    true,
		"POST /api/admin/client/:uuid/docker/containers/:id/start":   true,
		"POST /api/admin/client/:uuid/docker/containers/:id/stop":    true,
		"POST /api/admin/client/:uuid/docker/containers/:id/restart": true,
		"GET /api/admin/fabric/ui":                                   true,
		"GET /api/admin/fabric/ui.js":                                true,
		"GET /api/admin/fabric/nodes/:uuid/status":                   true,
		"POST /api/admin/fabric/nodes/:uuid/keygen":                  true,
		"POST /api/admin/fabric/nodes/:uuid/rotate-key":              true,
	}
	return func(c *gin.Context) {
		if !operations[c.Request.Method+" "+c.FullPath()] && !AuthorizeOperation(c, access.Manage, "") {
			c.Abort()
			return
		}
		c.Next()
	}
}
