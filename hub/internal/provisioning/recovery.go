package provisioning

import (
	"context"
	"encoding/json"

	v2 "github.com/komari-monitor/komari/protocol/v2"
)

// Recovery binds every page to the same exact anchor, immutable target and
// ordered original history. New publications do not move an in-flight target.
func (s *Store) Recovery(ctx context.Context, node string, q v2.ConfigRecoveryRequest) (v2.ConfigRecoveryPage, error) {
	return guardedResult(s, ctx, false, func(s *Store) (v2.ConfigRecoveryPage, error) {
		fail := func() (v2.ConfigRecoveryPage, error) { return v2.ConfigRecoveryPage{}, v2.ErrConfigRecovery }
		if q.Validate() != nil {
			return fail()
		}
		if e := s.admit(s.db); e != nil {
			return v2.ConfigRecoveryPage{}, e
		}
		epoch := uint64(0)
		if p := s.signer.policy(); p != nil {
			epoch = p.Generation
		}
		if q.TrustGeneration != epoch {
			return fail()
		}
		var head configHead
		if s.db.Where("node_uuid = ?", node).First(&head).Error != nil || checkHead(s.db, head) != nil {
			return fail()
		}
		target := q.TargetRevision
		if target == 0 {
			target = head.Revision
		}
		if target <= q.BaseRevision || target > head.Revision || target-q.BaseRevision > v2.MaxConfigRecoveryRevisions {
			return fail()
		}
		first := q.BaseRevision
		if first == 0 {
			first = 1
		}
		var rows []configRevision
		if s.db.Where("node_uuid = ? AND revision >= ? AND revision <= ?", node, first, target).Order("revision").Limit(v2.MaxConfigRecoveryRevisions+1).Find(&rows).Error != nil || uint64(len(rows)) != target-first+1 {
			return fail()
		}
		h := v2.NewConfigHistoryHash()
		envelopes := make([]v2.SignedConfig, 0, len(rows))
		total := 0
		for i, row := range rows {
			if row.Revision != first+uint64(i) {
				return fail()
			}
			pub, e := s.checkRow(s.db, row)
			if e != nil {
				return v2.ConfigRecoveryPage{}, e
			}
			raw, _ := json.Marshal(pub.Signed)
			total += len(raw)
			if total > v2.MaxConfigRecoveryBytes {
				return fail()
			}
			v2.WriteConfigHistory(h, pub.Signed)
			envelopes = append(envelopes, pub.Signed)
		}
		digest := v2.ConfigEnvelopeDigest(envelopes[len(envelopes)-1])
		branch := v2.ConfigHistoryHash(h)
		if q.BaseRevision > 0 && v2.ConfigEnvelopeDigest(envelopes[0]) != q.AnchorDigest {
			return fail()
		}
		if _, e := s.signer.verify(envelopes[len(envelopes)-1], node, target-1, s.clock().UTC(), false); e != nil {
			return fail()
		}
		end := min(q.Cursor+v2.MaxConfigSyncRevisions, target)
		start := q.Cursor
		if start == 0 {
			start = 1
		}
		page := v2.ConfigSync{Version: 1, NodeUUID: node, BaseRevision: q.Cursor, HeadRevision: end, Configs: envelopes[start-first : end-first+1]}
		result := v2.ConfigRecoveryPage{Version: 1, NodeUUID: node, BaseRevision: q.BaseRevision, AnchorDigest: q.AnchorDigest, TargetRevision: target, TargetDigest: digest, HistoryDigest: branch, TrustGeneration: epoch, Page: page}
		if result.Match(q, node) != nil {
			return fail()
		}
		raw, _ := json.Marshal(result)
		if len(raw) > v2.MaxConfigRecoveryPageBytes {
			return fail()
		}
		return result, nil
	})
}
