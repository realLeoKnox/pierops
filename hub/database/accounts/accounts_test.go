package accounts

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"github.com/komari-monitor/komari/cmd/flags"
	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/internal/password"
	"gorm.io/gorm"
	"os"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	flags.DatabaseType = "sqlite"
	flags.DatabaseFile = "file:accounts_security_test?mode=memory&cache=shared"
	db := dbcore.GetDBInstance()
	sql, _ := db.DB()
	sql.SetMaxOpenConns(1)
	code := m.Run()
	sql.Close()
	os.Exit(code)
}
func TestLegacyUpgradeAndAllPasswordWrites(t *testing.T) {
	db := dbcore.GetDBInstance()
	pass := "old-password-used-only-in-test"
	sum := sha256.Sum256([]byte(pass + "06Wm4Jv1Hkxx"))
	old := base64.StdEncoding.EncodeToString(sum[:])
	user := models.User{UUID: "legacy-user", Username: "legacy-user", Passwd: old, AccessRole: "owner"}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	if _, ok := CheckPassword(user.Username, "incorrect"); ok {
		t.Fatal("wrong password authenticated")
	}
	var stored models.User
	db.First(&stored, "uuid = ?", user.UUID)
	if stored.Passwd != old {
		t.Fatal("failed login changed credential")
	}
	if id, ok := CheckPassword(user.Username, pass); !ok || id != user.UUID {
		t.Fatal("legacy login failed")
	}
	db.First(&stored, "uuid = ?", user.UUID)
	if !strings.HasPrefix(stored.Passwd, "$argon2id$") {
		t.Fatal("legacy login was not upgraded")
	}
	created, err := CreateAccount("new-user", pass)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(created.Passwd, "$argon2id$") {
		t.Fatal("new account uses historical hash")
	}
	for _, reset := range []bool{false, true} {
		for _, id := range []string{user.UUID, created.UUID} {
			if err = db.Create(&models.Session{UUID: id, Session: fmt.Sprintf("test-session-%t-%s", reset, id), Expires: time.Now().Add(time.Hour)}).Error; err != nil {
				t.Fatal(err)
			}
		}
		replacement := pass + "new"
		if reset {
			err = ForceResetPassword(user.Username, replacement)
		} else {
			err = UpdateUser(user.UUID, nil, &replacement, nil)
		}
		if err != nil {
			t.Fatal(err)
		}
		var count int64
		db.Model(&models.Session{}).Where("uuid = ?", user.UUID).Count(&count)
		if count != 0 {
			t.Fatal("password change retained affected sessions")
		}
		db.Model(&models.Session{}).Where("uuid = ?", created.UUID).Count(&count)
		if count == 0 {
			t.Fatal("password change revoked unrelated user sessions")
		}
		if _, ok := CheckPassword(user.Username, replacement); !ok {
			t.Fatal("changed credential did not verify")
		}
	}
}
func TestLoginUpgradeDoesNotOverwriteConcurrentReset(t *testing.T) {
	db := dbcore.GetDBInstance()
	pass := "original test password"
	sum := sha256.Sum256([]byte(pass + "06Wm4Jv1Hkxx"))
	old := base64.StdEncoding.EncodeToString(sum[:])
	replacement, err := password.Hash("different test password")
	if err != nil {
		t.Fatal(err)
	}
	user := models.User{UUID: "concurrent-user", Username: "concurrent-user", Passwd: old, AccessRole: "owner"}
	if err = db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	fired := false
	name := "test_simulated_concurrent_reset"
	if err = db.Callback().Update().Before("gorm:update").Register(name, func(tx *gorm.DB) {
		if fired {
			return
		}
		fired = true
		tx.Exec("UPDATE users SET passwd = ? WHERE uuid = ?", replacement, user.UUID)
	}); err != nil {
		t.Fatal(err)
	}
	defer db.Callback().Update().Remove(name)
	if _, ok := CheckPassword(user.Username, pass); ok {
		t.Fatal("stale credential authenticated after reset")
	}
	var actual models.User
	db.First(&actual, "uuid = ?", user.UUID)
	if !fired || actual.Passwd != replacement {
		t.Fatal("login overwrote concurrent reset")
	}
}
