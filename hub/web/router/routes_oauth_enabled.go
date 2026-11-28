//go:build pierops_oauth

package router

import (
	"github.com/gin-gonic/gin"
	public_api "github.com/komari-monitor/komari/web/api/public"
)

func registerPublicOAuthRoutes(r *gin.Engine) {
	r.GET("/api/oauth", public_api.OAuth)
	r.GET("/api/oauth_callback", public_api.OAuthCallback)
}
