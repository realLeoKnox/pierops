package machine

import (
	"context"
	"errors"
	"gorm.io/gorm"
	"strings"
	"time"

	enroll "github.com/komari-monitor/komari/internal/enrollment"
	"github.com/komari-monitor/komari/internal/pki"
)

// Explicit projection: legacy credentials, grant digests and PEM material never
// enter Identity Center responses. Public full DER fingerprints remain visible.
type CertificateView struct {
	Serial           string    `json:"serial"`
	Status           string    `json:"status"`
	Fingerprint      string    `json:"fingerprint"`
	IssuingCAID      string    `json:"issuing_ca_id"`
	IssuedAt         time.Time `json:"issued_at"`
	NotBefore        time.Time `json:"not_before"`
	NotAfter         time.Time `json:"not_after"`
	RemainingSeconds int64     `json:"remaining_seconds"`
}
type GrantView struct {
	ID        string    `json:"id"`
	Status    string    `json:"status"`
	ExpiresAt time.Time `json:"expires_at"`
}
type NodeView struct {
	NodeUUID      string            `json:"node_uuid"`
	Name          string            `json:"name"`
	Mode          string            `json:"auth_mode"`
	FenceOK       bool              `json:"fence_ok"`
	WatermarkOK   bool              `json:"revocation_watermark_ok"`
	Integrity     bool              `json:"integrity_ok"`
	Connections   []string          `json:"connections"`
	CurrentSerial string            `json:"current_serial"`
	LastRenewedAt *time.Time        `json:"last_renewed_at,omitempty"`
	Certificates  []CertificateView `json:"certificates"`
	Migration     *GrantView        `json:"migration,omitempty"`
}
type AuditView struct {
	Machine    []Audit                       `json:"machine"`
	PKI        []pki.IdentityAuditEvent      `json:"pki"`
	Enrollment []enroll.EnrollmentAuditEvent `json:"enrollment"`
}

func (s *Service) ListNodes(ctx context.Context, page int, now time.Time) ([]NodeView, error) {
	if page < 0 || page > 100000 {
		return nil, ErrDenied
	}
	var nodes []struct {
		NodeUUID string
		Name     string
	}
	if err := s.db.WithContext(ctx).Raw(`SELECT uuid AS node_uuid, name FROM clients UNION ALL SELECT node_uuid, '' AS name FROM pki_node_identities WHERE node_uuid NOT IN (SELECT uuid FROM clients) ORDER BY node_uuid LIMIT 100 OFFSET ?`, page*100).Scan(&nodes).Error; err != nil {
		return nil, err
	}
	watermarkOK := s.pki.CheckRevocationWatermarkTx(s.db.WithContext(ctx)) == nil
	result := make([]NodeView, 0, len(nodes))
	for _, node := range nodes {
		mode, err := s.Mode(ctx, node.NodeUUID)
		view := NodeView{NodeUUID: node.NodeUUID, Name: node.Name, Mode: mode.Mode, FenceOK: err == nil, WatermarkOK: watermarkOK, Integrity: err == nil && watermarkOK, LastRenewedAt: mode.LastRenewedAt, Connections: s.ConnectionModes(node.NodeUUID), Certificates: []CertificateView{}}
		if err != nil {
			view.Mode = "integrity_error"
		}
		var id pki.NodeIdentity
		if err = s.db.WithContext(ctx).Where("node_uuid = ?", node.NodeUUID).Find(&id).Error; err != nil {
			return nil, err
		}
		view.CurrentSerial = id.ActiveSerial
		var certs []pki.NodeCertificate
		if err = s.db.WithContext(ctx).Select("serial_number,status,cert_fingerprint,issuing_ca_id,issued_at,not_before,not_after").Where("node_uuid = ?", node.NodeUUID).Order("id DESC").Limit(10).Find(&certs).Error; err != nil {
			return nil, err
		}
		for _, cert := range certs {
			status := cert.Status
			if !now.Before(cert.NotAfter) && status == pki.CertStatusActive {
				status = pki.CertStatusExpired
			}
			if status == pki.CertStatusActive && s.pki != nil {
				if _, _, err = s.pki.RegisteredCertificateMaterialTx(s.db.WithContext(ctx), node.NodeUUID, cert.SerialNumber, now); err != nil {
					status = "unavailable"
				}
			}
			remaining := int64(cert.NotAfter.Sub(now).Seconds())
			if remaining < 0 {
				remaining = 0
			}
			view.Certificates = append(view.Certificates, CertificateView{cert.SerialNumber, status, cert.CertFingerprint, cert.IssuingCAID, cert.IssuedAt, cert.NotBefore, cert.NotAfter, remaining})
		}
		if mode.PendingGrantID != "" {
			var grant enroll.EnrollmentGrant
			if err = s.db.WithContext(ctx).Select("grant_id,status,expires_at").Where("node_uuid = ? AND grant_id = ?", node.NodeUUID, mode.PendingGrantID).First(&grant).Error; err == nil {
				status := grant.Status
				if status == enroll.GrantStatusPending && !now.Before(grant.ExpiresAt) {
					status = enroll.GrantStatusExpired
				}
				view.Migration = &GrantView{grant.GrantID, status, grant.ExpiresAt}
			}
		}
		result = append(result, view)
	}
	return result, nil
}
func (s *Service) NodeAudits(ctx context.Context, node string) (*AuditView, error) {
	if node == "" {
		return nil, ErrDenied
	}
	result := &AuditView{}
	db := s.db.WithContext(ctx)
	for _, query := range []struct {
		dst   any
		order string
	}{{&result.Machine, "id DESC"}, {&result.PKI, "id DESC"}, {&result.Enrollment, "id DESC"}} {
		if err := db.Where("node_uuid = ?", node).Order(query.order).Limit(100).Find(query.dst).Error; err != nil {
			return nil, err
		}
	}
	return result, nil
}

