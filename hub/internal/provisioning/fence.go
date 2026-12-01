package provisioning

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/komari-monitor/komari/database/models"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	"gorm.io/gorm"
)

var ErrFenceIntegrity = errors.New("configuration external fence unavailable or inconsistent")
var ErrFenceRequired = errors.New("configuration store requires its external fence")

// FenceOptions must come from protected deployment state. The directory must
// be outside the database directory and excluded from database restore sets.
// Local files cannot detect a coordinated restore of both independent states.
type FenceOptions struct{ Directory, InstanceID string }
type fencePoint struct {
	Sequence uint64 `json:"sequence"`
	Digest   string `json:"digest"`
}
type fenceLedger struct {
	Version    int         `json:"version"`
	InstanceID string      `json:"instance_id"`
	KeyID      string      `json:"key_id"`
	Committed  fencePoint  `json:"committed"`
	Pending    *fencePoint `json:"pending"`
}
type fenceMarker struct {
	ID         uint   `gorm:"primaryKey;autoIncrement:false"`
	InstanceID string `gorm:"not null"`
	KeyID      string `gorm:"not null"`
	Sequence   uint64 `gorm:"not null"`
	Digest     string `gorm:"not null"`
}

func (fenceMarker) TableName() string { return "provisioning_config_fences" }

type storeFence struct {
	mu             sync.Mutex
	disk           *fenceDisk
	ledger         fenceLedger
	failed, closed bool
	hook           func(string) error // isolated fault injection, never runtime configured
}

// admit runs inside every original transaction, after write acquisition for
// mutations. A previously constructed unfenced Store cannot bypass a fence
// that was initialized later. insideFence is private to the coordinator clone.
func (s *Store) admit(tx *gorm.DB) error {
	if s.insideFence {
		return nil
	}
	var tables int64
	if err := tx.Raw("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'provisioning_config_fences'").Scan(&tables).Error; err != nil {
		return err
	}
	if tables == 0 {
		return nil
	}
	var count int64
	if err := tx.Model(&fenceMarker{}).Count(&count).Error; err != nil {
		return err
	}
	if count != 0 {
		return ErrFenceRequired
	}
	return nil
}

// Explicit columns keep streaming canonical hashing independent of SQL column
// layout. Destinations are allocated once per scan, rather than rebuilding a
// GORM statement/reflection plan for each historical row. No result is cached.
func fenceScanDest(item any) ([]string, []any) {
	switch v := item.(type) {
	case *configHead:
		return []string{"node_uuid", "revision", "receipt_revision"}, []any{&v.NodeUUID, &v.Revision, &v.ReceiptRevision}
	case *configRevision:
		return []string{"node_uuid", "revision", "request_id", "actor", "proposal_digest", "envelope_digest", "envelope", "issued_at", "audit_id"}, []any{&v.NodeUUID, &v.Revision, &v.RequestID, &v.Actor, &v.ProposalDigest, &v.EnvelopeDigest, &v.Envelope, &v.IssuedAt, &v.AuditID}
	case *configReceipt:
		return []string{"node_uuid", "revision", "digest", "serial", "fingerprint", "received_at", "publication_audit_id", "audit_id"}, []any{&v.NodeUUID, &v.Revision, &v.Digest, &v.Serial, &v.Fingerprint, &v.ReceivedAt, &v.PublicationAuditID, &v.AuditID}
	case *models.OperationAudit:
		return []string{"id", "actor", "action", "client_uuid", "outcome", "reason", "details", "time"}, []any{&v.ID, &v.Actor, &v.Action, &v.ClientUUID, &v.Outcome, &v.Reason, &v.Details, &v.Time}
	default:
		return nil, nil
	}
}
func hashFenceRows[T any](query *gorm.DB, h hash.Hash, label string) error {
	h.Write([]byte(label + "\x00"))
	var item T
	columns, dest := fenceScanDest(&item)
	if columns == nil {
		return ErrFenceIntegrity
	}
	rows, err := query.Model(new(T)).Select(columns).Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	encoder := json.NewEncoder(h)
	for rows.Next() {
		if err = rows.Scan(dest...); err != nil {
			return err
		}
		if err = encoder.Encode(item); err != nil {
			return err
		}
	}
	return rows.Err()
}

