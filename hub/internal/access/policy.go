package access

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/internal/password"
	"github.com/komari-monitor/komari/pkg/rpc"
	"gorm.io/gorm"
)

type Grant struct {
	ClientUUID string `json:"client_uuid"`
	Action     string `json:"action"`
}
type UserSummary struct {
	UUID       string `json:"uuid"`
	Username   string `json:"username"`
	AccessRole string `json:"access_role"`
}

var ErrPolicyConflict = errors.New("policy version conflict, reload before saving")

type Policy struct {
	Version int64       `json:"version"`
	User    UserSummary `json:"user"`
	Grants  []Grant     `json:"grants"`
}

func validateGrants(db *gorm.DB, role string, grants []Grant) error {
	if role != Operator && role != Viewer && role != Disabled {
		return fmt.Errorf("role must be operator, viewer or disabled")
	}
	if len(grants) > 500 {
		return fmt.Errorf("too many grants")
	}
	seen := map[Grant]bool{}
	for _, grant := range grants {
		if !Grantable(role, grant.Action) || grant.ClientUUID == "" || seen[grant] {
			return fmt.Errorf("invalid or duplicate grant")
		}
		seen[grant] = true
		var count int64
		if db.Model(&models.Client{}).Where("uuid = ?", grant.ClientUUID).Count(&count).Error != nil || count != 1 {
			return fmt.Errorf("grant node does not exist")
		}
	}
	return nil
}

func savePolicy(tx *gorm.DB, meta *rpc.ContextMeta, id, role string, grants []Grant, version int64) error {
	if err := tx.Where("user_uuid = ?", id).Delete(&models.AccessGrant{}).Error; err != nil {
		return err
	}
	for _, grant := range grants {
		if err := tx.Create(&models.AccessGrant{UserUUID: id, ClientUUID: grant.ClientUUID, Action: grant.Action}).Error; err != nil {
			return err
		}
	}
	if err := tx.Model(&models.User{}).Where("uuid = ?", id).Update("access_role", role).Error; err != nil {
		return err
	}
	if role == Disabled {
		if err := tx.Where("uuid = ?", id).Delete(&models.Session{}).Error; err != nil {
			return err
		}
	}
	details, _ := json.Marshal(map[string]any{"user_uuid": id, "role": role, "grants": grants, "version": version})
	return tx.Create(&models.OperationAudit{Actor: Actor(meta), Action: "access.policy", Outcome: "changed", Reason: "policy_replaced", Details: string(details), Time: time.Now().UTC()}).Error
}

// Owner accounts are deliberately immutable through this API, preserving the
// installation owner and avoiding accidental owner lockout or privilege escalation.
func (s *Service) ReplacePolicy(meta *rpc.ContextMeta, id, role string, grants []Grant, expected int64) error {
	if s.Check(meta, Manage, "") != nil {
		return ErrDenied
	}
	if expected < 1 || expected >= 1<<53-1 {
		return fmt.Errorf("expected_version must be a positive safe integer")
	}
	return s.DB.Transaction(func(tx *gorm.DB) error {
		// Acquire the write slot before any reads, including grant validation.
		// A later failure rolls back the version along with grants and audit.
		result := tx.Model(&models.User{}).Where("uuid = ? AND access_role <> ? AND policy_version = ?", id, Owner, expected).Update("policy_version", expected+1)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			var user models.User
			if err := tx.Select("access_role").Where("uuid = ?", id).First(&user).Error; err != nil {
				return fmt.Errorf("user not found")
			}
			if user.AccessRole == Owner {
				return fmt.Errorf("owner accounts cannot be changed through this API")
			}
			return ErrPolicyConflict
		}
		if err := validateGrants(tx, role, grants); err != nil {
			return err
		}
		return savePolicy(tx, meta, id, role, grants, expected+1)
	})
}

func (s *Service) CreateUser(meta *rpc.ContextMeta, name, password, role string, grants []Grant) (string, error) {
	if s.Check(meta, Manage, "") != nil {
		return "", ErrDenied
	}
	name = strings.TrimSpace(name)
	if len(name) == 0 || len(name) > 50 || len(password) < 12 || len(password) > 72 {
		return "", fmt.Errorf("username must be 1-50 bytes; password must be 12-72 bytes")
	}
	hash, err := passwordHash(password)
	if err != nil {
		return "", err
	}
	id := uuid.NewString()
	err = s.DB.Transaction(func(tx *gorm.DB) error {
		if err := validateGrants(tx, role, grants); err != nil {
			return err
		}
		if err := tx.Create(&models.User{UUID: id, Username: name, Passwd: hash, AccessRole: role}).Error; err != nil {
			return fmt.Errorf("failed to create user")
		}
		return savePolicy(tx, meta, id, role, grants, 1)
	})
	return id, err
}

func (s *Service) GetPolicy(id string) (Policy, error) {
	policy := Policy{Grants: []Grant{}}
	// One statement keeps the displayed grants, role and version on one snapshot.
	var rows []struct {
		UUID, Username, AccessRole string
		PolicyVersion              int64
		ClientUUID, Action         *string
	}
	err := s.DB.Table("users AS u").Select("u.uuid, u.username, u.access_role, u.policy_version, g.client_uuid, g.action").
		Joins("LEFT JOIN access_grants AS g ON g.user_uuid = u.uuid").
		Where("u.uuid = ?", id).Order("g.client_uuid, g.action").Scan(&rows).Error
	if err != nil {
		return policy, err
	}
	if len(rows) == 0 {
		return policy, gorm.ErrRecordNotFound
	}
	first := rows[0]
	policy.Version = first.PolicyVersion
	policy.User = UserSummary{first.UUID, first.Username, first.AccessRole}
	for _, row := range rows {
		if row.Action != nil && row.ClientUUID != nil {
			policy.Grants = append(policy.Grants, Grant{*row.ClientUUID, *row.Action})
		}
	}
	return policy, nil
}

func passwordHash(value string) (string, error) { return password.Hash(value) }
