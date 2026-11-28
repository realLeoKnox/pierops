package platform

import (
	_ "embed"
	"net/http"

	"github.com/gin-gonic/gin"
)

//go:embed enrollment.html
var enrollmentPage []byte

//go:embed enrollment.js
var enrollmentScript []byte

func EnrollmentPage(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, "text/html; charset=utf-8", enrollmentPage)
}

func EnrollmentScript(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, "text/javascript; charset=utf-8", enrollmentScript)
}
