package machine

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/komari-monitor/komari/database/models"
	enroll "github.com/komari-monitor/komari/internal/enrollment"
	"github.com/komari-monitor/komari/internal/pki"
	"strings"
	"testing"
)

func TestIdentityCenterProjectionAndControlledActions(t *testing.T) {
	svc, _, now := identityFixture(t)
	ctx := context.Background()
	const secret = "test-only-old-credential-must-not-be-listed"
	node := "550e8400-e29b-41d4-a716-446655440089"
	if err := svc.db.Create(&models.Client{UUID: node, Name: "original", Token: secret}).Error; err != nil {
		t.Fatal(err)
	}
	request := AdminRequest{Action: "migration", ConfirmUUID: "wrong", Reason: "test migration"}
	if _, err := svc.ManageIdentity(ctx, node, "owner", request, now); err == nil {
		t.Fatal("missing UUID confirmation accepted")
	}
	request.ConfirmUUID = node
	result, err := svc.ManageIdentity(ctx, node, "owner", request, now)
	if err != nil {
		t.Fatal(err)
	}
	grant := result.(*enroll.CreatedGrant)
	rows, err := svc.ListNodes(ctx, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(rows)
	if strings.Contains(string(raw), secret) || strings.Contains(string(raw), grant.RawToken) || strings.Contains(string(raw), grant.Grant.TokenDigest) {
		t.Fatal("Identity Center exposed a credential or digest")
	}
	if len(rows) != 1 || rows[0].Mode != ModeMigrationPending || rows[0].Migration == nil {
		t.Fatal("missing migration state")
	}
	revoke := AdminRequest{Action: "revoke-grant", ConfirmUUID: node, Reason: "cancel pending migration", GrantID: grant.Grant.GrantID}
	if _, err = svc.ManageIdentity(ctx, "550e8400-e29b-41d4-a716-446655440090", "owner", revoke, now); err == nil {
		t.Fatal("cross-node grant revocation accepted")
	}
	if _, err = svc.ManageIdentity(ctx, node, "owner", revoke, now); err != nil {
		t.Fatal(err)
	}
	revoke.Action = "revoke-node"
	if _, err = svc.ManageIdentity(ctx, node, "owner", revoke, now); err != nil {
		t.Fatal("legacy permanent fence falsely reported as failure", err)
	}
	if svc.AllowLegacy(ctx, node) {
		t.Fatal("legacy node survived permanent revocation")
	}

}
func TestFrozenIdentityResumesOnlyMTLSAndRevokedIdentityNeverResumes(t *testing.T) {
	svc, _, old, now := renewalFixture(t)
	ctx := context.Background()
	node := old.NodeUUID
	req := AdminRequest{Action: "freeze", ConfirmUUID: node, Reason: "investigation"}
	if _, err := svc.ManageIdentity(ctx, node, "owner", req, now); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Verify(ctx, []byte(old.ChainPEM), false, now); err == nil {
		t.Fatal("frozen identity authenticated")
	}
	req.Action = "resume"
	if _, err := svc.ManageIdentity(ctx, node, "owner", req, now); err != nil {
		t.Fatal(err)
	}
	if svc.AllowLegacy(ctx, node) {
		t.Fatal("recovery enabled legacy credential")
	}
	if _, err := svc.Verify(ctx, []byte(old.ChainPEM), false, now); err != nil {
		t.Fatal(err)
	}
	req.Action = "revoke-node"
	if _, err := svc.ManageIdentity(ctx, node, "owner", req, now); err != nil {
		t.Fatal(err)
	}
	req.Action = "resume"
	if _, err := svc.ManageIdentity(ctx, node, "owner", req, now); err == nil {
		t.Fatal("permanent revocation recovered")
	}
	audits, err := svc.NodeAudits(ctx, node)
	if err != nil || len(audits.Machine) < 3 || len(audits.PKI) == 0 {
		t.Fatal("identity audit missing", err)
	}
}

func TestRevocationWatermarkBlocksGrantsAndFlagsIdentityCenter(t *testing.T) {
	svc, _, issued, now := renewalFixture(t)
	ctx := context.Background()
	rows, err := svc.ListNodes(ctx, 0, now)
	if err != nil || len(rows) != 1 || !rows[0].Integrity || !rows[0].FenceOK || !rows[0].WatermarkOK {
		t.Fatal("clean initial state not recognized", err)
	}
	// Simulate a restored database with prior revocations but no matching ledger.
	if err := svc.db.Create(&pki.RevocationWatermark{ID: 1, LastSeq: 1, UpdatedAt: now}).Error; err != nil {
		t.Fatal(err)
	}
	rows, err = svc.ListNodes(ctx, 0, now)
	if err != nil || len(rows) != 1 {
		t.Fatal(err)
	}
	v := rows[0]
	if v.NodeUUID != issued.NodeUUID || v.Mode != ModeMTLSOnly || v.Integrity || !v.FenceOK || v.WatermarkOK || len(v.Certificates) != 1 || v.Certificates[0].Status != "unavailable" {
		t.Fatal("watermark mismatch hidden or conflated with mode drift")
	}
	if grant, err := svc.Enrollment().CreateGrant(ctx, enroll.CreateGrantRequest{NodeName: "blocked", Now: now}); grant != nil || !errors.Is(err, pki.ErrRevocationIntegrityLost) {
		t.Fatal("registration grant not blocked", err)
	}
	const legacy = "550e8400-e29b-41d4-a716-446655440089"
	if err := svc.db.Create(&models.Client{UUID: legacy, Name: "legacy", Token: "test-only"}).Error; err != nil {
		t.Fatal(err)
	}
	if grant, err := svc.StartMigration(ctx, legacy, "owner", now); grant != nil || !errors.Is(err, pki.ErrRevocationIntegrityLost) {
		t.Fatal("migration not blocked", err)
	}
	if mode, err := svc.Mode(ctx, legacy); err != nil || mode.Mode != ModeLegacy || mode.PendingGrantID != "" {
		t.Fatal("failed migration mutated mode", err)
	}
	var pending int64
	if err := svc.db.Model(&enroll.EnrollmentGrant{}).Where("status = ?", enroll.GrantStatusPending).Count(&pending).Error; err != nil || pending != 0 {
		t.Fatal("orphan pending grant", err)
	}
}
