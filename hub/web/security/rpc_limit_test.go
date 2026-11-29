package security

import (
	"github.com/gin-gonic/gin"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
)

type observedBody struct{ reads int }

func (b *observedBody) Read(p []byte) (int, error) { b.reads++; return 0, io.EOF }
func (*observedBody) Close() error                 { return nil }
func TestRPCAdmissionRejectsBeforeIdentityBodyRead(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	_ = router.SetTrustedProxies(nil)
	guard := NewRPCGuard()
	router.Use(guard.Middleware())
	router.Use(func(c *gin.Context) { _, _ = io.ReadAll(c.Request.Body); c.Next() })
	router.POST("/api/rpc2", func(c *gin.Context) { c.Status(204) })
	for i := 0; i < 33; i++ {
		body := &observedBody{}
		req := httptest.NewRequest("POST", "/api/rpc2", nil)
		req.Body = body
		req.RemoteAddr = "192.0.2.10:1000"
		req.Header.Set("X-Forwarded-For", "198.51.100.99")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		if i < 32 && response.Code != 204 {
			t.Fatal("admission rejected too early")
		}
		if i == 32 && (response.Code != 429 || body.reads != 0) {
			t.Fatal("rate rejection occurred after body allocation")
		}
	}
}
func TestRPCBoundsWorkersAndChargesVerifiedPrincipalAcrossIPs(t *testing.T) {
	guard := NewRPCGuard()
	var releases []func()
	context := func(ip string) *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/api/rpc2", strings.NewReader("{}"))
		c.Request.RemoteAddr = ip + ":1000"
		return c
	}
	for i := 0; i < 8; i++ {
		done, ok := guard.Admit(context("192.0.2.1"))
		if !ok {
			t.Fatal("early worker rejection")
		}
		releases = append(releases, done)
	}
	if _, ok := guard.Admit(context("192.0.2.1")); ok {
		t.Fatal("unbounded concurrent RPC bodies")
	}
	for _, done := range releases {
		done()
	}
	if !guard.Charge(context("192.0.2.1"), "user:verified", 32) || !guard.Charge(context("192.0.2.2"), "user:verified", 32) {
		t.Fatal("early principal rejection")
	}
	if guard.Charge(context("192.0.2.3"), "user:verified", 1) {
		t.Fatal("same verified principal bypassed quota with a different IP")
	}
}
