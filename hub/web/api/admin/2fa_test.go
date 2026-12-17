package admin

import (
	"crypto/sha256"
	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/cmd/flags"
	"github.com/komari-monitor/komari/database/accounts"
	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/internal/password"
	"github.com/pquerna/otp/totp"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPendingFactorScopeAndConsumption(t *testing.T) {
	user := models.User{UUID: "fixture", Passwd: "hash"}
	now := time.Now()
	entry := pendingFactor{id: "test", secret: "JBSWY3DPEHPK3PXP", session: sha256.Sum256([]byte("session")), credential: sha256.Sum256([]byte(user.Passwd)), expires: now.Add(time.Minute)}
	code, err := totp.GenerateCode(entry.secret, now)
	if err != nil {
		t.Fatal(err)
	}
	reset := func() { bindings.Lock(); bindings.entries[user.UUID] = entry; bindings.Unlock() }
	defer forgetFactor(user.UUID, entry.id)
	reset()
	other := user
	other.UUID = "other"
	for _, bad := range []struct {
		u     models.User
		s, id string
	}{{user, "wrong", "test"}, {other, "session", "test"}, {user, "session", "old"}} {
		if _, ok := takeFactor(bad.u, bad.s, bad.id, code, false, now); ok {
			t.Fatal("scope bypass")
		}
	}
	valid := func() bool {
		s, ok := takeFactor(user, "session", "test", code, false, now)
		return ok && s == entry.secret
	}
	if !valid() || valid() {
		t.Fatal("not single use")
	}
	reset()
	if _, ok := takeFactor(user, "session", "test", code, false, entry.expires); ok || valid() {
		t.Fatal("expired")
	}
	reset()
	takeFactor(user, "session", "test", "", true, now)
	if valid() {
		t.Fatal("cancelled")
	}
	reset()
	for i := 0; i < 5; i++ {
		takeFactor(user, "session", "test", "invalid", false, now)
	}
	if valid() {
		t.Fatal("attempt limit")
	}
	reset()
	changed := user
	changed.Passwd = "reset"
	if _, ok := takeFactor(changed, "session", "test", code, false, now); ok || valid() {
		t.Fatal("password changed")
	}
}

func TestBindOwnFactor(t *testing.T) {
	flags.DatabaseType = flags.DatabaseTypeSQLite
	flags.DatabaseFile = "file:factor_handler_test?mode=memory&cache=shared"
	db := dbcore.GetDBInstance()
	hash, err := password.Hash("local-fixture")
	if err != nil {
		t.Fatal(err)
	}
	user := models.User{UUID: "test-self", Username: "test-self", Passwd: hash, AccessRole: "operator"}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	defer db.Delete(&user)
	invoke := func(handler gin.HandlerFunc, id, code string, key bool) int {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", "/", strings.NewReader(`{"password":"local-fixture"}`))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Request.Header.Set("X-Binding-ID", id)
		c.Request.Header.Set("X-2FA-Code", code)
		c.Set("session", "local-session")
		c.Set("uuid", user.UUID)
		if key {
			c.Set("api_key", "fixture")
		}
		handler(c)
		return w.Code
	}
	if invoke(Generate2FA, "", "", true) != 403 {
		t.Fatal("API key not rejected")
	}
	if invoke(Generate2FA, "", "", false) != 200 {
		t.Fatal("could not begin")
	}
	bindings.Lock()
	entry := bindings.entries[user.UUID]
	bindings.Unlock()
	code, err := totp.GenerateCode(entry.secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if invoke(Enable2FA, entry.id, "", false) != 401 || invoke(Enable2FA, entry.id, code, false) != 200 {
		t.Fatal("verification failed")
	}
	if invoke(Enable2FA, entry.id, code, false) != 401 || invoke(Generate2FA, "", "", false) != 409 {
		t.Fatal("replay or replacement")
	}
	if ok, err := accounts.Verify2Fa(user.UUID, code); !ok || err != nil {
		t.Fatal("stored factor failed")
	}
}
