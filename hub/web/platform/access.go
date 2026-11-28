package platform

import (
	_ "embed"
	"net/http"

	"github.com/gin-gonic/gin"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	agent_runtime "github.com/komari-monitor/komari/web/agent"
)

//go:embed access.html
var accessPage []byte

//go:embed access.js
var accessScript []byte

func AccessPage(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, "text/html; charset=utf-8", accessPage)
}

func AccessScript(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, "text/javascript; charset=utf-8", accessScript)
}

func SigningKeyInfo(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	pub, keyID, ok := agent_runtime.SigningPublicKeyInfo()
	if !ok {
		c.JSON(http.StatusServiceUnavailable, gin.H{"status": "error", "message": "operation ticket signing key unavailable"})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"status":         "success",
		"public_key":     pub,
		"key_id":         keyID,
		"policy_version": v2.ControlPolicyVersion,
		"ticket_version": v2.TicketVersion,
	})
}
