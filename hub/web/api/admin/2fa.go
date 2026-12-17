package admin

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"image/png"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/database/accounts"
	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/internal/password"
	"github.com/komari-monitor/komari/internal/requestlimit"
	"github.com/komari-monitor/komari/web/api"
	"github.com/pquerna/otp/totp"
)

type pendingFactor struct {
	id, secret          string
	session, credential [32]byte
	expires             time.Time
	attempts            int
}

var factorLimit = requestlimit.New(1.0/30, 6, 2048, 10*time.Minute)
var bindings = struct {
	sync.Mutex
	entries map[string]pendingFactor
}{entries: make(map[string]pendingFactor)}

func factorUser(c *gin.Context) (models.User, bool) {
	c.Header("Cache-Control", "no-store")
	uuid := c.GetString("uuid")
	if _, key := c.Get("api_key"); key || uuid == "" || c.GetString("session") == "" {
		api.RespondError(c, 403, "browser session required")
		return models.User{}, false
	}
	if c.Request.URL.RawQuery != "" {
		api.RespondError(c, 400, "query parameters not accepted")
		return models.User{}, false
	}
	user, err := accounts.GetUserByUUID(uuid)
	if err != nil || user.AccessRole == "disabled" {
		api.RespondError(c, 403, "account unavailable")
		return models.User{}, false
	}
	return user, true
}

func TwoFactorStatus(c *gin.Context) {
	user, ok := factorUser(c)
	if !ok {
		return
	}
	api.RespondSuccess(c, gin.H{"enabled": user.TwoFactor != "", "username": user.Username})
}

func forgetFactor(uuid, id string) {
	bindings.Lock()
	defer bindings.Unlock()
	if bindings.entries[uuid].id == id {
		delete(bindings.entries, uuid)
	}
}

func Generate2FA(c *gin.Context) {
	user, ok := factorUser(c)
	if !ok {
		return
	}
	if user.TwoFactor != "" {
		api.RespondError(c, 409, "already enabled")
		return
	}
	if !factorLimit.Allow(user.UUID, 1, time.Now()) {
		api.RespondError(c, 429, "retry later")
		return
	}
	var input struct {
		Password string `json:"password"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	if c.ContentType() != "application/json" || c.ShouldBindJSON(&input) != nil {
		api.RespondError(c, 400, "password required")
		return
	}
	if valid, _ := password.Verify(user.Passwd, input.Password); !valid {
		api.RespondError(c, 401, "verification failed")
		return
	}
	secret, img, err := accounts.Generate2Fa(user.Username)
	var buf bytes.Buffer
	if err != nil || png.Encode(&buf, img) != nil {
		api.RespondError(c, 500, "QR unavailable")
		return
	}
	const ttl = 5 * time.Minute
	id := rand.Text()
	bindings.Lock()
	if _, exists := bindings.entries[user.UUID]; !exists && len(bindings.entries) >= 1024 {
		bindings.Unlock()
		api.RespondError(c, 429, "retry later")
		return
	}
	bindings.entries[user.UUID] = pendingFactor{id: id, secret: secret, session: sha256.Sum256([]byte(c.GetString("session"))), credential: sha256.Sum256([]byte(user.Passwd)), expires: time.Now().Add(ttl)}
	bindings.Unlock()
	uuid := user.UUID
	time.AfterFunc(ttl, func() { forgetFactor(uuid, id) })
	c.Header("X-Binding-ID", id)
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(200, "image/png", buf.Bytes())
}

// Consume before persistence. A failed commit requires a fresh QR, never a retry
// against a possibly changed account. Cancel and expiry cannot delete a newer ID.
func takeFactor(user models.User, session, id, code string, cancel bool, now time.Time) (string, bool) {
	bindings.Lock()
	defer bindings.Unlock()
	entry, ok := bindings.entries[user.UUID]
	if !ok || entry.id != id || entry.session != sha256.Sum256([]byte(session)) {
		return "", false
	}
	if cancel || !now.Before(entry.expires) || user.TwoFactor != "" || entry.credential != sha256.Sum256([]byte(user.Passwd)) {
		delete(bindings.entries, user.UUID)
		return "", false
	}
	if len(code) != 6 || !totp.Validate(code, entry.secret) {
		entry.attempts++
		if entry.attempts >= 5 {
			delete(bindings.entries, user.UUID)
		} else {
			bindings.entries[user.UUID] = entry
		}
		return "", false
	}
	delete(bindings.entries, user.UUID)
	return entry.secret, true
}

func Cancel2FA(c *gin.Context) {
	user, ok := factorUser(c)
	if !ok {
		return
	}
	takeFactor(user, c.GetString("session"), c.GetHeader("X-Binding-ID"), "", true, time.Now())
	c.Status(204)
}

func Enable2FA(c *gin.Context) {
	user, ok := factorUser(c)
	if !ok {
		return
	}
	secret, ok := takeFactor(user, c.GetString("session"), c.GetHeader("X-Binding-ID"), c.GetHeader("X-2FA-Code"), false, time.Now())
	if !ok {
		api.RespondError(c, 401, "invalid or expired verification")
		return
	}
	if err := accounts.Enable2Fa(user, secret); err != nil {
		if errors.Is(err, accounts.ErrBindingChanged) {
			api.RespondError(c, 409, "account changed")
			return
		}
		api.RespondError(c, 500, "could not enable two-factor authentication")
		return
	}
	api.RespondSuccess(c, "2FA enabled successfully")
}

func Disable2FA(c *gin.Context) {
	user, ok := factorUser(c)
	if !ok {
		return
	}
	if user.TwoFactor == "" || !totp.Validate(c.GetHeader("X-2FA-Code"), user.TwoFactor) {
		api.RespondError(c, 401, "verification required")
		return
	}
	if err := accounts.Disable2Fa(user); err != nil {
		api.RespondError(c, 500, "could not disable two-factor authentication")
		return
	}
	api.RespondSuccess(c, "")
}
