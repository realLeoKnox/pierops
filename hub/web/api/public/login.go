package public

import (
	"encoding/json"
	"github.com/komari-monitor/komari/internal/password"
	"io"
	"net/http"
	"time"

	"github.com/komari-monitor/komari/database/accounts"
	"github.com/komari-monitor/komari/database/auditlog"
	"github.com/komari-monitor/komari/internal/config"
	"github.com/komari-monitor/komari/utils"
	"github.com/komari-monitor/komari/web/api"

	"github.com/gin-gonic/gin"
)

type LoginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	TwoFa    string `json:"2fa_code"`
}

const sessionCookieMaxAge = 2592000

func setSessionCookie(c *gin.Context, value string, maxAge int) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     "session_token",
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		Secure:   utils.GetScheme(c) == "https",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

func Login(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	guard := currentLoginGuard()
	release, ok := guard.begin(c.ClientIP(), time.Now())
	if !ok {
		c.Header("Retry-After", "10")
		api.RespondError(c, 429, "Login temporarily unavailable; try again later")
		return
	}
	defer release()
	if c.ContentType() != "application/json" {
		api.RespondError(c, 415, "JSON content type required")
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8192)

	DisablePasswordLogin, _ := config.GetAs[bool](config.DisablePasswordLoginKey, false)
	if DisablePasswordLogin {
		api.RespondError(c, http.StatusForbidden, "Password login is disabled")
		return
	}

	bodyBytes, err := io.ReadAll(c.Request.Body)
	if err != nil {
		api.RespondError(c, http.StatusBadRequest, "Invalid login request")
		return
	}
	var data LoginRequest
	err = json.Unmarshal(bodyBytes, &data)
	if err != nil {
		api.RespondError(c, http.StatusBadRequest, "Invalid login request")
		return
	}
	if data.Username == "" || data.Password == "" {
		api.RespondError(c, http.StatusBadRequest, "Invalid request body: Username and password are required")
		return
	}

	if len(data.Username) > 128 || len(data.Password) > password.MaxBytes {
		api.RespondError(c, 400, "Invalid login request")
		return
	}
	if !guard.account(data.Username, time.Now()) {
		c.Header("Retry-After", "10")
		api.RespondError(c, 429, "Login temporarily unavailable; try again later")
		return
	}
	uuid, success := accounts.CheckPassword(data.Username, data.Password)
	if !success {
		api.RespondError(c, http.StatusUnauthorized, "Invalid credentials")
		return
	}
	// 2FA
	user, err := accounts.GetUserByUUID(uuid)
	if err != nil || user.AccessRole == "disabled" {
		api.RespondError(c, http.StatusUnauthorized, "Invalid credentials")
		return
	}
	if user.TwoFactor != "" { // 开启了2FA
		if data.TwoFa == "" {
			api.RespondError(c, http.StatusUnauthorized, "Invalid credentials")
			return
		}
		if ok, err := accounts.Verify2Fa(uuid, data.TwoFa); err != nil || !ok {
			api.RespondError(c, http.StatusUnauthorized, "Invalid credentials")
			return
		}
	}
	// Create session
	session, err := accounts.CreateSession(uuid, sessionCookieMaxAge, c.Request.UserAgent(), c.ClientIP(), "password")
	if err != nil {
		api.RespondError(c, http.StatusInternalServerError, "Failed to create session")
		return
	}
	setSessionCookie(c, session, sessionCookieMaxAge)
	auditlog.Log(c.ClientIP(), uuid, "logged in (password)", "login")
	api.RespondSuccess(c, gin.H{})
}

func Logout(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	session, _ := c.Cookie("session_token")
	if session != "" {
		if err := accounts.DeleteSession(session); err != nil {
			api.RespondError(c, http.StatusInternalServerError, "Failed to revoke session")
			return
		}
	}
	setSessionCookie(c, "", -1)
	auditlog.Log(c.ClientIP(), "", "logged out", "logout")
	c.Redirect(302, "/")
}
