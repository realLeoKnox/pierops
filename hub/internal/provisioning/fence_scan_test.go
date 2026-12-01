package provisioning

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"hash"
	"reflect"
	"testing"
	"time"

	"github.com/komari-monitor/komari/database/models"
	"gorm.io/gorm"
)

// The previous ORM encoder is retained only as an independent compatibility
// oracle. The production digest/domain/order and every external check persist.
func legacyFenceRows[T any](db *gorm.DB, h hash.Hash, label string) error {
	h.Write([]byte(label + "\x00"))
	rows, e := db.Model(new(T)).Rows()
	if e != nil {
		return e
	}
	defer rows.Close()
	enc := json.NewEncoder(h)
	for rows.Next() {
		var item T
		if e = db.ScanRows(rows, &item); e != nil {
			return e
		}
		if e = enc.Encode(item); e != nil {
			return e
		}
	}
	return rows.Err()
}
func legacyFenceDigest(db *gorm.DB) (string, error) {
	h := sha256.New()
	h.Write([]byte("pierops-config-state-v1\x00"))
	for _, step := range []func() error{
		func() error { return legacyFenceRows[configHead](db.Order("node_uuid"), h, "heads") },
		func() error { return legacyFenceRows[configRevision](db.Order("node_uuid, revision"), h, "revisions") },
		func() error { return legacyFenceRows[configReceipt](db.Order("node_uuid, revision"), h, "receipts") },
		func() error {
			return legacyFenceRows[models.OperationAudit](db.Where("action IN ?", []string{"config.publish", "config.ack", "config.active", "config.trust"}).Order("id"), h, "audits")
		},
	} {
		if e := step(); e != nil {
			return "", e
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
func TestFenceStreamingDigestMatchesPreviousCanonicalFormat(t *testing.T) {
	s, db, _, _ := storeFixture(t)
	ctx := context.Background()
	for i := uint64(0); i < 4; i++ {
		p, e := s.Publish(ctx, configTestNode, "owner", "scan-compat-"+stringRevision(i), configAt(i))
		if e != nil {
			t.Fatal(e)
		}
		if _, e = s.Acknowledge(ctx, configTestNode, ackSerial, ackFingerprint, publicationAck(p)); e != nil {
			t.Fatal(e)
		}
	}
	if e := db.Create(&models.OperationAudit{Actor: "local-admin", Action: "config.trust", Outcome: "ok", Reason: "policy_updated", Details: "<测试> & \"quoted\" \\n", Time: time.Date(2026, 12, 1, 1, 2, 3, 12345, time.FixedZone("test", 8*3600))}).Error; e != nil {
		t.Fatal(e)
	}
	want, e := legacyFenceDigest(db)
	if e != nil {
		t.Fatal(e)
	}
	got, e := fenceDigest(db)
	if e != nil || got != want {
		t.Fatal("canonical fence changed", got, want, e)
	}
	// Every call still reads persistent rows; no memoized result can hide edits.
	db.Model(&models.OperationAudit{}).Where("action = ?", "config.trust").Update("details", "changed")
	changed, e := fenceDigest(db)
	if e != nil || changed == got {
		t.Fatal("persistent edit hidden", e)
	}
}

func TestFenceScannerCoversEveryOwnedField(t *testing.T) {
	for _, value := range []any{&configHead{}, &configRevision{}, &configReceipt{}, &models.OperationAudit{}} {
		columns, dest := fenceScanDest(value)
		if len(columns) != reflect.TypeOf(value).Elem().NumField() || len(dest) != len(columns) {
			t.Fatal("update explicit fence scanner when owned schema changes", reflect.TypeOf(value))
		}
	}
}
