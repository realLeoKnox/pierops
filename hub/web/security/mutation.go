package security

import (
	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/utils"
	"net/http"
	"net/url"
	"strings"
)

// CheckBrowserMutation protects state changes independently of optional CORS.
// JSON/custom headers are non-simple browser requests. HTTPS origins can
// terminate at a proxy; insecure origins cannot target an actual HTTPS request.
func CheckBrowserMutation(c *gin.Context) bool {
	c.Header("Cache-Control", "no-store")
	if c.GetHeader("Sec-Fetch-Site") == "cross-site" {
		c.AbortWithStatus(http.StatusForbidden)
		return false
	}
	origin := c.GetHeader("Origin")
	if origin != "" {
		parsed, err := url.Parse(origin)
		if err != nil || parsed.User != nil || parsed.Opaque != "" || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.ForceQuery || strings.Contains(origin, "#") || !strings.EqualFold(parsed.Host, c.Request.Host) || (parsed.Scheme != "https" && (parsed.Scheme != "http" || utils.GetScheme(c) != "http")) {
			c.AbortWithStatus(http.StatusForbidden)
			return false
		}
	} else if c.ContentType() != "application/json" && c.GetHeader("X-Requested-With") != "PierOps" && !IsAPIKeyRequest(c.Request) {
		c.AbortWithStatus(http.StatusForbidden)
		return false
	}
	return true
}
func RequireBrowserMutation() gin.HandlerFunc {
	return func(c *gin.Context) {
		if CheckBrowserMutation(c) {
			c.Next()
		}
	}
}
func RequireAdminMutation() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead || c.Request.Method == http.MethodOptions {
			c.Next()
			return
		}
		RequireBrowserMutation()(c)
	}
}