// Hash all owned history plus the associated config audit namespace, not just
// a mutable head pointer. Other operations/PKI audit traffic is intentionally
// outside this domain. Streaming bounds memory, but cost grows with history.
func fenceDigest(tx *gorm.DB) (string, error) {
	h := sha256.New()
	h.Write([]byte("pierops-config-state-v1\x00"))
	for _, step := range []func() error{
		func() error { return hashFenceRows[configHead](tx.Order("node_uuid"), h, "heads") },
		func() error { return hashFenceRows[configRevision](tx.Order("node_uuid, revision"), h, "revisions") },
		func() error { return hashFenceRows[configReceipt](tx.Order("node_uuid, revision"), h, "receipts") },
		func() error {
			return hashFenceRows[models.OperationAudit](tx.Where("action IN ?", []string{"config.publish", "config.ack", "config.active", "config.trust"}).Order("id"), h, "audits")
		},
	} {
		if err := step(); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func checkFenceDurability(tx *gorm.DB) error {
	var syncMode int
	var journal string
	if tx.Raw("PRAGMA synchronous").Scan(&syncMode).Error != nil || syncMode < 2 {
		return ErrFenceIntegrity
	}
	if tx.Raw("PRAGMA journal_mode").Scan(&journal).Error != nil || strings.ToLower(journal) != "wal" {
		return ErrFenceIntegrity
	}
	return nil
}
func checkFenceLocation(db *gorm.DB, dir string) error {
	var entries []struct {
		Name string
		File string
	}
	if err := db.Raw("PRAGMA database_list").Scan(&entries).Error; err != nil {
		return ErrFenceIntegrity
	}
	file := ""
	for _, entry := range entries {
		if entry.Name == "main" {
			file = entry.File
		} else if entry.Name != "temp" {
			return ErrFenceIntegrity
		}
	}
	if file == "" {
		return ErrFenceIntegrity
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(file))
	if err != nil {
		return ErrFenceIntegrity
	}
	relative, err := filepath.Rel(parent, dir)
	if err != nil || relative == "." || relative != ".." && !strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
		return ErrFenceIntegrity
	}
	return nil
}

func (s *Store) fenceMarker(tx *gorm.DB) (fenceMarker, error) {
	var marker fenceMarker
	var count int64
	if tx.Model(&fenceMarker{}).Count(&count).Error != nil || count != 1 {
		return marker, ErrFenceIntegrity
	}
	if tx.First(&marker, "id = ?", 1).Error != nil {
		return marker, ErrFenceIntegrity
	}
	l := s.fence.ledger
	if marker.InstanceID != l.InstanceID || marker.KeyID != l.KeyID || marker.Sequence > math.MaxInt64 || !lowerHex(marker.Digest, 64) {
		return marker, ErrFenceIntegrity
	}
	digest, err := fenceDigest(tx)
	if err != nil {
		return marker, err
	}
	if digest != marker.Digest {
		return marker, ErrFenceIntegrity
	}
	return marker, nil
}
func (f *storeFence) save(l fenceLedger) error {
	raw, err := json.Marshal(l)
	if err != nil {
		return ErrFenceIntegrity
	}
	if err = f.disk.write("fence.json", raw); err != nil {
		return ErrFenceIntegrity
	}
	f.ledger = l
	return nil
}
func (f *storeFence) reload() error {
	raw, err := f.disk.read("fence.json")
	if err != nil {
		return ErrFenceIntegrity
	}
	cached, _ := json.Marshal(f.ledger)
	if !bytes.Equal(raw, cached) {
		return ErrFenceIntegrity
	}
	return nil
}
func (f *storeFence) step(name string) error {
	if f.hook != nil {
		return f.hook(name)
	}
	return nil
}

// InitializeFencedStore requires empty configuration-owned tables and an empty
// private external directory. It never migrates or adopts existing history.
func InitializeFencedStore(db *gorm.DB, signer *Signer, clock func() time.Time, options FenceOptions) (*Store, error) {
	return openFencedStore(db, signer, clock, options, true)
}
func OpenFencedStore(db *gorm.DB, signer *Signer, clock func() time.Time, options FenceOptions) (*Store, error) {
	return openFencedStore(db, signer, clock, options, false)
}
func openFencedStore(db *gorm.DB, signer *Signer, clock func() time.Time, options FenceOptions, initialize bool) (*Store, error) {
	return openFencedStoreMode(db, signer, clock, options, initialize, false)
}
func openFencedStoreMode(db *gorm.DB, signer *Signer, clock func() time.Time, options FenceOptions, initialize, administrative bool) (*Store, error) {
	if initialize && (signer == nil || signer.trustID() != v2.ConfigSigningKeyID(signer.key.Public().(ed25519.PublicKey))) {
		return nil, v2.ErrConfigTrust
	}
	if options.Directory == "" || !publicationID.MatchString(options.InstanceID) || len(options.InstanceID) < 8 {
		return nil, ErrFenceIntegrity
	}
	s, err := NewStore(db, signer, clock)
	if err != nil {
		return nil, err
	}
	disk, err := openFenceDisk(options.Directory)
	if err != nil {
		return nil, ErrFenceIntegrity
	}
	success := false
	defer func() {
		if !success {
			disk.close()
		}
	}()
	if err = checkFenceLocation(db, disk.path); err != nil {
		return nil, err
	}
	f := &storeFence{disk: disk}
	s.fence = f
	keyID := signer.trustID()
	if initialize {
		directory, e := disk.root.Open(".")
		if e != nil {
			return nil, ErrFenceIntegrity
		}
		entries, e := directory.ReadDir(-1)
		directory.Close()
		if e != nil {
			return nil, ErrFenceIntegrity
		}
		for _, entry := range entries {
			if entry.Name() != ".fence.lock" {
				return nil, ErrFenceIntegrity
			}
		}
		f.ledger = fenceLedger{Version: 1, InstanceID: options.InstanceID, KeyID: keyID}
		err = db.Transaction(func(tx *gorm.DB) error {
			if err := checkFenceDurability(tx); err != nil {
				return err
			}
			marker := fenceMarker{ID: 1, InstanceID: options.InstanceID, KeyID: keyID}
			if err := tx.Create(&marker).Error; err != nil {
				return err
			} // acquire writer lock first
			for _, model := range []any{&configHead{}, &configRevision{}, &configReceipt{}} {
				var count int64
				if tx.Model(model).Count(&count).Error != nil || count != 0 {
					return ErrFenceIntegrity
				}
			}
			var count int64
			if tx.Model(&models.OperationAudit{}).Where("action IN ?", []string{"config.publish", "config.ack", "config.active", "config.trust"}).Count(&count).Error != nil || count != 0 {
				return ErrFenceIntegrity
			}
			digest, err := fenceDigest(tx)
			if err != nil {
				return err
			}
			if err = tx.Model(&fenceMarker{}).Where("id = ?", 1).Update("digest", digest).Error; err != nil {
				return err
			}
			l := f.ledger
			l.Committed = fencePoint{Digest: digest}
			return f.save(l)
		})
	} else {
		raw, e := disk.read("fence.json")
		if e != nil || len(raw) > maxStateBytes {
			return nil, ErrFenceIntegrity
		}
		l, e := decodeFenceLedger(raw, options, keyID)
		if e != nil {
			return nil, e
		}
		f.ledger = l

		err = db.Transaction(func(tx *gorm.DB) error {
			if err := checkFenceDurability(tx); err != nil {
				return err
			}
			if err := tx.Exec("UPDATE provisioning_config_fences SET sequence = sequence WHERE id = 1").Error; err != nil {
				return err
			}
			marker, err := s.fenceMarker(tx)
			if err != nil {
				return err
			}
			point := fencePoint{marker.Sequence, marker.Digest}
			if l.Pending != nil {
				if administrative {
					return ErrFenceIntegrity
				}
				if point != *l.Pending {
					return ErrFenceIntegrity
				} // never abort an ambiguous old DB
				l.Committed = *l.Pending
				l.Pending = nil
				return f.save(l)
			}
			if point != l.Committed {
				return ErrFenceIntegrity
			}
			return nil
		})
	}
	if err != nil {
		return nil, ErrFenceIntegrity
	}
	if err = s.loadTrust(); err != nil {
		return nil, err
	}
	success = true
	return s, nil
}

func (s *Store) CloseFence() {
	if s.fence == nil {
		return
	}
	f := s.fence
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.closed {
		f.closed = true
		f.disk.close()
	}
}

func (s *Store) guard(ctx context.Context, write bool, fn func(*Store) error) error {
	if err := s.checkKeyInventory(); err != nil {
		return err
	}
	if s.fence == nil {
		return fn(s)
	}
	f := s.fence
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed || f.failed {
		return ErrFenceIntegrity
	}
	if err := f.reload(); err != nil {
		f.failed = true
		return err
	}
	intentWritten := false
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := checkFenceDurability(tx); err != nil {
			return err
		}
		if write {
			if err := tx.Exec("UPDATE provisioning_config_fences SET sequence = sequence WHERE id = 1").Error; err != nil {
				return err
			}
		}
		marker, err := s.fenceMarker(tx)
		if err != nil {
			return err
		}
		if f.ledger.Pending != nil || (fencePoint{marker.Sequence, marker.Digest}) != f.ledger.Committed {
			return ErrFenceIntegrity
		}
		clone := &Store{db: tx, signer: s.signer, clock: s.clock, insideFence: true, administrative: s.administrative, inventory: s.inventory, reviewDeadline: s.reviewDeadline}
		if err = fn(clone); err != nil {
			return err
		}
		if !write {
			return nil
		}
		digest, err := fenceDigest(tx)
		if err != nil {
			return err
		}
		if digest == marker.Digest {
			return nil
		} // exact idempotent retry, no new intent
		if marker.Sequence == math.MaxInt64 {
			return ErrFenceIntegrity
		}
		next := fencePoint{marker.Sequence + 1, digest}
		ledger := f.ledger
		ledger.Pending = &next
		intentWritten = true // uncertain IO must also poison the running instance
		if err = f.save(ledger); err != nil {
			return err
		}
		if err = f.step("after_intent"); err != nil {
			return err
		}
		updated := tx.Model(&fenceMarker{}).Where("id = ? AND sequence = ? AND digest = ?", 1, marker.Sequence, marker.Digest).Updates(map[string]any{"sequence": next.Sequence, "digest": next.Digest})
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return ErrFenceIntegrity
		}
		return nil
	})
	if err != nil {
		if intentWritten || errors.Is(err, ErrFenceIntegrity) {
			f.failed = true
		}
		return err
	}
	if intentWritten {
		if err = f.step("after_db_commit"); err != nil {
			f.failed = true
			return ErrFenceIntegrity
		}
		ledger := f.ledger
		ledger.Committed = *ledger.Pending
		ledger.Pending = nil
		if err = f.save(ledger); err != nil {
			f.failed = true
			return err
		}
	}
	return nil
}

