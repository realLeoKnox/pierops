package pki

import (
	"context"
	"testing"
	"time"
)

func TestIssuedMetadataMatchesX509SecondPrecision(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second).Add(123456789 * time.Nanosecond)
	_, _, _, svc := setupTestPKI(t, now)
	_, csr, err := GenerateNodeCSR("real-clock-node", DefaultTrustDomain)
	if err != nil {
		t.Fatal(err)
	}
	issued, err := svc.IssueAndRegister(context.Background(), IssueAndRegisterRequest{NodeUUID: "real-clock-node", CSRPEM: csr, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := ParseSingleCertificatePEM(issued.CertificatePEM)
	if err != nil {
		t.Fatal(err)
	}
	if !issued.NotBefore.Equal(leaf.NotBefore) || !issued.NotAfter.Equal(leaf.NotAfter) {
		t.Error("issued metadata differs from actual DER certificate timestamps")
	}
	if _, err = svc.VerifyRegisteredClientCertificate(context.Background(), issued.ChainPEM, now.Add(time.Second)); err != nil {
		t.Errorf("real clock issued certificate cannot authenticate: %v", err)
	}
}

func TestLegacyTimestampPrecisionMigrationKeepsDERAndRejectsTamper(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	_, _, authority, svc := setupTestPKI(t, now)
	_, csr, err := GenerateNodeCSR("legacy-clock", DefaultTrustDomain)
	if err != nil {
		t.Fatal(err)
	}
	issued, err := svc.IssueAndRegister(context.Background(), IssueAndRegisterRequest{NodeUUID: "legacy-clock", CSRPEM: csr, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	for _, tamper := range []bool{true, false} {
		fp := issued.CertFingerprint
		if tamper {
			fp = "sha256:tampered"
		}
		if err := svc.db.Model(&NodeCertificate{}).Where("serial_number = ?", issued.SerialNumber).Updates(map[string]any{"not_before": issued.NotBefore.Add(123 * time.Nanosecond), "not_after": issued.NotAfter.Add(123 * time.Nanosecond), "cert_fingerprint": fp}).Error; err != nil {
			t.Fatal(err)
		}
		reopened, err := NewService(svc.db, authority)
		if err != nil {
			t.Fatal(err)
		}
		var rec NodeCertificate
		if err := svc.db.Where("serial_number = ?", issued.SerialNumber).First(&rec).Error; err != nil {
			t.Fatal(err)
		}
		if rec.CertificatePEM != string(issued.CertificatePEM) {
			t.Fatal("migration replaced certificate DER")
		}
		if tamper {
			if rec.NotBefore.Nanosecond() == 0 {
				t.Fatal("tampered record was repaired")
			}
			continue
		}
		if _, err := reopened.VerifyRegisteredClientCertificate(context.Background(), issued.ChainPEM, now); err != nil {
			t.Fatal(err)
		}
	}
}
