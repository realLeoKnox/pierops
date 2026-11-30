package provisioning

import (
	"crypto/tls"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/internal/machine"
	store "github.com/komari-monitor/komari/internal/provisioning"
)

func TestActivityDisabledAndForgedTransport(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, h := range []*Handler{nil, NewHandler(nil, nil), NewHandler(&store.Store{}, &machine.Service{})} {
		r := gin.New()
		r.POST("/active", h.MachineActive)
		req := httptest.NewRequest("POST", "/active", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Client-Cert", "invented")
		req.TLS = &tls.ConnectionState{HandshakeComplete: true, Version: tls.VersionTLS13}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		want := 503
		if h != nil && h.store != nil {
			want = 403
		}
		if w.Code != want {
			t.Fatal("forged/disabled activity", w.Code, want)
		}
	}
}
func TestActivityFreshnessIsBoundedAndNeverRestoredFromAudit(t *testing.T) {
	h := NewHandler(nil, nil)
	node := "11111111-1111-4111-8111-111111111111"
	if len(h.seen) != 0 {
		t.Fatal("freshness invented at bootstrap")
	}
	h.noteActivity(store.Activity{NodeUUID: node, AuditID: 2})
	h.noteActivity(store.Activity{NodeUUID: node, AuditID: 1})
	if h.seen[node].audit != 2 || h.seen[node].at < time.Now().Unix()-1 {
		t.Fatal("late old report replaced new freshness")
	}
	restarted := NewHandler(nil, nil)
	if len(restarted.seen) != 0 {
		t.Fatal("durable audit treated as fresh heartbeat")
	}
	for i := 0; i < 1100; i++ {
		h.noteActivity(store.Activity{NodeUUID: strings.Repeat("x", i%40) + string(rune(1000+i)), AuditID: 3})
	}
	if len(h.seen) > 1024 {
		t.Fatal("unbounded heartbeat memory")
	}
}