func guardedResult[T any](s *Store, ctx context.Context, write bool, fn func(*Store) (T, error)) (T, error) {
	var result T
	err := s.guard(ctx, write, func(store *Store) error { var err error; result, err = fn(store); return err })
	if err != nil {
		var zero T
		return zero, err
	}
	return result, nil
}
func (s *Store) Publish(ctx context.Context, node, actor, requestID string, p v2.ConfigProposal) (Publication, error) {
	if s.administrative {
		return Publication{}, v2.ErrConfigTrust
	}
	return guardedResult(s, ctx, true, func(t *Store) (Publication, error) { return t.publish(ctx, node, actor, requestID, p) })
}
func (s *Store) Current(ctx context.Context, node string) (Publication, error) {
	return guardedResult(s, ctx, false, func(t *Store) (Publication, error) { return t.current(ctx, node) })
}
func (s *Store) Sync(ctx context.Context, node string, base uint64) (v2.ConfigSync, error) {
	return guardedResult(s, ctx, false, func(t *Store) (v2.ConfigSync, error) { return t.sync(ctx, node, base) })
}
func (s *Store) Acknowledge(ctx context.Context, node, serial, fingerprint string, a v2.ConfigAck) (v2.ConfigReceipt, error) {
	return guardedResult(s, ctx, true, func(t *Store) (v2.ConfigReceipt, error) { return t.acknowledge(ctx, node, serial, fingerprint, a) })
}
func (s *Store) Receipt(ctx context.Context, node string) (ReceiptState, error) {
	return guardedResult(s, ctx, false, func(t *Store) (ReceiptState, error) { return t.receipt(ctx, node) })
}
