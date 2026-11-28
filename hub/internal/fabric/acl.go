package fabric

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
)

var (
	ErrCrossNetworkACL = errors.New("ACL rule references a node outside this fabric network")
	ErrInvalidACL      = errors.New("invalid fabric ACL rule")
)

// FabricACLRule persists one explicit allow rule inside a default-deny Fabric
// network. Both SrcNodeUUID and DstNodeUUID must belong to NetworkID.
type FabricACLRule struct {
	ID          uint      `gorm:"primaryKey" json:"id"`
	NetworkID   uint      `gorm:"index;not null" json:"network_id"`
	SrcNodeUUID string    `gorm:"type:varchar(64);not null" json:"src_node_uuid"`
	DstNodeUUID string    `gorm:"type:varchar(64);not null" json:"dst_node_uuid"`
	Protocol    string    `gorm:"type:varchar(8);not null" json:"protocol"`
	Ports       string    `gorm:"type:varchar(256)" json:"ports,omitempty"`
	Description string    `gorm:"type:varchar(160)" json:"description,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

func (s *Store) CreateACLRule(networkID uint, srcUUID, dstUUID, protocol string, ports []int, description string) (*FabricACLRule, error) {
	srcUUID = strings.TrimSpace(srcUUID)
	dstUUID = strings.TrimSpace(dstUUID)
	protocol = strings.ToLower(strings.TrimSpace(protocol))
	description = strings.TrimSpace(description)
	if len(description) > 160 {
		description = description[:160]
	}
	if srcUUID == "" || dstUUID == "" || srcUUID == dstUUID {
		return nil, fmt.Errorf("%w: distinct src_node_uuid and dst_node_uuid are required", ErrInvalidACL)
	}

	var portCSV string
	switch protocol {
	case "tcp", "udp":
		if len(ports) == 0 || len(ports) > 32 {
			return nil, fmt.Errorf("%w: %s rule requires 1..32 ports", ErrInvalidACL, protocol)
		}
		seen := make(map[int]struct{}, len(ports))
		unique := make([]int, 0, len(ports))
		for _, p := range ports {
			if p < 1 || p > 65535 {
				return nil, fmt.Errorf("%w: port %d out of range 1..65535", ErrInvalidACL, p)
			}
			if _, ok := seen[p]; !ok {
				seen[p] = struct{}{}
				unique = append(unique, p)
			}
		}
		sort.Ints(unique)
		parts := make([]string, len(unique))
		for i, p := range unique {
			parts[i] = strconv.Itoa(p)
		}
		portCSV = strings.Join(parts, ",")
	case "icmp":
		if len(ports) != 0 {
			return nil, fmt.Errorf("%w: icmp rule must not specify ports", ErrInvalidACL)
		}
	default:
		return nil, fmt.Errorf("%w: unsupported protocol %q (allowed: tcp, udp, icmp)", ErrInvalidACL, protocol)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var created FabricACLRule
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var count int64
		if err := tx.Model(&FabricAllocation{}).Where("network_id = ? AND node_uuid = ?", networkID, srcUUID).Count(&count).Error; err != nil {
			return err
		}
		if count == 0 {
			return fmt.Errorf("%w: source node %s is not a member of network %d", ErrCrossNetworkACL, srcUUID, networkID)
		}
		count = 0
		if err := tx.Model(&FabricAllocation{}).Where("network_id = ? AND node_uuid = ?", networkID, dstUUID).Count(&count).Error; err != nil {
			return err
		}
		if count == 0 {
			return fmt.Errorf("%w: destination node %s is not a member of network %d", ErrCrossNetworkACL, dstUUID, networkID)
		}

		var totalRules int64
		if err := tx.Model(&FabricACLRule{}).Where("network_id = ?", networkID).Count(&totalRules).Error; err != nil {
			return err
		}
		if totalRules >= 64 {
			return fmt.Errorf("%w: network ACL rule limit (64) reached", ErrInvalidACL)
		}

		now := time.Now().UTC()
		created = FabricACLRule{
			NetworkID:   networkID,
			SrcNodeUUID: srcUUID,
			DstNodeUUID: dstUUID,
			Protocol:    protocol,
			Ports:       portCSV,
			Description: description,
			CreatedAt:   now,
		}
		if err := tx.Create(&created).Error; err != nil {
			return err
		}
		return tx.Model(&FabricNetwork{}).
			Where("id = ?", networkID).
			Updates(map[string]any{"revision": gorm.Expr("revision + 1"), "updated_at": now}).Error
	})
	if err != nil {
		return nil, err
	}
	return &created, nil
}

func (s *Store) ListACLRules(networkID uint) ([]FabricACLRule, error) {
	var rules []FabricACLRule
	if err := s.db.Where("network_id = ?", networkID).Order("id asc").Find(&rules).Error; err != nil {
		return nil, err
	}
	return rules, nil
}

func (s *Store) DeleteACLRule(networkID, ruleID uint) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Transaction(func(tx *gorm.DB) error {
		res := tx.Where("network_id = ? AND id = ?", networkID, ruleID).Delete(&FabricACLRule{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrNotFound
		}
		return tx.Model(&FabricNetwork{}).
			Where("id = ?", networkID).
			Updates(map[string]any{"revision": gorm.Expr("revision + 1"), "updated_at": time.Now().UTC()}).Error
	})
}

func parsePortCSV(csv string) []int {
	csv = strings.TrimSpace(csv)
	if csv == "" {
		return nil
	}
	parts := strings.Split(csv, ",")
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		if n, err := strconv.Atoi(strings.TrimSpace(p)); err == nil && n >= 1 && n <= 65535 {
			out = append(out, n)
		}
	}
	return out
}