type AdminRequest struct {
	Action      string `json:"action"`
	ConfirmUUID string `json:"confirm_uuid"`
	Reason      string `json:"reason"`
	Serial      string `json:"serial,omitempty"`
	GrantID     string `json:"grant_id,omitempty"`
}

func (s *Service) ManageIdentity(ctx context.Context, node, actor string, req AdminRequest, now time.Time) (any, error) {
	if node == "" || actor == "" || req.ConfirmUUID != node || strings.TrimSpace(req.Reason) == "" || len(req.Reason) > 255 {
		return nil, ErrDenied
	}
	switch req.Action {
	case "migration":
		return s.StartMigration(ctx, node, actor, now)
	case "revoke-grant":
		var grant enroll.EnrollmentGrant
		if err := s.db.WithContext(ctx).Where("grant_id = ? AND node_uuid = ?", req.GrantID, node).First(&grant).Error; err != nil || grant.Status != enroll.GrantStatusPending {
			return nil, ErrDenied
		}
		if s.Enrollment() == nil {
			return nil, ErrDenied
		}
		return nil, s.Enrollment().RevokeGrant(ctx, grant.GrantID, actor, req.Reason, "", now)
	case "freeze":
		mode, err := s.Mode(ctx, node)
		if err != nil || mode.Mode != ModeMTLSOnly {
			return nil, ErrDenied
		}
		return nil, s.SetMode(ctx, node, ModeSuspended, actor, req.Reason, now)
	case "resume":
		return nil, s.ResumeIdentity(ctx, node, actor, req.Reason, now)
	case "reconcile":
		return nil, s.ReconcileMode(ctx, node, actor, now)
	case "revoke-node":
		if err := s.SetMode(ctx, node, ModeRevoked, actor, req.Reason, now); err != nil {
			return nil, err
		}
		// Fence first: PKI ledger failure cannot leave any machine channel open.
		if s.pki != nil && s.pki.Enabled() {
			var registered int64
			if err := s.db.WithContext(ctx).Model(&pki.NodeIdentity{}).Where("node_uuid = ?", node).Count(&registered).Error; err != nil {
				return nil, err
			}
			// Legacy nodes have no PKI row yet. Their permanent external mode
			// fence is sufficient and must not be reported as a failed action.
			if registered == 0 {
				return nil, nil
			}
			return nil, s.pki.RevokeNodeIdentity(ctx, node, actor, req.Reason, "", now)
		}
		return nil, nil
	case "revoke-cert":
		if s.pki == nil || !s.pki.Enabled() {
			return nil, ErrDenied
		}
		var cert pki.NodeCertificate
		if err := s.db.WithContext(ctx).Where("serial_number = ? AND node_uuid = ?", req.Serial, node).First(&cert).Error; err != nil {
			return nil, ErrDenied
		}
		if err := s.pki.RevokeCertificate(ctx, req.Serial, actor, req.Reason, "", now); err != nil {
			return nil, err
		}
		s.CloseSerialConnections(node, req.Serial)
		s.gate.RLock()
		hook := s.onChange
		s.gate.RUnlock()
		if hook != nil {
			hook(node, "")
		}
		return nil, nil
	default:
		return nil, errors.New("unsupported identity operation")
	}
}

// ResumeIdentity is explicit owner recovery to mTLS only; no token is revived.
func (s *Service) ResumeIdentity(ctx context.Context, node, actor, reason string, now time.Time) error {
	s.authorization.Lock()
	defer s.authorization.Unlock()
	s.gate.Lock()
	defer s.gate.Unlock()
	release, err := lockFile(s.fence.root)
	if err != nil {
		return err
	}
	defer release()
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		mode, err := s.modeAndFenceTx(tx, node)
		if err != nil || mode.Mode != ModeSuspended || mode.ConfirmedAt == nil || s.pki == nil || !s.pki.Enabled() {
			return ErrDenied
		}
		var identity pki.NodeIdentity
		if err = tx.Where("node_uuid = ?", node).First(&identity).Error; err != nil {
			return err
		}
		if _, _, err = s.pki.RegisteredCertificateMaterialTx(tx, node, identity.ActiveSerial, now); err != nil {
			return err
		}
		if err = s.checkRetirement(node, identity.ActiveSerial, now); err != nil {
			return err
		}
		return s.transitionTx(tx, mode, ModeMTLSOnly, actor, reason, now)
	})
}
