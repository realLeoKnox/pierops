package accounts

import (
	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
	"testing"
)

func TestFactorAtomicBinding(t *testing.T) {
	db := dbcore.GetDBInstance()
	user := models.User{UUID: "factor-test", Username: "factor-test", Passwd: "initial", AccessRole: "operator"}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	defer db.Delete(&user)
	defer db.Where("actor = ?", user.UUID).Delete(&models.OperationAudit{})
	stale := user
	stale.Passwd = "old"
	if Enable2Fa(stale, "first") != ErrBindingChanged {
		t.Fatal("stale credentials accepted")
	}
	if err := db.Exec("CREATE TEMP TRIGGER reject_factor BEFORE INSERT ON operation_audits BEGIN SELECT RAISE(ABORT, 'test'); END").Error; err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DROP TRIGGER IF EXISTS reject_factor")
	if Enable2Fa(user, "first") == nil {
		t.Fatal("audit failure ignored")
	}
	if err := db.Exec("DROP TRIGGER reject_factor").Error; err != nil {
		t.Fatal(err)
	}
	if err := Enable2Fa(user, "first"); err != nil {
		t.Fatal(err)
	}
	if Enable2Fa(user, "second") != ErrBindingChanged {
		t.Fatal("overwrote factor")
	}
	current, err := GetUserByUUID(user.UUID)
	if err != nil || current.TwoFactor != "first" {
		t.Fatal("factor not persisted")
	}
	if Disable2Fa(user) != ErrBindingChanged {
		t.Fatal("unverified disable")
	}
	if err := Disable2Fa(current); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := db.Model(&models.OperationAudit{}).Where("actor = ?", user.UUID).Count(&count).Error; err != nil || count != 2 {
		t.Fatal("expected exactly two audits")
	}
}
