package provisioning

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/komari-monitor/komari/database/models"
	v2 "github.com/komari-monitor/komari/protocol/v2"
)

var ackSerial = strings.Repeat("1", 32)
var ackFingerprint = "sha256:" + strings.Repeat("a", 64)

func publicationAck(p Publication) v2.ConfigAck {
	return v2.ConfigAck{Version: 1, Mode: v2.ConfigCandidateAccepted, Revision: p.Revision, Digest: p.Digest}
}

func TestCandidateReceiptMonotonicIdempotentAndReopen(t *testing.T) {
	s, db, path, now := storeFixture(t)
	ctx := context.Background()
	p1, err := s.Publish(ctx, configTestNode, "owner-test", "receipt-pub-one", configAt(0))
	if err != nil {
		t.Fatal(err)
	}
	status, err := s.Receipt(ctx, configTestNode)
	if err != nil || status.PublishedRevision != 1 || status.Receipt != nil {
		t.Fatal(status, err)
	}
	first, err := s.Acknowledge(ctx, configTestNode, ackSerial, ackFingerprint, publicationAck(p1))
	if err != nil {
		t.Fatal(err)
	}
	if first.ValidateFor(configTestNode, publicationAck(p1)) != nil {
		t.Fatal(first)
	}
	*now = now.Add(time.Second)
	repeated, err := s.Acknowledge(ctx, configTestNode, strings.Repeat("2", 32), "sha256:"+strings.Repeat("b", 64), publicationAck(p1))
	if err != nil || first != repeated {
		t.Fatal("retry changed original receipt after cert rotation", repeated, err)
	}
	p2, err := s.Publish(ctx, configTestNode, "owner-test", "receipt-pub-two", configAt(1))
	if err != nil {
		t.Fatal(err)
	}
	status, err = s.Receipt(ctx, configTestNode)
	if err != nil || status.PublishedRevision != 2 || status.Receipt.Revision != 1 {
		t.Fatal("publication confused with acknowledgement", status, err)
	}
	second, err := s.Acknowledge(ctx, configTestNode, ackSerial, ackFingerprint, publicationAck(p2))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Acknowledge(ctx, configTestNode, ackSerial, ackFingerprint, publicationAck(p1)); !errors.Is(err, ErrAckConflict) {
		t.Fatal("receipt downgrade accepted", err)
	}
	reopened, err := NewStore(openConfigDB(t, path), s.signer, s.clock)
	if err != nil {
		t.Fatal(err)
	}
	got, err := reopened.Receipt(ctx, configTestNode)
	if err != nil || *got.Receipt != second {
		t.Fatal(got, err)
	}
	var count int64
	if err := db.Model(&models.OperationAudit{}).Where("action = ?", "config.ack").Count(&count).Error; err != nil || count != 2 {
		t.Fatal("retry duplicated audits", count, err)
	}
	// Expiration does not transform the receipt into application permission and
	// must not hide historical status from an authorized owner.
	*now = time.Unix(1200, 0)
	if _, err := s.Receipt(ctx, configTestNode); err != nil {
		t.Fatal("expired status disappeared", err)
	}
	if r, err := s.Acknowledge(ctx, configTestNode, ackSerial, ackFingerprint, publicationAck(p2)); err != nil || r != second {
		t.Fatal("expired duplicate not idempotent", err)
	}
}

func TestCandidateAckBindingAndIntegrity(t *testing.T) {
	s, db, _, _ := storeFixture(t)
	ctx := context.Background()
	p, err := s.Publish(ctx, configTestNode, "owner-test", "receipt-bind-one", configAt(0))
	if err != nil {
		t.Fatal(err)
	}
	ack := publicationAck(p)
	for _, bad := range []v2.ConfigAck{
		{Version: 1, Mode: "applied", Revision: 1, Digest: p.Digest},
		{Version: 1, Mode: ack.Mode, Revision: 2, Digest: p.Digest},
		{Version: 1, Mode: ack.Mode, Revision: 1, Digest: strings.Repeat("c", 64)},
	} {
		if result, err := s.Acknowledge(ctx, configTestNode, ackSerial, ackFingerprint, bad); err == nil || result.AuditID != 0 {
			t.Fatal("false claim recorded", result, err)
		}
	}
	if _, err := s.Acknowledge(ctx, "22222222-2222-4222-8222-222222222222", ackSerial, ackFingerprint, ack); !errors.Is(err, ErrNoConfiguration) {
		t.Fatal("cross-node ack", err)
	}
	if _, err := s.Acknowledge(ctx, configTestNode, "invalid", ackFingerprint, ack); !errors.Is(err, ErrInvalidPublish) {
		t.Fatal("unbound cert accepted", err)
	}
	for _, fingerprint := range []string{strings.Repeat("a", 64), "sha256:" + strings.Repeat("A", 64), "sha512:" + strings.Repeat("a", 64), "sha256:short"} {
		if _, err := s.Acknowledge(ctx, configTestNode, ackSerial, fingerprint, ack); !errors.Is(err, ErrInvalidPublish) {
			t.Fatal("noncanonical PKI certificate fingerprint accepted", err)
		}
	}
	receipt, err := s.Acknowledge(ctx, configTestNode, ackSerial, ackFingerprint, ack)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&models.OperationAudit{}).Where("id = ?", receipt.AuditID).Update("details", "tampered").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := s.Receipt(ctx, configTestNode); !errors.Is(err, ErrStoreIntegrity) {
		t.Fatal("bad receipt audit ignored", err)
	}
	if _, err := s.Acknowledge(ctx, configTestNode, ackSerial, ackFingerprint, ack); !errors.Is(err, ErrStoreIntegrity) {
		t.Fatal("bad receipt retried successfully", err)
	}
}

