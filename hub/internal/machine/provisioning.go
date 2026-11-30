package machine

import (
	"context"
	"time"

	"github.com/komari-monitor/komari/internal/pki"
)

// WithConfigurationNode admits a configuration operation for a confirmed node
// even when no monitoring socket is live. It holds the existing authorization
// and PKI gates through the callback, independently of administrator approval.
func (s *Service) WithConfigurationNode(ctx context.Context, node string, fn func() error) error {
	if s == nil || s.pki == nil {
		return ErrDenied
	}
	s.authorization.RLock()
	defer s.authorization.RUnlock()
	var record pki.NodeIdentity
	if err := s.db.WithContext(ctx).Where("node_uuid = ?", node).First(&record).Error; err != nil {
		return ErrDenied
	}
	cert, _, err := s.pki.RegisteredCertificateMaterialTx(s.db.WithContext(ctx), node, record.ActiveSerial, time.Now().UTC())
	if err != nil {
		return ErrDenied
	}
	return s.pki.WithVerifiedClient(ctx, cert.ChainPEM, time.Now().UTC(), func(verified *pki.VerifiedIdentity) error {
		if verified.NodeUUID != node {
			return ErrDenied
		}
		if err := s.checkRetirement(node, verified.SerialNumber, time.Now().UTC()); err != nil {
			return err
		}
		mode, err := s.modeAndFenceTx(s.db.WithContext(ctx), node)
		if err != nil || mode.Mode != ModeMTLSOnly {
			return ErrDenied
		}
		return fn()
	})
}
