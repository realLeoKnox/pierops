package machine

import (
	"context"
	"net/http"
	"strings"
	"time"
)

// ProtectIngress bounds actual socket reads before identity/body parsing.
// File streams have their own bounded transfer lifecycle and are excluded.
func ProtectIngress(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || (r.URL.Path != "/api/clients/v2/rpc" && r.URL.Path != "/api/rpc2" && r.URL.Path != "/api/login" && r.URL.Path != "/api/agent/config/ack" && r.URL.Path != "/api/agent/config/active" && !strings.HasPrefix(r.URL.Path, "/api/agent/identity/") && !strings.HasPrefix(r.URL.Path, "/api/admin/config/nodes/")) {
			next.ServeHTTP(w, r)
			return
		}
		controller := http.NewResponseController(w)
		if err := controller.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
			http.Error(w, "request deadline unavailable", 503)
			return
		}
		limit := int64(8 * 1024 * 1024)
		if r.URL.Path == "/api/login" {
			limit = 8192
		}
		if strings.HasPrefix(r.URL.Path, "/api/agent/identity/") {
			limit = 32 * 1024
		}
		if r.URL.Path == "/api/agent/config/ack" || r.URL.Path == "/api/agent/config/active" {
			limit = 4096
		}
		if strings.HasPrefix(r.URL.Path, "/api/admin/config/nodes/") {
			limit = 16 * 1024
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		defer func() { _ = r.Body.Close(); _ = controller.SetReadDeadline(time.Time{}) }()
		ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
		defer cancel()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
