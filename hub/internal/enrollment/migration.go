package enrollment

import (
	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/internal/pki"
	"gorm.io/gorm"
)

// CreateMigrationGrantTx is an internal administrator operation. The UUID is
// resolved from an existing monitoring row, never from an Agent enrollment body.
// The caller must atomically reserve the authentication mode in this same tx.
func (s *Service) CreateMigrationGrantTx(tx *gorm.DB, node string, req CreateGrantRequest) (*CreatedGrant, error) {
	if tx == nil || !s.Enabled() {
		return nil, pki.ErrDisabled
	}
	validated, err := pki.ValidateNodeUUID(node)
	if err != nil {
		return nil, err
	}
	var client models.Client
	if err = tx.Select("uuid", "name").Where("uuid = ?", validated).First(&client).Error; err != nil {
		return nil, err
	}
	req.NodeName = client.Name
	if req.NodeName == "" || len(req.NodeName) > MaxNodeNameLen {
		req.NodeName = client.UUID
	}
	req.EnrollmentPurpose = PurposeMigrationReserved
	created, err := s.buildGrant(req, client.UUID)
	if err != nil {
		return nil, err
	}
	if err = s.createGrantTx(tx, created, req.AuditRef); err != nil {
		return nil, err
	}
	return created, nil
}
