package accounts

import (
	"errors"
	"image"
	"time"

	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
	"github.com/pquerna/otp/totp"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func Generate2Fa(username string) (string, image.Image, error) {
	otp, err := totp.Generate(totp.GenerateOpts{
		Issuer:      "PierOps",
		AccountName: username,
	})
	if err != nil {
		return "", nil, err
	}
	img, err := otp.Image(250, 250)
	if err != nil {
		return "", nil, err
	}
	return otp.Secret(), img, nil
}

var ErrBindingChanged = errors.New("account or two-factor binding changed")

// Never replace an existing factor or accept verification from before a password reset.
func Enable2Fa(user models.User, secret string) error {
	if secret == "" || user.Passwd == "" || user.UUID == "" {
		return ErrBindingChanged
	}
	return changeFactor(user, "", secret, "account.2fa.enable")
}

func changeFactor(user models.User, old, secret, action string) error {
	db := dbcore.GetDBInstance().Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)})
	return db.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&models.User{}).Where("uuid = ? AND passwd = ? AND access_role <> ? AND COALESCE(two_factor, '') = ?", user.UUID, user.Passwd, "disabled", old).Update("two_factor", secret)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrBindingChanged
		}
		return tx.Create(&models.OperationAudit{Actor: user.UUID, Action: action, Outcome: "success", Reason: "self", Time: time.Now().UTC()}).Error
	})
}

func Verify2Fa(uuid, code string) (bool, error) {
	db := dbcore.GetDBInstance()
	var user models.User
	err := db.Where("uuid = ?", uuid).First(&user).Error
	if err != nil {
		return false, err
	}

	if user.TwoFactor == "" {
		return false, nil // 用户未启用2FA
	}

	valid := totp.Validate(code, user.TwoFactor)
	if !valid {
		return false, nil
	}

	return true, nil
}

func Disable2Fa(user models.User) error {
	if user.TwoFactor == "" {
		return ErrBindingChanged
	}
	return changeFactor(user, user.TwoFactor, "", "account.2fa.disable")
}
