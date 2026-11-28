package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEnrollmentAdministrationRejectsCrossSiteAndSimpleBodies(t *testing.T) {
	r := operationRouter(t)
	for _, route := range []string{"/api/admin/enrollment/grants", "/api/admin/enrollment/grants/test/revoke", "/api/admin/identity/nodes/test/manage"} {
		for _, sample := range []struct {
			role, origin, content string
			status                int
		}{
			{"operator", "https://example.com", "application/json", 403},
			{"owner", "https://evil.example", "application/json", 403},
			{"owner", "http://example.com", "application/json", 403},
			{"owner", "https://user@example.com", "application/json", 403},
			{"owner", "https://example.com/path", "application/json", 403},
			{"owner", "https://example.com/?query=1", "application/json", 403},
			{"owner", "ftp://example.com", "application/json", 403},
			{"owner", "https://example.com", "text/plain", 415},
		} {
			request := httptest.NewRequest("POST", route, strings.NewReader(`{}`))
			request.AddCookie(&http.Cookie{Name: "session_token", Value: "test-session-" + sample.role})
			request.Header.Set("Content-Type", sample.content)
			request.Header.Set("Origin", sample.origin)
			response := httptest.NewRecorder()
			r.ServeHTTP(response, request)
			if response.Code != sample.status {
				t.Fatalf("%s %s: status=%d want=%d body=%s", route, sample.role, response.Code, sample.status, response.Body)
			}
		}
	}
}
