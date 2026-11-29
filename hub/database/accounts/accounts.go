package accounts

import (
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/internal/password"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// CheckPassword upgrades a successfully verified historical hash with CAS.
// A concurrent password reset or role change cannot be overwritten by login.
func CheckPassword(username, passwd string) (string, bool) {
	db := dbcore.GetDBInstance().Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)})
	var user models.User
	if db.Where("username = ?", username).First(&user).Error != nil || user.AccessRole == "disabled" {
		password.Dummy(passwd)
		return "", false
	}
	valid, upgrade := password.Verify(user.Passwd, passwd)
	if !valid {
		return "", false
	}
	if upgrade {
		hash, err := password.Hash(passwd)
		if err != nil {
			return "", false
		}
		result := db.Model(&models.User{}).Where("uuid = ? AND passwd = ? AND access_role <> ?", user.UUID, user.Passwd, "disabled").Update("passwd", hash)
		if result.Error != nil {
			return "", false
		}
		if result.RowsAffected != 1 {
			var current models.User
			if db.Where("uuid = ?", user.UUID).First(&current).Error != nil || current.AccessRole == "disabled" {
				return "", false
			}
			ok, _ := password.Verify(current.Passwd, passwd)
			if !ok {
				return "", false
			}
		}
	}
	return user.UUID, true
}
func ForceResetPassword(username, passwd string) error {
	hash, err := password.Hash(passwd)
	if err != nil {
		return err
	}
	db := dbcore.GetDBInstance().Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)})
	return db.Transaction(func(tx *gorm.DB) error {
		var user models.User
		if err := tx.Where("username = ?", username).First(&user).Error; err != nil {
			return fmt.Errorf("cannot find user")
		}
		if err := tx.Model(&user).Update("passwd", hash).Error; err != nil {
			return err
		}
		return tx.Where("uuid = ?", user.UUID).Delete(&models.Session{}).Error
	})
}

func CreateAccount(username, passwd string) (user models.User, err error) {
	return CreateAccountWithDB(dbcore.GetDBInstance(), username, passwd)
}

func CreateAccountWithDB(db *gorm.DB, username, passwd string) (user models.User, err error) {
	db = db.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)})
	hashedPassword, err := password.Hash(passwd)
	if err != nil {
		return models.User{}, err
	}
	user = models.User{
		UUID:     uuid.New().String(),
		Username: username,
		Passwd:   hashedPassword,
	}
	err = db.Create(&user).Error
	if err != nil {
		return models.User{}, err
	}
	return user, nil
}

func DeleteAccountByUsername(username string) (err error) {
	return DeleteAccountByUsernameWithDB(dbcore.GetDBInstance(), username)
}

func DeleteAccountByUsernameWithDB(db *gorm.DB, username string) (err error) {
	err = db.Where("username = ?", username).Delete(&models.User{}).Error
	if err != nil {
		return err
	}
	return nil
}

func GetUserByUUID(uuid string) (user models.User, err error) {
	db := dbcore.GetDBInstance().Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)})
	err = db.Where("uuid = ?", uuid).First(&user).Error
	if err != nil {
		return models.User{}, err
	}
	return user, nil
}

// 通过 SSO 信息获取用户
func GetUserBySSO(ssoID string) (user models.User, err error) {
	db := dbcore.GetDBInstance().Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)})

	// 首先尝试查找已存在的用户
	err = db.Where("sso_id = ?", ssoID).First(&user).Error
	if err == nil {
		return user, nil
	}

	// 如果找不到用户，返回明确的错误信息
	return models.User{}, fmt.Errorf("用户不存在：%s", ssoID)
}

func BindingExternalAccount(uuid string, sso_id string) error {
	db := dbcore.GetDBInstance().Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)})
	err := db.Model(&models.User{}).Where("uuid = ?", uuid).Update("sso_id", sso_id).Error
	if err != nil {
		return err
	}
	return nil
}

func UnbindExternalAccount(uuid string) error {
	db := dbcore.GetDBInstance().Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)})
	err := db.Model(&models.User{}).Where("uuid = ?", uuid).Update("sso_id", "").Error
	if err != nil {
		return err
	}
	return nil
}

func UpdateUser(uuid string, name, password, sso_type *string) error {
	db := dbcore.GetDBInstance().Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)})
	// Check if user exists
	var existingUser models.User
	result := db.Where("uuid = ?", uuid).First(&existingUser)
	if result.Error != nil {
		return fmt.Errorf("user not found: %s", uuid)
	}
	updates := make(map[string]interface{})
	if name != nil {
		updates["username"] = *name
	}
	if password != nil {
		hash, err := passwordHash(*password)
		if err != nil {
			return err
		}
		updates["passwd"] = hash
	}
	if sso_type != nil {
		updates["sso_type"] = *sso_type
	}
	updates["updated_at"] = time.Now().UTC()
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.User{}).Where("uuid = ?", uuid).Updates(updates).Error; err != nil {
			return err
		}
		if password != nil {
			return tx.Where("uuid = ?", uuid).Delete(&models.Session{}).Error
		}
		return nil
	})
}

func passwordHash(value string) (string, error) { return password.Hash(value) }
