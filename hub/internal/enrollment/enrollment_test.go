package enrollment

import (
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/komari-monitor/komari/internal/pki"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func setupTestEnrollment(t *testing.T, now time.Time) (*gorm.DB, *pki.Service, *Service) {
	t.Helper()
	db, pk, service, _, _ := setupEnrollmentFixture(t, now)
	return db, pk, service
}

func setupEnrollmentFixture(t *testing.T, now time.Time) (*gorm.DB, *pki.Service, *Service, *pki.GeneratedRootCA, string) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "enroll.db")), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })

	root, err := pki.GenerateRootCA(pki.RootCAOptions{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	pkiDir := filepath.Join(t.TempDir(), "pki")
	slot, err := pki.InitIssuingSlot(pkiDir, "2026-11-v1", "Enroll Test Issuing CA")
	if err != nil {
		t.Fatal(err)
	}
	csrPEM, _ := os.ReadFile(slot.CSRPath)
	signedCA, err := pki.SignIssuingCA(root.Certificate, root.PrivateKey, csrPEM, pki.IssueCAOptions{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pki.ActivateIssuingSlot(pkiDir, "2026-11-v1", signedCA.CertificatePEM, root.CertificatePEM, now); err != nil {
		t.Fatal(err)
	}
	cfg, err := pki.ResolvePKIDirConfig(pkiDir, pki.DefaultTrustDomain)
	if err != nil {
		t.Fatal(err)
	}
	auth, err := pki.LoadIssuingAuthority(cfg, now)
	if err != nil {
		t.Fatal(err)
	}
	pkiSvc, err := pki.NewService(db, auth)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(db, pkiSvc, func() (string, string, bool) {
		return "ed25519:testHubKey", "0123456789abcdef", true
	})
	if err != nil {
		t.Fatal(err)
	}
	return db, pkiSvc, svc, root, pkiDir
}

func TestEnrollmentGrantLifecycleTokenSecurityAndUniformErrors(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	db, pkiSvc, svc := setupTestEnrollment(t, now)

	created, err := svc.CreateGrant(context.Background(), CreateGrantRequest{
		NodeName:                   "hk-edge-01",
		AllowedInitialCapabilities: []string{"monitoring", "network.read"},
		CreatedBy:                  "owner-1",
		Now:                        now,
	})
	if err != nil {
		t.Fatalf("CreateGrant failed: %v", err)
	}
	if !strings.HasPrefix(created.RawToken, TokenPrefix) || created.Grant.NodeUUID == "" {
		t.Fatalf("unexpected created grant: %+v", created)
	}

	// Raw token MUST NEVER appear in SQLite grants or audits!
	var dbGrant EnrollmentGrant
	if err := db.Where("grant_id = ?", created.Grant.GrantID).First(&dbGrant).Error; err != nil {
		t.Fatal(err)
	}
	if dbGrant.TokenDigest == "" || dbGrant.TokenDigest == created.RawToken || strings.Contains(dbGrant.TokenDigest, TokenPrefix) {
		t.Fatal("raw token must never be stored in database")
	}
	audits, err := svc.ListAudits(context.Background(), 50)
	if err != nil {
		t.Fatal(err)
	}
	rawAudits, _ := json.Marshal(audits)
	if strings.Contains(string(rawAudits), created.RawToken) {
		t.Fatal("raw enrollment token leaked into audit log")
	}

	// Bootstrap returns server-assigned UUID without consuming grant.
	boot, err := svc.Bootstrap(context.Background(), created.RawToken, "198.51.100.10", now.Add(time.Minute))
	if err != nil || boot.NodeUUID != created.Grant.NodeUUID {
		t.Fatalf("Bootstrap failed: %+v (%v)", boot, err)
	}

	// Wrong token, expired grant, revoked grant all return uniform ErrEnrollmentRejected.
	_, fakeCSR, _ := pki.GenerateNodeCSR(created.Grant.NodeUUID, pki.DefaultTrustDomain)
	if _, err := svc.Redeem(context.Background(), RedeemRequest{
		Token:     TokenPrefix + base64.RawURLEncoding.EncodeToString(make([]byte, 32)),
		RequestID: "req-wrong-001",
		CSRPEM:    string(fakeCSR),
		Now:       now.Add(time.Minute),
	}); !errors.Is(err, ErrEnrollmentRejected) {
		t.Fatalf("expected uniform ErrEnrollmentRejected on wrong token, got %v", err)
	}

	// Expired grant rejected.
	if _, err := svc.Redeem(context.Background(), RedeemRequest{
		Token:     created.RawToken,
		RequestID: "req-exp-001",
		CSRPEM:    string(fakeCSR),
		Now:       now.Add(20 * time.Minute),
	}); !errors.Is(err, ErrEnrollmentRejected) {
		t.Fatalf("expected uniform ErrEnrollmentRejected on expired token, got %v", err)
	}

	// Revoked grant rejected.
	revGrant, _ := svc.CreateGrant(context.Background(), CreateGrantRequest{NodeName: "rev-node", Now: now})
	if err := svc.RevokeGrant(context.Background(), revGrant.Grant.GrantID, "owner-1", "cancelled", "", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Redeem(context.Background(), RedeemRequest{
		Token:     revGrant.RawToken,
		RequestID: "req-rev-001",
		CSRPEM:    string(fakeCSR),
		Now:       now.Add(2 * time.Minute),
	}); !errors.Is(err, ErrEnrollmentRejected) {
		t.Fatalf("expected uniform ErrEnrollmentRejected on revoked token, got %v", err)
	}

	// Normal redeem succeeds and resulting cert passes PKI verification!
	okGrant, err := svc.CreateGrant(context.Background(), CreateGrantRequest{NodeName: "sg-core-01", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	_, okCSR, _ := pki.GenerateNodeCSR(okGrant.Grant.NodeUUID, pki.DefaultTrustDomain)
	res, err := svc.Redeem(context.Background(), RedeemRequest{
		Token:     okGrant.RawToken,
		RequestID: "req-ok-0001",
		CSRPEM:    string(okCSR),
		SourceIP:  "203.0.113.5",
		Now:       now.Add(2 * time.Minute),
	})
	if err != nil {
		t.Fatalf("Redeem failed: %v", err)
	}
	if _, err := pkiSvc.VerifyRegisteredClientCertificate(context.Background(), []byte(res.ChainPEM), now.Add(3*time.Minute)); err != nil {
		t.Fatalf("enrolled certificate failed PKI verification: %v", err)
	}

	// Consumed token replay must fail with uniform ErrEnrollmentRejected.
	if _, err := svc.Redeem(context.Background(), RedeemRequest{
		Token:     okGrant.RawToken,
		RequestID: "req-ok-0002",
		CSRPEM:    string(okCSR),
		Now:       now.Add(3 * time.Minute),
	}); !errors.Is(err, ErrEnrollmentRejected) {
		t.Fatalf("expected consumed token replay rejected, got %v", err)
	}

	// Ensure raw token still never appears in any audit record after failures.
	auditsAfter, _ := svc.ListAudits(context.Background(), 100)
	rawAuditsAfter, _ := json.Marshal(auditsAfter)
	if strings.Contains(string(rawAuditsAfter), okGrant.RawToken) || strings.Contains(string(rawAuditsAfter), revGrant.RawToken) {
		t.Fatal("raw enrollment token leaked into audit logs")
	}
}

func TestConcurrentGrantRedemptionAndCSRSpoofingAndDBFailure(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	db, _, svc := setupTestEnrollment(t, now)

	// 1. Concurrent 16-goroutine redemption of the SAME grant with distinct keys:
	//    ONLY ONE goroutine may succeed and bind its key!
	concGrant, err := svc.CreateGrant(context.Background(), CreateGrantRequest{NodeName: "race-node", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	const workers = 16
	var wg sync.WaitGroup
	results := make([]*EnrollmentResult, workers)
	errs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, csr, _ := pki.GenerateNodeCSR(concGrant.Grant.NodeUUID, pki.DefaultTrustDomain)
			results[idx], errs[idx] = svc.Redeem(context.Background(), RedeemRequest{
				Token:     concGrant.RawToken,
				RequestID: fmt.Sprintf("req-conc-%02d", idx),
				CSRPEM:    string(csr),
				Now:       now.Add(time.Minute),
			})
		}(i)
	}
	wg.Wait()

	successes := 0
	for i := 0; i < workers; i++ {
		if errs[i] == nil && results[i] != nil {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("expected exactly 1 concurrent winner for single-use grant, got %d", successes)
	}

	// 2. Cross-node SAN spoofing CSR rejected without consuming grant!
	spoofGrant, _ := svc.CreateGrant(context.Background(), CreateGrantRequest{NodeName: "spoof-target", Now: now})
	_, spoofCSR, _ := pki.GenerateNodeCSR("other-victim-uuid", pki.DefaultTrustDomain)
	if _, err := svc.Redeem(context.Background(), RedeemRequest{
		Token:     spoofGrant.RawToken,
		RequestID: "req-spoof-01",
		CSRPEM:    string(spoofCSR),
		Now:       now.Add(time.Minute),
	}); !errors.Is(err, ErrEnrollmentRejected) {
		t.Fatalf("expected cross-node SAN spoofing CSR rejected, got %v", err)
	}
	// Grant must remain unconsumed if CSR failed!
	var checkGrant EnrollmentGrant
	if err := db.Where("grant_id = ?", spoofGrant.Grant.GrantID).First(&checkGrant).Error; err != nil {
		t.Fatal(err)
	}
	if checkGrant.Status != GrantStatusPending {
		t.Fatalf("failed CSR must not consume grant, got status=%s", checkGrant.Status)
	}

	// 3. DB transaction failure rolls back BOTH certificate registration and grant consumption!
	dbFailGrant, _ := svc.CreateGrant(context.Background(), CreateGrantRequest{NodeName: "dbfail-node", Now: now})
	_, validCSR, _ := pki.GenerateNodeCSR(dbFailGrant.Grant.NodeUUID, pki.DefaultTrustDomain)
	if err := db.Migrator().DropTable(&EnrollmentAuditEvent{}); err != nil {
		t.Fatal(err)
	}
	if leaked, err := svc.Redeem(context.Background(), RedeemRequest{
		Token:     dbFailGrant.RawToken,
		RequestID: "req-dbfail-01",
		CSRPEM:    string(validCSR),
		Now:       now.Add(time.Minute),
	}); err == nil || leaked != nil {
		t.Fatalf("expected DB failure to abort redeem and return nil cert, got %+v (%v)", leaked, err)
	}
	var certCnt int64
	db.Model(&pki.NodeCertificate{}).Where("node_uuid = ?", dbFailGrant.Grant.NodeUUID).Count(&certCnt)
	if certCnt != 0 {
		t.Fatalf("expected 0 registered certs after DB rollback, got %d", certCnt)
	}
	var gAfterFail EnrollmentGrant
	db.Where("grant_id = ?", dbFailGrant.Grant.GrantID).First(&gAfterFail)
	if gAfterFail.Status != GrantStatusPending {
		t.Fatalf("expected grant rolled back to pending on DB failure, got %s", gAfterFail.Status)
	}
}

func TestLostResponseRecoveryChallengeReplayAndKeySwapDefense(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	_, pkiSvc, svc := setupTestEnrollment(t, now)

	grant, err := svc.CreateGrant(context.Background(), CreateGrantRequest{NodeName: "recover-node", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	keyPEM, csrPEM, err := pki.GenerateNodeCSR(grant.Grant.NodeUUID, pki.DefaultTrustDomain)
	if err != nil {
		t.Fatal(err)
	}
	priv, _ := pki.ParseEd25519PrivateKeyPEM(keyPEM)

	origRes, err := svc.Redeem(context.Background(), RedeemRequest{
		Token:     grant.RawToken,
		RequestID: "req-rec-0001",
		CSRPEM:    string(csrPEM),
		Now:       now.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("initial Redeem failed: %v", err)
	}

	// 1. Valid lost-response recovery returns the EXACT SAME certificate serial!
	ch, err := svc.IssueRecoveryChallenge(context.Background(), RecoverChallengeRequest{
		Token:     grant.RawToken,
		RequestID: "req-rec-0001",
		CSRPEM:    string(csrPEM),
		Now:       now.Add(2 * time.Minute),
	})
	if err != nil {
		t.Fatalf("IssueRecoveryChallenge failed: %v", err)
	}
	sig := ed25519.Sign(priv, RecoverySignPayload(ch.ChallengeID, grant.Grant.GrantID, "req-rec-0001", ch.Nonce))
	recovered, err := svc.CompleteRecovery(context.Background(), RecoverCompleteRequest{
		Token:       grant.RawToken,
		ChallengeID: ch.ChallengeID,
		RequestID:   "req-rec-0001",
		CSRPEM:      string(csrPEM),
		Signature:   base64.StdEncoding.EncodeToString(sig),
		Now:         now.Add(2*time.Minute + 5*time.Second),
	})
	if err != nil {
		t.Fatalf("CompleteRecovery failed: %v", err)
	}
	if recovered.SerialNumber != origRes.SerialNumber || recovered.CertificatePEM != origRes.CertificatePEM {
		t.Fatal("recovery must return exact original certificate, never mint a new one")
	}

	// 2. Replaying the same recovery challenge MUST fail!
	if _, err := svc.CompleteRecovery(context.Background(), RecoverCompleteRequest{
		Token:       grant.RawToken,
		ChallengeID: ch.ChallengeID,
		RequestID:   "req-rec-0001",
		CSRPEM:      string(csrPEM),
		Signature:   base64.StdEncoding.EncodeToString(sig),
		Now:         now.Add(2*time.Minute + 6*time.Second),
	}); !errors.Is(err, ErrRecoveryRejected) {
		t.Fatalf("expected replayed recovery challenge rejected, got %v", err)
	}

	// 3. Swapping CSR / public key during recovery MUST fail!
	_, attackerCSR, _ := pki.GenerateNodeCSR(grant.Grant.NodeUUID, pki.DefaultTrustDomain)
	if _, err := svc.IssueRecoveryChallenge(context.Background(), RecoverChallengeRequest{
		Token:     grant.RawToken,
		RequestID: "req-rec-0001",
		CSRPEM:    string(attackerCSR),
		Now:       now.Add(3 * time.Minute),
	}); !errors.Is(err, ErrRecoveryRejected) {
		t.Fatalf("expected CSR/key swap on recovery rejected, got %v", err)
	}

	// 4. Recovery past RecoveryDeadline MUST fail!
	if _, err := svc.IssueRecoveryChallenge(context.Background(), RecoverChallengeRequest{
		Token:     grant.RawToken,
		RequestID: "req-rec-0001",
		CSRPEM:    string(csrPEM),
		Now:       now.Add(10 * time.Minute),
	}); !errors.Is(err, ErrRecoveryRejected) {
		t.Fatalf("expected expired recovery window rejected, got %v", err)
	}

	// 5. Revoked node identity blocks recovery even within RecoveryDeadline!
	grant2, _ := svc.CreateGrant(context.Background(), CreateGrantRequest{NodeName: "rev-rec-node", Now: now})
	key2PEM, csr2PEM, _ := pki.GenerateNodeCSR(grant2.Grant.NodeUUID, pki.DefaultTrustDomain)
	priv2, _ := pki.ParseEd25519PrivateKeyPEM(key2PEM)
	if _, err := svc.Redeem(context.Background(), RedeemRequest{
		Token:     grant2.RawToken,
		RequestID: "req-rec-0002",
		CSRPEM:    string(csr2PEM),
		Now:       now.Add(time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	ch2, _ := svc.IssueRecoveryChallenge(context.Background(), RecoverChallengeRequest{
		Token:     grant2.RawToken,
		RequestID: "req-rec-0002",
		CSRPEM:    string(csr2PEM),
		Now:       now.Add(2 * time.Minute),
	})
	if err := pkiSvc.RevokeNodeIdentity(context.Background(), grant2.Grant.NodeUUID, "admin", "revoked_mid_recovery", "", now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	sig2 := ed25519.Sign(priv2, RecoverySignPayload(ch2.ChallengeID, grant2.Grant.GrantID, "req-rec-0002", ch2.Nonce))
	if _, err := svc.CompleteRecovery(context.Background(), RecoverCompleteRequest{
		Token:       grant2.RawToken,
		ChallengeID: ch2.ChallengeID,
		RequestID:   "req-rec-0002",
		CSRPEM:      string(csr2PEM),
		Signature:   base64.StdEncoding.EncodeToString(sig2),
		Now:         now.Add(2*time.Minute + 5*time.Second),
	}); !errors.Is(err, ErrRecoveryRejected) {
		t.Fatalf("expected revoked identity blocked during recovery, got %v", err)
	}

	// 6. Disabled PKI keeps Enrollment cleanly disabled.
	disabledPKI, _ := pki.NewService(pkiSvc.DB(), nil)
	disabledEnroll, _ := NewService(pkiSvc.DB(), disabledPKI, nil)
	if disabledEnroll.Enabled() {
		t.Fatal("expected enrollment disabled when PKI is disabled")
	}
	if _, err := disabledEnroll.CreateGrant(context.Background(), CreateGrantRequest{NodeName: "x"}); !errors.Is(err, pki.ErrDisabled) {
		t.Fatalf("expected ErrDisabled, got %v", err)
	}
	_ = pem.Block{}
	_ = x509.CertificateRequest{}
	_ = pkix.Name{}
}

func TestEnrollmentRejectedAuditRetentionPreservesLifecycle(t *testing.T) {
	now := time.Now().UTC()
	db, _, svc := setupTestEnrollment(t, now)
	rows := make([]EnrollmentAuditEvent, 10010)
	for i := range rows {
		rows[i] = EnrollmentAuditEvent{AuditRef: fmt.Sprintf("rejected-%d", i), EventType: "enrollment.bootstrap", Outcome: "rejected", CreatedAt: now.Add(-time.Hour)}
	}
	if err := db.CreateInBatches(rows, 100).Error; err != nil {
		t.Fatal(err)
	}
	keep := EnrollmentAuditEvent{AuditRef: "successful-lifecycle", EventType: "enrollment.redeem", Outcome: "ok", CreatedAt: now.Add(-365 * 24 * time.Hour)}
	if err := db.Create(&keep).Error; err != nil {
		t.Fatal(err)
	}
	svc.recordAudit(context.Background(), "", "", "agent", "enrollment.bootstrap", "rejected", "invalid token format", "192.0.2.1", now)
	var rejected, successful int64
	db.Model(&EnrollmentAuditEvent{}).Where("outcome = ?", "rejected").Count(&rejected)
	db.Model(&EnrollmentAuditEvent{}).Where("id = ?", keep.ID).Count(&successful)
	if rejected > 10000 || successful != 1 {
		t.Fatalf("retention mismatch rejected=%d lifecycle=%d", rejected, successful)
	}
}

// The fixture deliberately limits SQLite to one connection: recovery must reuse
// its transaction rather than waiting forever for a second connection.
func TestRecoveryUsesOriginalIssuerAndLiveSecurityState(t *testing.T) {
	for _, state := range []string{"overlap", "retired", "issuer-revoked", "node-revoked", "cert-revoked", "der-tampered", "restored-snapshot"} {
		t.Run(state, func(t *testing.T) {
			now := time.Now().UTC().Truncate(time.Second)
			db, pk, svc, root, dir := setupEnrollmentFixture(t, now)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			grant, err := svc.CreateGrant(ctx, CreateGrantRequest{NodeName: "rotation", Now: now})
			if err != nil {
				t.Fatal(err)
			}
			key, csr, err := pki.GenerateNodeCSR(grant.Grant.NodeUUID, pki.DefaultTrustDomain)
			if err != nil {
				t.Fatal(err)
			}
			original, err := svc.Redeem(ctx, RedeemRequest{Token: grant.RawToken, RequestID: "rotation-request-001", CSRPEM: string(csr), Now: now})
			if err != nil {
				t.Fatal(err)
			}
			challenge, err := svc.IssueRecoveryChallenge(ctx, RecoverChallengeRequest{Token: grant.RawToken, RequestID: "rotation-request-001", CSRPEM: string(csr), Now: now.Add(time.Second)})
			if err != nil {
				t.Fatal(err)
			}
			slot, err := pki.InitIssuingSlot(dir, "replacement", "Replacement")
			if err != nil {
				t.Fatal(err)
			}
			caCSR, err := os.ReadFile(slot.CSRPath)
			if err != nil {
				t.Fatal(err)
			}
			signed, err := pki.SignIssuingCA(root.Certificate, root.PrivateKey, caCSR, pki.IssueCAOptions{Now: now})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := pki.ActivateIssuingSlot(dir, "replacement", signed.CertificatePEM, root.CertificatePEM, now.Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			switch state {
			case "retired":
				err = pki.RetireIssuingSlot(dir, "2026-11-v1", "ended", now.Add(2*time.Second))
			case "issuer-revoked":
				err = pki.RevokeIssuingSlot(dir, "2026-11-v1", "compromised", now.Add(2*time.Second))
			case "node-revoked":
				err = pk.RevokeNodeIdentity(ctx, grant.Grant.NodeUUID, "owner", "test", "", now.Add(2*time.Second))
			case "cert-revoked":
				err = pk.RevokeCertificate(ctx, original.SerialNumber, "owner", "test", "", now.Add(2*time.Second))
			case "der-tampered":
				err = db.Model(&pki.NodeCertificate{}).Where("serial_number = ?", original.SerialNumber).Update("cert_fingerprint", "sha256:tampered").Error
			case "restored-snapshot":
				snapshot := filepath.Join(t.TempDir(), "snapshot.db")
				if err = db.Exec("VACUUM INTO ?", snapshot).Error; err != nil {
					t.Fatal(err)
				}
				if err = pk.RevokeCertificate(ctx, original.SerialNumber, "owner", "after-backup", "", now.Add(2*time.Second)); err != nil {
					t.Fatal(err)
				}
				restored, e := gorm.Open(sqlite.Open(snapshot), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
				if e != nil {
					t.Fatal(e)
				}
				sql, e := restored.DB()
				if e != nil {
					t.Fatal(e)
				}
				sql.SetMaxOpenConns(1)
				defer sql.Close()
				restoredPK, e := pki.NewService(restored, pk.Authority())
				if e != nil {
					t.Fatal(e)
				}
				svc, e = NewService(restored, restoredPK, func() (string, string, bool) { return "ed25519:testHubKey", "0123456789abcdef", true })
				if e != nil {
					t.Fatal(e)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			priv, err := pki.ParseEd25519PrivateKeyPEM(key)
			if err != nil {
				t.Fatal(err)
			}
			signature := ed25519.Sign(priv, RecoverySignPayload(challenge.ChallengeID, grant.Grant.GrantID, "rotation-request-001", challenge.Nonce))
			recovered, err := svc.CompleteRecovery(ctx, RecoverCompleteRequest{Token: grant.RawToken, ChallengeID: challenge.ChallengeID, RequestID: "rotation-request-001", CSRPEM: string(csr), Signature: base64.StdEncoding.EncodeToString(signature), Now: now.Add(3 * time.Second)})
			if state != "overlap" {
				if !errors.Is(err, ErrRecoveryRejected) || recovered != nil {
					t.Fatalf("unsafe recovery accepted: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if recovered.ChainPEM != original.ChainPEM || recovered.SerialNumber != original.SerialNumber {
				t.Fatal("recovery changed original certificate chain")
			}
			if _, err := pk.VerifyRegisteredClientCertificate(ctx, []byte(recovered.ChainPEM), now.Add(3*time.Second)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestEnrollmentRequiresManagedGeneration(t *testing.T) {
	now := time.Now().UTC()
	db, _, _, _, dir := setupEnrollmentFixture(t, now)
	cfg, err := pki.ResolvePKIDirConfig(dir, pki.DefaultTrustDomain)
	if err != nil {
		t.Fatal(err)
	}
	cfg.PKIDir = ""
	cfg.Generation = ""
	cfg.RevocationLedgerPath = ""
	authority, err := pki.LoadIssuingAuthority(cfg, now)
	if err != nil {
		t.Fatal(err)
	}
	pk, err := pki.NewService(db, authority)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(db, pk, nil)
	if err != nil {
		t.Fatal(err)
	}
	if svc.Enabled() {
		t.Fatal("static unmanaged PKI enabled online enrollment")
	}
	if _, err := svc.CreateGrant(context.Background(), CreateGrantRequest{NodeName: "unsafe", Now: now}); !errors.Is(err, pki.ErrDisabled) {
		t.Fatal("unmanaged issuance was not disabled")
	}
}
