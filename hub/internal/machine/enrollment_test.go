package machine

import (
	"context"
	"crypto/ed25519"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/komari-monitor/komari/database/models"
	enroll "github.com/komari-monitor/komari/internal/enrollment"
	"github.com/komari-monitor/komari/internal/pki"
	v2 "github.com/komari-monitor/komari/protocol/v2"
)

func identityFixture(t *testing.T) (*Service, *pki.Service, time.Time) {
	svc, pk, now, _, _ := identityFixtureWithCA(t)
	return svc, pk, now
}
func identityFixtureWithCA(t *testing.T) (*Service, *pki.Service, time.Time, *pki.GeneratedRootCA, string) {
	t.Helper()
	now := time.Now().UTC()
	dir := t.TempDir()
	db := testDB(t, filepath.Join(dir, "identity.db"))
	root, err := pki.GenerateRootCA(pki.RootCAOptions{Now: now.Add(-48 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	caDir := filepath.Join(dir, "pki")
	slot, err := pki.InitIssuingSlot(caDir, "test", "Test only issuing CA")
	if err != nil {
		t.Fatal(err)
	}
	csr, err := os.ReadFile(slot.CSRPath)
	if err != nil {
		t.Fatal(err)
	}
	issuer, err := pki.SignIssuingCA(root.Certificate, root.PrivateKey, csr, pki.IssueCAOptions{Now: now.Add(-48 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pki.ActivateIssuingSlot(caDir, "test", issuer.CertificatePEM, root.CertificatePEM, now); err != nil {
		t.Fatal(err)
	}
	cfg, err := pki.ResolvePKIDirConfig(caDir, pki.DefaultTrustDomain)
	if err != nil {
		t.Fatal(err)
	}
	authority, err := pki.LoadIssuingAuthority(cfg, now)
	if err != nil {
		t.Fatal(err)
	}
	pk, err := pki.NewService(db, authority)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := New(db, pk, filepath.Join(dir, "auth"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := v2.FormatPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	if err = svc.ConfigureEnrollment(func() (string, string, bool) { return encoded, v2.PublicKeyID(pub), true }); err != nil {
		t.Fatal(err)
	}
	return svc, pk, now, root, caDir
}
func redeemFixture(t *testing.T, svc *Service, grant *enroll.CreatedGrant, now time.Time) *enroll.EnrollmentResult {
	t.Helper()
	_, csr, err := pki.GenerateNodeCSR(grant.Grant.NodeUUID, pki.DefaultTrustDomain)
	if err != nil {
		t.Fatal(err)
	}
	issued, err := svc.Enrollment().Redeem(context.Background(), enroll.RedeemRequest{Token: grant.RawToken, RequestID: "test-request-001", CSRPEM: string(csr), Now: now})
	if err != nil {
		t.Fatal(err)
	}
	return issued
}
func TestMigrationRetainsOriginalNodeAndAtomicallyDisablesLegacy(t *testing.T) {
	svc, _, now := identityFixture(t)
	ctx := context.Background()
	original := models.Client{UUID: "550e8400-e29b-41d4-a716-446655440001", Token: "test-only-original-token", Name: "Original", Group: "existing-group", Tags: "existing-tag", Remark: "private test note"}
	if err := svc.db.Create(&original).Error; err != nil {
		t.Fatal(err)
	}
	var grant *enroll.CreatedGrant
	var mu sync.Mutex
	success := 0
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			created, err := svc.StartMigration(ctx, original.UUID, "owner", now)
			if err == nil {
				mu.Lock()
				success++
				grant = created
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if success != 1 || grant == nil || grant.Grant.NodeUUID != original.UUID {
		t.Fatalf("concurrent migration created %d grants", success)
	}
	boot, err := svc.Enrollment().Bootstrap(ctx, grant.RawToken, "", now)
	if err != nil || boot.NodeUUID != original.UUID {
		t.Fatal("migration changed original UUID")
	}
	_, wrongCSR, err := pki.GenerateNodeCSR("550e8400-e29b-41d4-a716-446655440002", pki.DefaultTrustDomain)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Enrollment().Redeem(ctx, enroll.RedeemRequest{Token: grant.RawToken, RequestID: "wrong-node-request", CSRPEM: string(wrongCSR), Now: now}); err == nil {
		t.Fatal("cross-node migration CSR accepted")
	}
	issued := redeemFixture(t, svc, grant, now)
	if !svc.AllowLegacy(ctx, original.UUID) {
		t.Fatal("pending migration prematurely removed monitoring authentication")
	}
	if _, err = svc.Verify(ctx, []byte(issued.ChainPEM), false, now); err == nil {
		t.Fatal("unconfirmed identity gained operational transport")
	}
	if _, err = svc.Verify(ctx, []byte(issued.ChainPEM), true, now); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := svc.Confirm(ctx, []byte(issued.ChainPEM), now); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if svc.AllowLegacy(ctx, original.UUID) {
		t.Fatal("old token remained usable after confirmation")
	}
	var actual models.Client
	if err = svc.db.Where("uuid = ?", original.UUID).First(&actual).Error; err != nil {
		t.Fatal(err)
	}
	if actual.UUID != original.UUID || actual.Token != original.Token || actual.Name != original.Name || actual.Group != original.Group || actual.Tags != original.Tags || actual.Remark != original.Remark {
		t.Fatal("migration overwrote original node metadata")
	}
	var count int64
	svc.db.Model(&models.Client{}).Count(&count)
	if count != 1 {
		t.Fatal("migration duplicated monitoring node")
	}
	svc.db.Model(&Audit{}).Where("event = ?", "auth."+ModeMTLSOnly).Count(&count)
	if count != 1 {
		t.Fatal("confirmation was not idempotent")
	}
	if _, err = svc.StartMigration(ctx, original.UUID, "owner", now); err == nil {
		t.Fatal("mtls-only node restarted legacy migration")
	}
}
func TestNewEnrollmentRequiresMTLSConfirmationAndDoesNotDuplicateNode(t *testing.T) {
	svc, _, now := identityFixture(t)
	ctx := context.Background()
	grant, err := svc.Enrollment().CreateGrant(ctx, enroll.CreateGrantRequest{NodeName: "new-node", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	issued := redeemFixture(t, svc, grant, now)
	var count int64
	svc.db.Model(&models.Client{}).Count(&count)
	if count != 0 {
		t.Fatal("enrollment prematurely inserted monitoring node")
	}
	if _, err = svc.Confirm(ctx, []byte(issued.ChainPEM), now); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Confirm(ctx, []byte(issued.ChainPEM), now); err != nil {
		t.Fatal(err)
	}
	svc.db.Model(&models.Client{}).Count(&count)
	if count != 1 {
		t.Fatal("confirmation duplicated monitoring node")
	}
	if _, err = svc.Verify(ctx, []byte(issued.ChainPEM), false, now); err != nil {
		t.Fatal(err)
	}
	if err = svc.SetMode(ctx, grant.Grant.NodeUUID, ModeSuspended, "owner", "freeze", now); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Verify(ctx, []byte(issued.ChainPEM), true, now); err == nil {
		t.Fatal("frozen certificate authenticated")
	}
}
func TestMigrationCanReissueRevokedUnusedGrantWithoutDeletingHistory(t *testing.T) {
	svc, _, now := identityFixture(t)
	ctx := context.Background()
	node := "550e8400-e29b-41d4-a716-446655440003"
	if err := svc.db.Create(&models.Client{UUID: node, Name: "existing", Token: "test-only-legacy"}).Error; err != nil {
		t.Fatal(err)
	}
	first, err := svc.StartMigration(ctx, node, "owner", now)
	if err != nil {
		t.Fatal(err)
	}
	if err = svc.Enrollment().RevokeGrant(ctx, first.Grant.GrantID, "owner", "cancel", "", now); err != nil {
		t.Fatal(err)
	}
	second, err := svc.StartMigration(ctx, node, "owner", now)
	if err != nil {
		t.Fatal(err)
	}
	if first.Grant.GrantID == second.Grant.GrantID || first.Grant.NodeUUID != second.Grant.NodeUUID {
		t.Fatal("retry changed identity or reused credential intent")
	}
	if _, err = svc.Enrollment().Bootstrap(ctx, first.RawToken, "", now); err == nil {
		t.Fatal("revoked grant revived")
	}
	var count int64
	svc.db.Model(&enroll.EnrollmentGrant{}).Where("node_uuid = ?", node).Count(&count)
	if count != 2 {
		t.Fatal("migration grant history lost")
	}
}
func TestMachineAuditFailureRollsBackGrantAndCertificateTogether(t *testing.T) {
	svc, _, now := identityFixture(t)
	ctx := context.Background()
	grant, err := svc.Enrollment().CreateGrant(ctx, enroll.CreateGrantRequest{NodeName: "fail-audit", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if err = svc.db.Migrator().DropTable(&Audit{}); err != nil {
		t.Fatal(err)
	}
	_, csr, err := pki.GenerateNodeCSR(grant.Grant.NodeUUID, pki.DefaultTrustDomain)
	if err != nil {
		t.Fatal(err)
	}
	if result, err := svc.Enrollment().Redeem(ctx, enroll.RedeemRequest{Token: grant.RawToken, RequestID: "fail-audit-request", CSRPEM: string(csr), Now: now}); err == nil || result != nil {
		t.Fatal("audit failure returned certificate")
	}
	var rec enroll.EnrollmentGrant
	if err = svc.db.Where("grant_id = ?", grant.Grant.GrantID).First(&rec).Error; err != nil || rec.Status != enroll.GrantStatusPending {
		t.Fatal("audit failure consumed grant")
	}
	var count int64
	svc.db.Model(&pki.NodeCertificate{}).Count(&count)
	if count != 0 {
		t.Fatal("audit failure registered orphan certificate")
	}
}

func TestMTLSOnlyFenceRejectsPreConfirmationDatabaseSnapshot(t *testing.T) {
	svc, pk, now := identityFixture(t)
	ctx := context.Background()
	node := "550e8400-e29b-41d4-a716-446655440004"
	if err := svc.db.Create(&models.Client{UUID: node, Token: "test-only-legacy-old"}).Error; err != nil {
		t.Fatal(err)
	}
	grant, err := svc.StartMigration(ctx, node, "owner", now)
	if err != nil {
		t.Fatal(err)
	}
	issued := redeemFixture(t, svc, grant, now)
	snapshot := filepath.Join(t.TempDir(), "before-confirm.db")
	if err = svc.db.Exec("VACUUM INTO ?", snapshot).Error; err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Confirm(ctx, []byte(issued.ChainPEM), now); err != nil {
		t.Fatal(err)
	}
	restored := testDB(t, snapshot)
	restoredPK, err := pki.NewService(restored, pk.Authority())
	if err != nil {
		t.Fatal(err)
	}
	reopened, err := New(restored, restoredPK, svc.fence.root.Name())
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if reopened.AllowLegacy(ctx, node) {
		t.Fatal("pre-confirmation SQLite snapshot reenabled token")
	}
	if _, err = reopened.Verify(ctx, []byte(issued.ChainPEM), true, now); err == nil {
		t.Fatal("inconsistent restored mode authenticated silently")
	}
	if err = reopened.ReconcileMode(ctx, node, "owner", now); err != nil {
		t.Fatal(err)
	}
	if reopened.AllowLegacy(ctx, node) {
		t.Fatal("reconciliation reenabled token")
	}
	if _, err = reopened.Verify(ctx, []byte(issued.ChainPEM), false, now); err != nil {
		t.Fatal(err)
	}
}
func TestIndeterminateConfirmationRequiresExplicitRestrictiveRecovery(t *testing.T) {
	svc, _, now := identityFixture(t)
	ctx := context.Background()
	grant, err := svc.Enrollment().CreateGrant(ctx, enroll.CreateGrantRequest{NodeName: "interrupted", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	issued := redeemFixture(t, svc, grant, now)
	if err = svc.db.Migrator().DropTable(&Audit{}); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Confirm(ctx, []byte(issued.ChainPEM), now); err == nil {
		t.Fatal("confirmation fault not reached")
	}
	if svc.AllowLegacy(ctx, grant.Grant.NodeUUID) {
		t.Fatal("indeterminate confirmation permitted token")
	}
	if err = svc.db.AutoMigrate(&Audit{}); err != nil {
		t.Fatal(err)
	}
	if err = svc.ReconcileMode(ctx, grant.Grant.NodeUUID, "owner", now); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Confirm(ctx, []byte(issued.ChainPEM), now); err != nil {
		t.Fatal(err)
	}
	var count int64
	svc.db.Model(&models.Client{}).Where("uuid = ?", grant.Grant.NodeUUID).Count(&count)
	if count != 1 {
		t.Fatal("explicit recovery lost original node UUID")
	}
}
func TestMigrationIndexUpgradePreservesOldGrant(t *testing.T) {
	svc, _, now := identityFixture(t)
	ctx := context.Background()
	node := "550e8400-e29b-41d4-a716-446655440005"
	if err := svc.db.Create(&models.Client{UUID: node, Token: "test-only-old-schema"}).Error; err != nil {
		t.Fatal(err)
	}
	first, err := svc.StartMigration(ctx, node, "owner", now)
	if err != nil {
		t.Fatal(err)
	}
	if err = svc.Enrollment().RevokeGrant(ctx, first.Grant.GrantID, "owner", "cancel", "", now); err != nil {
		t.Fatal(err)
	}
	if err = svc.db.Exec("CREATE UNIQUE INDEX idx_pki_enrollment_grants_node_uuid ON pki_enrollment_grants(node_uuid)").Error; err != nil {
		t.Fatal(err)
	}
	if err = svc.ConfigureEnrollment(nil); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.StartMigration(ctx, node, "owner", now); err != nil {
		t.Fatal(err)
	}
	var original enroll.EnrollmentGrant
	if err = svc.db.Where("grant_id = ?", first.Grant.GrantID).First(&original).Error; err != nil || original.Status != enroll.GrantStatusRevoked || original.NodeUUID != node {
		t.Fatal("schema upgrade changed original grant")
	}
}

func TestP103EnrolledIdentityCanConfirmWithoutInventingNewUUID(t *testing.T) {
	svc, pk, now := identityFixture(t)
	ctx := context.Background()
	oldEnrollment, err := enroll.NewService(svc.db, pk, nil)
	if err != nil {
		t.Fatal(err)
	}
	grant, err := oldEnrollment.CreateGrant(ctx, enroll.CreateGrantRequest{NodeName: "pre-P104", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	_, csr, err := pki.GenerateNodeCSR(grant.Grant.NodeUUID, pki.DefaultTrustDomain)
	if err != nil {
		t.Fatal(err)
	}
	issued, err := oldEnrollment.Redeem(ctx, enroll.RedeemRequest{Token: grant.RawToken, RequestID: "pre-P104-request", CSRPEM: string(csr), Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Verify(ctx, []byte(issued.ChainPEM), true, now); err != nil {
		t.Fatal(err)
	}
	confirmed, err := svc.Confirm(ctx, []byte(issued.ChainPEM), now)
	if err != nil || confirmed.NodeUUID != grant.Grant.NodeUUID {
		t.Fatal("P10.3 identity compatibility lost")
	}
}
func TestRegisteredCertificateCannotTakeOverLegacyNodeWithoutMigrationGrant(t *testing.T) {
	svc, pk, now := identityFixture(t)
	ctx := context.Background()
	node := "550e8400-e29b-41d4-a716-446655440006"
	if err := svc.db.Create(&models.Client{UUID: node, Token: "test-only-existing"}).Error; err != nil {
		t.Fatal(err)
	}
	_, csr, err := pki.GenerateNodeCSR(node, pki.DefaultTrustDomain)
	if err != nil {
		t.Fatal(err)
	}
	issued, err := pk.IssueAndRegister(ctx, pki.IssueAndRegisterRequest{NodeUUID: node, CSRPEM: csr, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Verify(ctx, issued.ChainPEM, true, now); err == nil {
		t.Fatal("registered certificate bypassed explicit migration grant")
	}
	if _, err = svc.Confirm(ctx, issued.ChainPEM, now); err == nil {
		t.Fatal("certificate took over legacy node without administrator intent")
	}
	if !svc.AllowLegacy(ctx, node) {
		t.Fatal("rejected takeover changed old monitoring node")
	}
}
