package server

import (
	"github.com/gin-gonic/gin"
	"net/http/httptest"
	"testing"
)

func TestEnrollmentProxyTrustIsExplicit(t *testing.T) {
	for _, sample := range []struct{ proxies, want string }{{"", "192.0.2.10"}, {"192.0.2.10", "198.51.100.9"}, {"192.0.2.11", "192.0.2.10"}} {
		t.Setenv("PIEROPS_TRUSTED_PROXIES", sample.proxies)
		r := gin.New()
		if err := configureTrustedProxies(r); err != nil {
			t.Fatal(err)
		}
		r.GET("/", func(c *gin.Context) {
			if c.ClientIP() != sample.want {
				t.Errorf("proxy trust mismatch got=%s want=%s", c.ClientIP(), sample.want)
			}
		})
		req := httptest.NewRequest("GET", "/", nil)
		req.RemoteAddr = "192.0.2.10:1234"
		req.Header.Set("X-Forwarded-For", "198.51.100.9")
		r.ServeHTTP(httptest.NewRecorder(), req)
	}
	for _, invalid := range []string{"0.0.0.0/0", "::/0", "*", "example.invalid"} {
		t.Setenv("PIEROPS_TRUSTED_PROXIES", invalid)
		if configureTrustedProxies(gin.New()) == nil {
			t.Errorf("unsafe proxy config accepted %s", invalid)
		}
	}
}
