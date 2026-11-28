package machine

import (
	"context"
	"encoding/json"
	"github.com/komari-monitor/komari/database/models"
	enroll "github.com/komari-monitor/komari/internal/enrollment"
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
