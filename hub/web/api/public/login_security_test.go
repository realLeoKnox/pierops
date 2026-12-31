package public

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/database/accounts"
	"github.com/pquerna/otp/totp"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLoginAdmissionBoundsIPAccountGlobalAndWorkers(t *testing.T) {
	now := time.Now()
	g := newLoginAdmission()
	release := []func(){}
	for i := 0; i < 4; i++ {
		done, ok := g.begin("192.0.2.1", now)
		if !ok {
			t.Fatal("early concurrency rejection")
		}
		release = append(release, done)
	}
	if _, ok := g.begin("192.0.2.2", now); ok {
		t.Fatal("unbounded password work")
	}
	for _, done := range release {
		done()
	}
	for i := 0; i < 6; i++ {
		if !g.account("owner", now) {
			t.Fatal("early account limit")
		}
	}
	if g.account(" OWNER ", now) {
		t.Fatal("account case variants bypassed budget")
	}
	for i := 0; i < 20; i++ {
		done, ok := g.begin("192.0.2.3", now)
		if ok {
			done()
		}
	}
	if _, ok := g.begin("192.0.2.4", now); ok {
		t.Fatal("global limit bypassed by fresh IP")
	}
	fresh := newLoginAdmission()
	for i := 0; i < 12; i++ {
		done, ok := fresh.begin("192.0.2.8", now)
		if !ok {
			t.Fatal("unexpected early IP rejection")
		}
		done()
	}
	if _, ok := fresh.begin("192.0.2.8", now); ok {
		t.Fatal("IP budget bypassed")
	}
}
func TestLoginRejectsOversizedBodiesAndUsesGenericCredentialFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	loginGuardMu.Lock()
	old := loginGuard
	loginGuard = newLoginAdmission()
	loginGuardMu.Unlock()
	defer func() { loginGuardMu.Lock(); loginGuard = old; loginGuardMu.Unlock() }()
	router := gin.New()
	router.POST("/login", Login)
	if _, err := accounts.CreateAccount("security-login", "test-only password"); err != nil {
		t.Fatal(err)
	}
	defer accounts.DeleteAccountByUsername("security-login")
	for _, body := range []string{`{"username":"security-login","password":"incorrect"}`, `{"username":"missing-security-user","password":"incorrect"}`} {
		req := httptest.NewRequest("POST", "/login", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != 401 || !strings.Contains(w.Body.String(), "Invalid credentials") {
			t.Fatal("credential failure disclosed user state", w.Code, w.Body.String())
		}
	}
	req := httptest.NewRequest("POST", "/login", bytes.NewReader(bytes.Repeat([]byte("x"), 8193)))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != 400 {
		t.Fatal("oversized login accepted", w.Code)
	}
}

func TestLoginIPBudgetIgnoresUntrustedForwardedHeaders(t *testing.T) {
	loginGuardMu.Lock()
	old := loginGuard
	loginGuard = newLoginAdmission()
	loginGuardMu.Unlock()
	defer func() { loginGuardMu.Lock(); loginGuard = old; loginGuardMu.Unlock() }()
	router := gin.New()
	_ = router.SetTrustedProxies(nil)
	router.POST("/login", Login)
	for i := 0; i < 13; i++ {
		req := httptest.NewRequest("POST", "/login", strings.NewReader("{}"))
		req.RemoteAddr = "192.0.2.19:1234"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("198.51.100.%d", i+1))
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		want := 400
		if i == 12 {
			want = 429
		}
		if response.Code != want {
			t.Fatalf("IP limit bypassed: %d %d", i, response.Code)
		}
	}
}

func TestLoginSecondFactorAndGenericFailure(t *testing.T) {
	loginGuardMu.Lock()
	old := loginGuard
	loginGuard = newLoginAdmission()
	loginGuardMu.Unlock()
	t.Cleanup(func() { loginGuardMu.Lock(); loginGuard = old; loginGuardMu.Unlock() })
	user, err := accounts.CreateAccount("login-factor-test", "temporary-login-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { accounts.DeleteAccountByUsername(user.Username) })
	secret, _, err := accounts.Generate2Fa(user.Username)
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.Enable2Fa(user, secret); err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	router.POST("/api/login", Login)
	request := func(password, code string) *httptest.ResponseRecorder {
		t.Helper()
		data := map[string]string{"username": user.Username, "password": password}
		if code != "" {
			data["2fa_code"] = code
		}
		body, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", "https://hub.example.test/api/login", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}
	rejected := request("incorrect", "")
	for _, w := range []*httptest.ResponseRecorder{rejected, request("temporary-login-test", ""), request("temporary-login-test", "invalid")} {
		if w.Code != 401 || w.Body.String() != rejected.Body.String() || !strings.Contains(w.Body.String(), "Invalid credentials") || len(w.Result().Cookies()) != 0 {
			t.Fatal("credential rejection disclosed factor state or issued a cookie")
		}
	}
	code, err := totp.GenerateCode(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	w := request("temporary-login-test", code)
	cookies := w.Result().Cookies()
	if w.Code != 200 || len(cookies) != 1 || cookies[0].Name != "session_token" || cookies[0].Value == "" || !cookies[0].HttpOnly || !cookies[0].Secure {
		t.Fatal("valid code did not issue a secure session", w.Code)
	}
	if strings.Contains(w.Body.String(), cookies[0].Value) || strings.Contains(w.Body.String(), "session_token") || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("session exposed in response or cacheable login")
	}
	if _, err := accounts.GetSession(cookies[0].Value); err != nil {
		t.Fatal("missing active session")
	}
	router.POST("/api/logout", Logout)
	req := httptest.NewRequest("POST", "https://example.test/api/logout", nil)
	req.AddCookie(cookies[0])
	out := httptest.NewRecorder()
	router.ServeHTTP(out, req)
	expired := out.Result().Cookies()
	if out.Code != 302 || len(expired) != 1 || expired[0].MaxAge >= 0 || expired[0].Value != "" || out.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("logout must expire the cookie and prevent caching")
	}
	if _, err := accounts.GetSession(cookies[0].Value); err == nil {
		t.Fatal("logged-out session still active")
	}
}
