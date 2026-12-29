package pki

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gorm.io/gorm"
)

func TestIssuanceRejectsBothDirectionsOfRevocationRollback(t *testing.T) {
	for _, state := range []string{"database-behind", "ledger-behind", "ledger-missing"} {
		t.Run(state, func(t *testing.T) {
			now := time.Now().UTC()
			_, dir, _, svc := setupTestPKI(t, now)
			_, csr, err := GenerateNodeCSR("revoked-first", DefaultTrustDomain)
			if err != nil {
				t.Fatal(err)
			}
			issued, err := svc.IssueAndRegister(context.Background(), IssueAndRegisterRequest{NodeUUID: "revoked-first", CSRPEM: csr, Now: now})
			if err != nil {
				t.Fatal(err)
			}
			if err = svc.RevokeCertificate(context.Background(), issued.SerialNumber, "owner", "test", "", now); err != nil {
				t.Fatal(err)
			}
			ledgerPath := filepath.Join(dir, "revocation-ledger.json")
			switch state {
			case "database-behind":
				err = svc.db.Transaction(func(tx *gorm.DB) error { return setDBWatermarkTx(tx, 0, now) })
			case "ledger-behind":
				var ledger *RevocationLedger
				ledger, err = loadRevocationLedger(ledgerPath)
				if err == nil {
					ledger.LastSeq = 0
					err = saveRevocationLedger(ledgerPath, ledger)
				}
			case "ledger-missing":
				err = os.Remove(ledgerPath)
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := svc.CheckRevocationWatermarkTx(svc.db); !errors.Is(err, ErrRevocationIntegrityLost) {
				t.Fatal("watermark check missed inconsistent state", err)
			}
			_, fresh, err := GenerateNodeCSR("new-node", DefaultTrustDomain)
			if err != nil {
				t.Fatal(err)
			}
			result, err := svc.IssueAndRegister(context.Background(), IssueAndRegisterRequest{NodeUUID: "new-node", CSRPEM: fresh, Now: now})
			if !errors.Is(err, ErrRevocationIntegrityLost) || result != nil {
				t.Fatalf("issuance bypassed integrity check: %v", err)
			}
			var count int64
			if err = svc.db.Model(&NodeIdentity{}).Where("node_uuid = ?", "new-node").Count(&count).Error; err != nil || count != 0 {
				t.Fatal("failed issuance persisted identity")
			}
		})
	}
}
