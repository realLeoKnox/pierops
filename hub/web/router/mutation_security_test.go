package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestThemeAndLogoutCannotBeChangedWithGETOrCrossSitePOST(t *testing.T) {
	router := operationRouter(t)
	for _, path := range []string{"/api/admin/theme/set?theme=default", "/api/logout"} {
		req := httptest.NewRequest("GET", path, nil)
		req.AddCookie(&http.Cookie{Name: "session_token", Value: "test-session-owner"})
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		if response.Code >= 200 && response.Code < 400 {
			t.Fatal("GET still mutates state", path, response.Code)
		}
		req = httptest.NewRequest("POST", path, strings.NewReader("{}"))
		req.AddCookie(&http.Cookie{Name: "session_token", Value: "test-session-owner"})
		req.Header.Set("Origin", "https://evil.invalid")
		req.Header.Set("Content-Type", "application/json")
		response = httptest.NewRecorder()
		router.ServeHTTP(response, req)
		if response.Code != 403 {
			t.Fatal("cross-site POST accepted", path, response.Code)
		}
	}
	// A valid non-simple JSON request can log out without access to the OTP.
	req := httptest.NewRequest("POST", "/api/logout", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: "session_token", Value: "test-session-owner"})
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	if response.Code != 302 {
		t.Fatal("valid POST logout failed", response.Code)
	}
}
