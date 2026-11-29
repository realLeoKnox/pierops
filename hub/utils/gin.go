package utils

import (
	"github.com/gin-gonic/gin"
	"net"
	"os"
	"strings"
)

// https://github.com/labstack/echo/blob/98ca08e7dd64075b858e758d6693bf9799340756/context.go#L275-L294
func GetScheme(c *gin.Context) string {
	// Can't use `r.Request.URL.Scheme`
	// See: https://groups.google.com/forum/#!topic/golang-nuts/pMUkBlQBDF0
	if c.Request.TLS != nil {
		return "https"
	}

	remote, _, err := net.SplitHostPort(c.Request.RemoteAddr)
	peer := net.ParseIP(remote)
	trusted := false
	if err == nil && peer != nil {
		for _, raw := range strings.Split(os.Getenv("PIEROPS_TRUSTED_PROXIES"), ",") {
			entry := strings.TrimSpace(raw)
			if ip := net.ParseIP(entry); ip != nil && ip.Equal(peer) {
				trusted = true
				break
			}
			_, prefix, e := net.ParseCIDR(entry)
			if e == nil {
				ones, _ := prefix.Mask.Size()
				if ones > 0 && prefix.Contains(peer) {
					trusted = true
					break
				}
			}
		}
	}
	if trusted {
		// Accept one exact scheme; never trust arbitrary aliases or comma lists.
		scheme := c.GetHeader("X-Forwarded-Proto")
		if scheme == "https" || scheme == "http" {
			return scheme
		}
	}
	return "http"
}

func GetCallbackURL(c *gin.Context) string {
	scheme := GetScheme(c)
	host := c.Request.Host
	return scheme + "://" + host + "/api/oauth_callback"
}
