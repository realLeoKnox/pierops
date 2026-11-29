package utils

import (
	"github.com/gin-gonic/gin"
	"net/http/httptest"
	"testing"
)

func TestSchemeOnlyTrustsExplicitProxyPeer(t *testing.T) {
	for _, sample := range []struct{ trust, peer, url, forward, want string }{
		{"", "192.0.2.10:1234", "http://hub.test/", "https", "http"},
		{"192.0.2.10", "192.0.2.10:1234", "http://hub.test/", "https", "https"},
		{"192.0.2.0/24", "192.0.2.10:1234", "http://hub.test/", "https", "https"},
		{"192.0.2.20", "192.0.2.10:1234", "http://hub.test/", "https", "http"},
		{"0.0.0.0/0", "192.0.2.10:1234", "http://hub.test/", "https", "http"},
		{"192.0.2.10", "192.0.2.10:1234", "https://hub.test/", "http", "https"},
		{"192.0.2.10", "192.0.2.10:1234", "http://hub.test/", "https,http", "http"},
	} {
		t.Setenv("PIEROPS_TRUSTED_PROXIES", sample.trust)
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("GET", sample.url, nil)
		c.Request.RemoteAddr = sample.peer
		c.Request.Header.Set("X-Forwarded-Proto", sample.forward)
		if got := GetScheme(c); got != sample.want {
			t.Fatalf("scheme got %s want %s", got, sample.want)
		}
	}
}
