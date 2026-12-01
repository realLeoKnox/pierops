package provisioning

import (
	"crypto/tls"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/internal/machine"
	store "github.com/komari-monitor/komari/internal/provisioning"
	"github.com/komari-monitor/komari/pkg/rpc"
	"github.com/komari-monitor/komari/web/api"
)

func TestStrictPublishJSON(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, body := range []string{`null`, `[]`, `{} {}`, `{"a":1,"a":2}`, `{"a":{"b":1,"b":2}}`, `{"A":1,"a":2}`, strings.Repeat(`{"a":`, 20) + `1` + strings.Repeat(`}`, 20)} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/", strings.NewReader(body))
		var dst map[string]any
		if strictBody(c, &dst) == nil {
			t.Fatal("ambiguous JSON accepted")
		}
	}
}

func TestDisabledAndForgedMachineContext(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, h := range []*Handler{nil, NewHandler(nil, nil)} {
		r := gin.New()
		r.GET("/api/agent/config", h.MachineCurrent)
		r.GET("/api/agent/config/sync", h.MachineSync)
		r.POST("/api/agent/config/recovery", h.MachineRecovery)
		r.POST("/api/agent/config/ack", h.MachineAck)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/api/agent/config", nil))
		if w.Code != 503 {
			t.Fatal("disabled configuration did not fail closed")
		}
		w = httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/api/agent/config/sync", nil))
		if w.Code != 503 {
			t.Fatal("disabled sync did not fail closed", w.Code)
		}
		w = httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("POST", "/api/agent/config/ack", strings.NewReader(`{}`)))
		if w.Code != 503 {
			t.Fatal("default ACK enabled", w.Code)
		}

	}
	h := NewHandler(&store.Store{}, &machine.Service{})
	r := gin.New()
	r.Use(func(c *gin.Context) {
		api.SetPrincipal(c, rpc.NewAgentPrincipal("forged-node"))
		c.Set("client_uuid", "forged-node")
	})
	r.GET("/api/agent/config", h.MachineCurrent)
	r.GET("/api/agent/config/sync", h.MachineSync)
	r.POST("/api/agent/config/recovery", h.MachineRecovery)
	r.POST("/api/agent/config/ack", h.MachineAck)
	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/agent/config", nil)
	req.TLS = &tls.ConnectionState{HandshakeComplete: true, Version: tls.VersionTLS13}
	req.Header.Set("X-Client-Cert", "forged")
	r.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatal("fake TLS fields/principal manufactured tracked identity", w.Code)
	}
	w = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/api/agent/config/sync", nil)
	req.Header.Set("X-PierOps-Config-Revision", "0")
	req.TLS = &tls.ConnectionState{HandshakeComplete: true, Version: tls.VersionTLS13}
	r.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatal("forged identity synced", w.Code)
	}
	req = httptest.NewRequest("POST", "/api/agent/config/ack", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	req.TLS = &tls.ConnectionState{HandshakeComplete: true, Version: tls.VersionTLS13}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatal("forged identity acknowledged", w.Code)
	}

	req = httptest.NewRequest("GET", "/api/agent/config/sync", nil)
	req.Header.Add("X-PierOps-Config-Revision", "0")
	req.Header.Add("X-PierOps-Config-Revision", "0")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != 400 {
		t.Fatal("duplicate watermark accepted", w.Code)
	}

}

func TestAdmissionIsBounded(t *testing.T) {
	h := NewHandler(&store.Store{}, &machine.Service{})
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/", nil)
	for i := 0; i < 20; i++ {
		release, ok := h.acquire(c)
		if !ok {
			t.Fatal("unexpected admission rejection")
		}
		release()
	}
	w := httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("GET", "/", nil)
	if _, ok := h.acquire(c); ok || c.Writer.Status() != 429 {
		t.Fatal("rate bound missing")
	}
	h = NewHandler(&store.Store{}, &machine.Service{})
	for i := 0; i < cap(h.slots); i++ {
		h.slots <- struct{}{}
	}
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("GET", "/", nil)
	if _, ok := h.acquire(c); ok || c.Writer.Status() != 503 {
		t.Fatal("concurrency bound missing")
	}
}

func TestRecoveryRejectsMissingOrForgedIdentity(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, h := range []*Handler{nil, NewHandler(nil, nil), NewHandler(&store.Store{}, &machine.Service{})} {
		r := gin.New()
		r.POST("/recovery", h.MachineRecovery)
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/recovery", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Client-Cert", "forged")
		req.TLS = &tls.ConnectionState{HandshakeComplete: true, Version: tls.VersionTLS13}
		r.ServeHTTP(w, req)
		if w.Code != 503 && w.Code != 403 {
			t.Fatal("recovery admitted forged identity", w.Code)
		}
	}
}
