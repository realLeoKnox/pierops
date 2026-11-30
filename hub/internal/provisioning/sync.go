package provisioning

import (
	"context"
	"crypto/ed25519"
	"math"

	v2 "github.com/komari-monitor/komari/protocol/v2"
	"gorm.io/gorm"
)

// Sync is an authenticated adapter's snapshot read. Never trust a caller's
// node selector. There is no partial success or unbounded history response.
func (s *Store) sync(ctx context.Context, node string, base uint64) (v2.ConfigSync, error) {
	var result v2.ConfigSync
	if base > math.MaxInt64 {
		return result, v2.ErrConfigRevision
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := s.admit(tx); err != nil {
			return err
		}
		var head configHead
		if err := tx.Where("node_uuid = ?", node).First(&head).Error; err != nil {
			if err == gorm.ErrRecordNotFound {
				if e := checkHead(tx, configHead{NodeUUID: node}); e != nil {
					return e
				}
				return ErrNoConfiguration
			}
			return err
		}
		if err := checkHead(tx, head); err != nil {
			return err
		}
		if head.Revision == 0 {
			return ErrNoConfiguration
		}
		if head.Revision < base || head.Revision-base > v2.MaxConfigSyncRevisions {
			return v2.ErrConfigRevision
		}
		first := base
		if first == 0 {
			first = 1
		}
		var rows []configRevision
		if err := tx.Where("node_uuid = ? AND revision >= ? AND revision <= ?", node, first, head.Revision).Order("revision ASC").Limit(v2.MaxConfigSyncRevisions + 1).Find(&rows).Error; err != nil {
			return err
		}
		if uint64(len(rows)) != head.Revision-first+1 {
			return ErrStoreIntegrity
		}
		result = v2.ConfigSync{Version: v2.ConfigSyncVersion, NodeUUID: node, BaseRevision: base, HeadRevision: head.Revision, Configs: make([]v2.SignedConfig, 0, len(rows))}
		for i, row := range rows {
			if row.Revision != first+uint64(i) {
				return ErrStoreIntegrity
			}
			publication, err := s.checkRow(tx, row)
			if err != nil {
				return err
			}
			result.Configs = append(result.Configs, publication.Signed)
		}
		_, err := v2.VerifyConfigSync(result, node, base, s.clock().UTC(), s.signer.key.Public().(ed25519.PublicKey))
		return err
	})
	if err != nil {
		return v2.ConfigSync{}, err
	}
	return result, nil
}
