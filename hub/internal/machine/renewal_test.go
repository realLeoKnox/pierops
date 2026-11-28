package machine

import (
	"context"
	enroll "github.com/komari-monitor/komari/internal/enrollment"
	"github.com/komari-monitor/komari/internal/pki"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func renewalFixture(t *testing.T) (*Service, *pki.Service, *enroll.EnrollmentResult, time.Time) {
	t.Helper()
	svc, pk, now := identityFixture(t)
	oldTime := now.Add(-40 * time.Hour)
	grant, err := svc.Enrollment().CreateGrant(context.Background(), enroll.CreateGrantRequest{NodeName: "rotation-test", Now: oldTime})
	if err != nil {
		t.Fatal(err)
	}
	issued := redeemFixture(t, svc, grant, oldTime)
	if _, err = svc.Confirm(context.Background(), []byte(issued.ChainPEM), now); err != nil {
		t.Fatal(err)
	}
	return svc, pk, issued, now
}
func TestRenewalRotatesKeyRecoversExactResponseAndRetiresOldIdentity(t *testing.T) {
	svc, pk, old, now := renewalFixture(t)
	ctx := context.Background()
	_, csr, err := pki.GenerateNodeCSR(old.NodeUUID, old.TrustDomain)
	if err != nil {
		t.Fatal(err)
	}
	request := RenewalRequest{RequestID: "renewal-idempotent-001", CSRPEM: string(csr)}
	var wg sync.WaitGroup
	results := make(chan *enroll.EnrollmentResult, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := svc.Renew(ctx, []byte(old.ChainPEM), request, now)
			if err != nil {
				t.Error(err)
				return
			}
			results <- result
		}()
	}
	wg.Wait()
	close(results)
	var next *enroll.EnrollmentResult
	for result := range results {
		if next != nil && next.ChainPEM != result.ChainPEM {
			t.Fatal("retry resigned certificate")
		}
		next = result
	}
	if next == nil || next.SerialNumber == old.SerialNumber || next.NodeUUID != old.NodeUUID {
		t.Fatal("rotation identity mismatch")
	}
	var count int64
	svc.db.Model(&pki.NodeCertificate{}).Where("node_uuid = ?", old.NodeUUID).Count(&count)
	if count != 2 {
		t.Fatalf("registered %d certificates", count)
	}
	other := request
	other.RequestID = "other-request-001"
	if _, err = svc.Renew(ctx, []byte(old.ChainPEM), other, now); err == nil {
		t.Fatal("parallel pending issuance accepted")
	}
	_, different, _ := pki.GenerateNodeCSR(old.NodeUUID, old.TrustDomain)
	other = request
	other.CSRPEM = string(different)
	if _, err = svc.Renew(ctx, []byte(old.ChainPEM), other, now); err == nil {
		t.Fatal("request ID reused with different key")
	}
	snapshot := filepath.Join(t.TempDir(), "pre-confirm.db")
	if err = svc.db.Exec("VACUUM INTO ?", snapshot).Error; err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Confirm(ctx, []byte(next.ChainPEM), now); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Verify(ctx, []byte(old.ChainPEM), false, now.Add(time.Minute)); err != nil {
		t.Fatal("overlap missing", err)
	}
	deadline := now.Add(RenewalOverlap)
	if _, err = svc.Verify(ctx, []byte(old.ChainPEM), false, deadline); err == nil {
		t.Fatal("old identity survived deadline")
	}
	if _, err = svc.Verify(ctx, []byte(next.ChainPEM), false, deadline); err != nil {
		t.Fatal(err)
	}
	restored := testDB(t, snapshot)
	restoredPK, err := pki.NewService(restored, pk.Authority())
	if err != nil {
		t.Fatal(err)
	}
	restarted, err := New(restored, restoredPK, svc.fence.root.Name())
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	if _, err = restarted.Verify(ctx, []byte(old.ChainPEM), false, deadline); err == nil {
		t.Fatal("restored SQLite extended overlap")
	}
	if _, err = restarted.Confirm(ctx, []byte(next.ChainPEM), now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err = restarted.Verify(ctx, []byte(old.ChainPEM), false, deadline); err == nil {
		t.Fatal("repeat confirmation extended overlap")
	}
	if err = svc.RetireDueRenewals(ctx, deadline); err != nil {
		t.Fatal(err)
	}
	if _, err = pk.VerifyRegisteredClientCertificate(ctx, []byte(old.ChainPEM), deadline); err == nil {
		t.Fatal("old serial not revoked in durable PKI ledger")
	}
	if _, err = svc.Verify(ctx, []byte(next.ChainPEM), false, deadline); err != nil {
		t.Fatal("rotation revoked new serial", err)
	}
}
func TestRenewalRejectsEarlyCrossNodeAndAuditFailure(t *testing.T) {
	svc, _, old, now := renewalFixture(t)
	ctx := context.Background()
	_, wrong, _ := pki.GenerateNodeCSR("550e8400-e29b-41d4-a716-446655440099", old.TrustDomain)
	if _, err := svc.Renew(ctx, []byte(old.ChainPEM), RenewalRequest{"wrong-node-renewal", string(wrong)}, now); err == nil {
		t.Fatal("cross node CSR accepted")
	}
	_, csr, _ := pki.GenerateNodeCSR(old.NodeUUID, old.TrustDomain)
	if _, err := svc.Renew(ctx, []byte(old.ChainPEM), RenewalRequest{"too-early-renewal", string(csr)}, old.NotBefore.Add(time.Hour)); err == nil {
		t.Fatal("early renewal accepted")
	}
	if err := svc.db.Migrator().DropTable(&Audit{}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Renew(ctx, []byte(old.ChainPEM), RenewalRequest{"audit-failure-renewal", string(csr)}, now); err == nil {
		t.Fatal("audit failure returned certificate")
	}
	var count int64
	svc.db.Model(&pki.NodeCertificate{}).Where("node_uuid = ?", old.NodeUUID).Count(&count)
	if count != 1 {
		t.Fatal("audit failure left orphan certificate")
	}
	svc.db.Model(&Renewal{}).Count(&count)
	if count != 0 {
		t.Fatal("audit failure left renewal intent")
	}
}

func TestRenewalRecoveryKeepsOriginalIssuerAcrossCARotation(t *testing.T) {
	svc, _, now, root, dir := identityFixtureWithCA(t)
	ctx := context.Background()
	before := now.Add(-40 * time.Hour)
	grant, err := svc.Enrollment().CreateGrant(ctx, enroll.CreateGrantRequest{NodeName: "CA rotation renewal", Now: before})
	if err != nil {
		t.Fatal(err)
	}
	old := redeemFixture(t, svc, grant, before)
	if _, err = svc.Confirm(ctx, []byte(old.ChainPEM), now); err != nil {
		t.Fatal(err)
	}
	_, csr, err := pki.GenerateNodeCSR(old.NodeUUID, old.TrustDomain)
	if err != nil {
		t.Fatal(err)
	}
	req := RenewalRequest{"renew-ca-rotation-001", string(csr)}
	next, err := svc.Renew(ctx, []byte(old.ChainPEM), req, now)
	if err != nil {
		t.Fatal(err)
	}
	slot, err := pki.InitIssuingSlot(dir, "next", "next test CA")
	if err != nil {
		t.Fatal(err)
	}
	caCSR, err := os.ReadFile(slot.CSRPath)
	if err != nil {
		t.Fatal(err)
	}
	issuer, err := pki.SignIssuingCA(root.Certificate, root.PrivateKey, caCSR, pki.IssueCAOptions{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pki.ActivateIssuingSlot(dir, "next", issuer.CertificatePEM, root.CertificatePEM, now); err != nil {
		t.Fatal(err)
	}
	recovered, err := svc.Renew(ctx, []byte(old.ChainPEM), req, now)
	if err != nil {
		t.Fatal(err)
	}
	if recovered.ChainPEM != next.ChainPEM || recovered.IssuingCAID != next.IssuingCAID {
		t.Fatal("CA rotation changed recovered renewal certificate or issuer")
	}
	if _, err = svc.Confirm(ctx, []byte(next.ChainPEM), now); err != nil {
		t.Fatal(err)
	}
	if err = pki.RetireIssuingSlot(dir, "test", "test overlap finished", now); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Renew(ctx, []byte(old.ChainPEM), req, now); err == nil {
		t.Fatal("retired issuing CA authorized renewal recovery")
	}
	if _, err = svc.Verify(ctx, []byte(next.ChainPEM), false, now); err == nil {
		t.Fatal("retired CA renewal certificate authenticated")
	}
}

func TestRevokedUnconfirmedRenewalDoesNotStrandOwnerRecoveredIdentity(t *testing.T) {
	svc, pk, old, now := renewalFixture(t)
	ctx := context.Background()
	_, csr, _ := pki.GenerateNodeCSR(old.NodeUUID, old.TrustDomain)
	candidate, err := svc.Renew(ctx, []byte(old.ChainPEM), RenewalRequest{"abandoned-candidate-001", string(csr)}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err = pk.RevokeCertificate(ctx, candidate.SerialNumber, "owner", "lost candidate", "", now); err != nil {
		t.Fatal(err)
	}
	// Explicit administrator PKI recovery establishes a different registered
	// key for the same UUID; neither an old token nor an expired cert does this.
	_, replacementCSR, _ := pki.GenerateNodeCSR(old.NodeUUID, old.TrustDomain)
	replacement, err := pk.IssueAndRegister(ctx, pki.IssueAndRegisterRequest{NodeUUID: old.NodeUUID, CSRPEM: replacementCSR, Actor: "owner", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	_, nextCSR, _ := pki.GenerateNodeCSR(old.NodeUUID, old.TrustDomain)
	later := now.Add(40 * time.Hour)
	if _, err = svc.Renew(ctx, replacement.ChainPEM, RenewalRequest{"recovered-node-renewal", string(nextCSR)}, later); err != nil {
		t.Fatal("revoked candidate permanently occupied renewal slot", err)
	}
}
