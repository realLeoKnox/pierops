package provisioning

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"

	"github.com/komari-monitor/komari/database/models"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	"gorm.io/gorm"
)

type ConfigurationContext struct {
	Node            string              `json:"node_uuid"`
	Revision        uint64              `json:"revision"`
	TrustGeneration uint64              `json:"trust_generation"`
	SigningKeyID    string              `json:"signing_key_id"`
	Keys            []v2.ConfigTrustKey `json:"keys"`
	Current         *v2.ConfigProposal  `json:"current"`
	History         []v2.ConfigProposal `json:"history"`
	Activity        *Activity           `json:"activity"`
}

func (s *Store) ReviewContext(ctx context.Context, node string) (ConfigurationContext, error) {
	return guardedResult(s, ctx, false, func(s *Store) (ConfigurationContext, error) {
		out := ConfigurationContext{Node: node, Keys: []v2.ConfigTrustKey{}, History: []v2.ConfigProposal{}}
		if e := s.admit(s.db); e != nil {
			return out, e
		}
		var head configHead
		e := s.db.Where("node_uuid = ?", node).First(&head).Error
		if errors.Is(e, gorm.ErrRecordNotFound) {
			head = configHead{NodeUUID: node}
		} else if e != nil {
			return out, e
		}
		if e = checkHead(s.db, head); e != nil {
			return out, e
		}
		out.Revision = head.Revision
		out.SigningKeyID = v2.ConfigSigningKeyID(s.signer.key.Public().(ed25519.PublicKey))
		if p := s.signer.policy(); p != nil {
			out.TrustGeneration = p.Generation
			out.Keys = append(out.Keys, p.Keys...)
		} else {
			out.Keys = append(out.Keys, v2.NewConfigTrustKey(s.signer.archiveKey(), "active"))
		}
		var rows []configRevision
		if e = s.db.Where("node_uuid = ?", node).Order("revision DESC").Limit(20).Find(&rows).Error; e != nil {
			return out, e
		}
		for _, row := range rows {
			pub, e := s.checkRow(s.db, row)
			if e != nil {
				return out, e
			}
			raw, e := base64.RawURLEncoding.DecodeString(pub.Signed.Payload)
			if e != nil {
				return out, ErrStoreIntegrity
			}
			var p v2.ConfigProposal
			if json.Unmarshal(raw, &p) != nil {
				return out, ErrStoreIntegrity
			}
			out.History = append(out.History, p)
		}
		if len(out.History) > 0 {
			out.Current = &out.History[0]
		}
		if head.ReceiptRevision > 0 {
			state, e := s.Activity(ctx, node)
			if e != nil {
				return out, e
			}
			out.Activity = state.Activity
		}
		return out, nil
	})
}
func (s *Store) PublishReviewed(ctx context.Context, node, actor, requestID string, p v2.ConfigProposal, generation uint64, keyID string, deadline int64, activityAudit uint64) (Publication, error) {
	return guardedResult(s, ctx, true, func(s *Store) (Publication, error) {
		if deadline <= s.clock().Unix() {
			return Publication{}, v2.ErrConfigRevision
		}
		var latest uint64
		if e := s.db.WithContext(ctx).Model(&models.OperationAudit{}).Select("COALESCE(MAX(id),0)").Where("action = ? AND client_uuid = ?", "config.active", node).Scan(&latest).Error; e != nil {
			return Publication{}, e
		}
		if latest != activityAudit {
			return Publication{}, v2.ErrConfigRevision
		}
		epoch := uint64(0)
		if trust := s.signer.policy(); trust != nil {
			epoch = trust.Generation
		}
		if epoch != generation || !s.signer.CanSign() || keyID != v2.ConfigSigningKeyID(s.signer.key.Public().(ed25519.PublicKey)) {
			return Publication{}, v2.ErrConfigTrust
		}
		scoped := *s
		scoped.reviewDeadline = deadline
		return scoped.Publish(ctx, node, actor, requestID, p)
	})
}
