package enrollment

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	enrollsvc "github.com/komari-monitor/komari/internal/enrollment"
)

// ProtectIngress runs outside Gin and identity middleware: otherwise token
// detection could read the body before the enrollment handler sets its limits.
func ProtectIngress(next http.Handler) http.Handler { return protectIngress(next, requestTimeout) }
func protectIngress(next http.Handler, timeout time.Duration) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/enrollment/v1/") {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		controller := http.NewResponseController(w)
		if err := controller.SetReadDeadline(time.Now().Add(timeout)); err != nil {
			http.Error(w, "enrollment request deadline unavailable", http.StatusServiceUnavailable)
			return
		}
		defer controller.SetReadDeadline(time.Time{})
		r.Body = http.MaxBytesReader(w, r.Body, enrollsvc.MaxEnrollmentBodyLen)
		// Drain/close under the deadline; clearing it first lets net/http block
		// while draining an incomplete body before it can flush the rejection.
		defer r.Body.Close()
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
func requireJSONEOF(dec interface{ Decode(any) error }) error {
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("only one complete JSON object is permitted")
	}
	return nil
}
