package platform

import (
	_ "embed"
	"net/http"

	"github.com/gin-gonic/gin"
)

//go:embed fabric.html
var fabricPage []byte

//go:embed fabric.js
var fabricMain string

//go:embed fabric-history.js
var fabricHistory string

//go:embed fabric-alerts.js
var fabricAlerts string

//go:embed fabric-patrol.js
var fabricPatrol string

//go:embed fabric-overview.js
var fabricOverview string

var fabricScript = []byte(fabricMain + "\n" + fabricAlerts + "\n" + fabricHistory + "\n" + fabricPatrol + "\n" + fabricOverview)

func FabricPage(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, "text/html; charset=utf-8", fabricPage)
}

func FabricScript(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, "text/javascript; charset=utf-8", fabricScript)
}