func TestCandidateAckAtomicFailures(t *testing.T) {
	for _, failure := range []string{"audit", "receipt", "head", "commit"} {
		t.Run(failure, func(t *testing.T) {
			s, db, _, _ := storeFixture(t)
			ctx := context.Background()
			p, err := s.Publish(ctx, configTestNode, "owner-test", "receipt-fail-one", configAt(0))
			if err != nil {
				t.Fatal(err)
			}
			var trigger string
			switch failure {
			case "audit":
				trigger = "CREATE TRIGGER reject_ack BEFORE INSERT ON operation_audits WHEN NEW.action = 'config.ack' BEGIN SELECT RAISE(ABORT, 'injected'); END"
			case "receipt":
				trigger = "CREATE TRIGGER reject_ack BEFORE INSERT ON provisioning_config_receipts BEGIN SELECT RAISE(ABORT, 'injected'); END"
			case "head":
				trigger = "CREATE TRIGGER reject_ack BEFORE UPDATE OF receipt_revision ON provisioning_config_heads BEGIN SELECT RAISE(ABORT, 'injected'); END"
			case "commit":
				for _, sql := range []string{"CREATE TABLE ack_parent (id INTEGER PRIMARY KEY)", "CREATE TABLE ack_child (id INTEGER REFERENCES ack_parent(id) DEFERRABLE INITIALLY DEFERRED)"} {
					if err := db.Exec(sql).Error; err != nil {
						t.Fatal(err)
					}
				}
				trigger = "CREATE TRIGGER reject_ack AFTER INSERT ON provisioning_config_receipts BEGIN INSERT INTO ack_child VALUES (1); END"
			}
			if err := db.Exec(trigger).Error; err != nil {
				t.Fatal(err)
			}
			if receipt, err := s.Acknowledge(ctx, configTestNode, ackSerial, ackFingerprint, publicationAck(p)); err == nil || receipt != (v2.ConfigReceipt{}) {
				t.Fatal("failed commit exposed receipt", receipt, err)
			}
			var count int64
			if err := db.Model(&configReceipt{}).Count(&count).Error; err != nil || count != 0 {
				t.Fatal("partial receipt", count, err)
			}
			if err := db.Model(&models.OperationAudit{}).Where("action = ?", "config.ack").Count(&count).Error; err != nil || count != 0 {
				t.Fatal("orphan ack audit", count, err)
			}
		})
	}
}

func TestCandidateAckIndependentConnectionsRetryOnce(t *testing.T) {
	s, db, path, _ := storeFixture(t)
	ctx := context.Background()
	publication, err := s.Publish(ctx, configTestNode, "owner-test", "receipt-race-one", configAt(0))
	if err != nil {
		t.Fatal(err)
	}
	other, err := NewStore(openConfigDB(t, path), s.signer, s.clock)
	if err != nil {
		t.Fatal(err)
	}
	type response struct {
		receipt v2.ConfigReceipt
		err     error
	}
	start := make(chan struct{})
	results := make(chan response, 2)
	for _, service := range []*Store{s, other} {
		go func(service *Store) {
			<-start
			r, e := service.Acknowledge(ctx, configTestNode, ackSerial, ackFingerprint, publicationAck(publication))
			results <- response{r, e}
		}(service)
	}
	close(start)
	a, b := <-results, <-results
	if a.err != nil || b.err != nil || a.receipt != b.receipt {
		t.Fatal(a, b)
	}
	var count int64
	if err := db.Model(&models.OperationAudit{}).Where("action = ?", "config.ack").Count(&count).Error; err != nil || count != 1 {
		t.Fatal("concurrent retries duplicated receipt", count, err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.Acknowledge(cancelled, configTestNode, ackSerial, ackFingerprint, publicationAck(publication)); err == nil {
		t.Fatal("cancelled ack succeeded")
	}
}

func TestCandidateReceiptHeadDetectsDeletionAndRewind(t *testing.T) {
	for _, damage := range []string{"receipt", "head"} {
		t.Run(damage, func(t *testing.T) {
			s, db, _, _ := storeFixture(t)
			ctx := context.Background()
			publication, err := s.Publish(ctx, configTestNode, "owner-test", "receipt-damage", configAt(0))
			if err != nil {
				t.Fatal(err)
			}
			ack := publicationAck(publication)
			if _, err := s.Acknowledge(ctx, configTestNode, ackSerial, ackFingerprint, ack); err != nil {
				t.Fatal(err)
			}
			if damage == "receipt" {
				if err := db.Where("node_uuid = ?", configTestNode).Delete(&configReceipt{}).Error; err != nil {
					t.Fatal(err)
				}
			} else {
				if err := db.Model(&configHead{}).Where("node_uuid = ?", configTestNode).Update("receipt_revision", 0).Error; err != nil {
					t.Fatal(err)
				}
			}
			if _, err := s.Receipt(ctx, configTestNode); !errors.Is(err, ErrStoreIntegrity) {
				t.Fatal("partial receipt rollback ignored", err)
			}
			if _, err := s.Acknowledge(ctx, configTestNode, ackSerial, ackFingerprint, ack); !errors.Is(err, ErrStoreIntegrity) {
				t.Fatal("partial rollback reset ack", err)
			}
		})
	}
}
