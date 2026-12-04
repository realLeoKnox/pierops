package fabric

import (
	"gorm.io/gorm"
	"strings"
	"time"
)

// NodeKeyNetworks resolves the actual local interface scope, even when a
// caller omits network_id. A supplied network must match before local mutation.
func (s *Store) NodeKeyNetworks(node, iface string, networkID uint) ([]uint, error) {
	var networks []FabricNetwork
	if err := s.db.Model(&FabricNetwork{}).Joins("JOIN fabric_allocations ON fabric_allocations.network_id = fabric_networks.id").Where("fabric_allocations.node_uuid = ? AND fabric_networks.interface_name = ?", strings.TrimSpace(node), iface).Find(&networks).Error; err != nil {
		return nil, err
	}
	ids := make([]uint, 0, len(networks))
	matched := networkID == 0
	for _, n := range networks {
		ids = append(ids, n.ID)
		if n.ID == networkID {
			matched = true
		}
	}
	if !matched {
		return nil, ErrNotFound
	}
	return ids, nil
}

// RecordInterfacePublicKey registers every affected allocation and invalidates
// old previews in one SQL transaction. Identical keygen retries are idempotent.
func (s *Store) RecordInterfacePublicKey(node, iface, key string, networkID uint) error {
	if err := ValidateWireGuardPublicKey(key); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Transaction(func(tx *gorm.DB) error {
		scoped := &Store{db: tx}
		ids, err := scoped.NodeKeyNetworks(node, iface, networkID)
		if err != nil {
			return err
		}
		for _, id := range ids {
			var member FabricAllocation
			if err := tx.Where("network_id = ? AND node_uuid = ?", id, node).First(&member).Error; err != nil {
				return err
			}
			if member.PublicKey == key {
				continue
			}
			now := time.Now().UTC()
			if err := tx.Model(&member).Updates(map[string]any{"public_key": key, "updated_at": now}).Error; err != nil {
				return err
			}
			if err := tx.Model(&FabricNetwork{}).Where("id = ?", id).Updates(map[string]any{"revision": gorm.Expr("revision + 1"), "updated_at": now}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// NodeMemberships is desired metadata only, never kernel convergence evidence.
func (s *Store) NodeMemberships(node string) ([]FabricNetwork, error) {
	var networks []FabricNetwork
	err := s.db.Model(&FabricNetwork{}).Joins("JOIN fabric_allocations ON fabric_allocations.network_id = fabric_networks.id").Where("fabric_allocations.node_uuid = ?", node).Order("fabric_networks.id").Find(&networks).Error
	return networks, err
}
