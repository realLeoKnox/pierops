package provisioning

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"math"

	v2 "github.com/komari-monitor/komari/protocol/v2"
	"gorm.io/gorm"
)

func decodeFenceLedger(raw []byte, options FenceOptions, keyID string) (fenceLedger, error) {
	var ledger fenceLedger
	if len(raw) > maxStateBytes || json.Unmarshal(raw, &ledger) != nil {
		return ledger, ErrFenceIntegrity
	}
	canonical, _ := json.Marshal(ledger)
	if !bytes.Equal(raw, canonical) || ledger.Version != 1 || ledger.InstanceID != options.InstanceID || ledger.KeyID != keyID || ledger.Committed.Sequence > math.MaxInt64 || !lowerHex(ledger.Committed.Digest, 64) {
		return fenceLedger{}, ErrFenceIntegrity
	}
	p := ledger.Pending
	if p != nil && (ledger.Committed.Sequence == math.MaxInt64 || p.Sequence != ledger.Committed.Sequence+1 || !lowerHex(p.Digest, 64) || p.Digest == ledger.Committed.Digest) {
		return fenceLedger{}, ErrFenceIntegrity
	}
	return ledger, nil
}

// FenceDiagnosis is a logical read-only offline report. It contains no keys,
// paths, config bodies or full digest. It never authorizes a trust reset.
type FenceDiagnosis struct {
	State             string  `json:"state"`
	DatabaseSequence  *uint64 `json:"database_sequence"`
	CommittedSequence *uint64 `json:"committed_sequence"`
	PendingSequence   *uint64 `json:"pending_sequence"`
}

// InspectFence takes the existing offline lock without creating it. It does
// not migrate, finalize pending state, update SQL rows or write fence files.
// A caller needing filesystem-enforced SQL read-only must supply a mode=ro DB.
func InspectFence(ctx context.Context, db *gorm.DB, signer *Signer, options FenceOptions) (FenceDiagnosis, error) {
	report := FenceDiagnosis{State: "unavailable"}
	if options.Directory == "" || !publicationID.MatchString(options.InstanceID) || len(options.InstanceID) < 8 {
		return report, ErrFenceIntegrity
	}
	s, err := NewStore(db, signer, nil)
	if err != nil {
		return report, ErrFenceIntegrity
	}
	disk, err := openFenceDiskMode(options.Directory, false)
	if err != nil {
		return report, ErrFenceIntegrity
	}
	defer disk.close()
	if err = checkFenceLocation(db, disk.path); err != nil {
		return report, err
	}
	raw, err := disk.read("fence.json")
	if err != nil {
		return report, ErrFenceIntegrity
	}
	ledger, err := decodeFenceLedger(raw, options, v2.ConfigSigningKeyID(signer.key.Public().(ed25519.PublicKey)))
	if err != nil {
		return report, err
	}
	committed := ledger.Committed.Sequence
	report.CommittedSequence = &committed
	if ledger.Pending != nil {
		seq := ledger.Pending.Sequence
		report.PendingSequence = &seq
	}
	s.fence = &storeFence{disk: disk, ledger: ledger}
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := checkFenceDurability(tx); err != nil {
			return err
		}
		marker, err := s.fenceMarker(tx)
		if err != nil {
			return err
		}
		sequence := marker.Sequence
		report.DatabaseSequence = &sequence
		point := fencePoint{Sequence: marker.Sequence, Digest: marker.Digest}
		switch {
		case ledger.Pending == nil && point == ledger.Committed:
			report.State = "ready"
		case ledger.Pending != nil && point == *ledger.Pending:
			report.State = "forward_recovery_available"
		case ledger.Pending != nil && point == ledger.Committed:
			report.State = "blocked_pending_old_database"
		default:
			report.State = "blocked_mismatch"
		}
		return nil
	})
	if err != nil {
		report.State = "blocked_mismatch"
		return report, ErrFenceIntegrity
	}
	return report, nil
}
