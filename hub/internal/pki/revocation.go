package pki

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

const revocationLedgerVersion = 1

// RevokedEntry records a single revocation event in the external ledger file
// stored outside SQLite so restoring an older database snapshot cannot silently
// resurrect revoked certificates, node identities, or Issuing CAs.
type RevokedEntry struct {
	NodeUUID  string    `json:"node_uuid,omitempty"`
	RevokedAt time.Time `json:"revoked_at"`
	Reason    string    `json:"reason,omitempty"`
}

// RevocationLedger is persisted at `<pki_dir>/revocation-ledger.json` (`0600`)
// and is excluded from SQLite backup snapshots (`VACUUM INTO`).
type RevocationLedger struct {
	Version           int                     `json:"version"`
	LastSeq           uint64                  `json:"last_seq"`
	RevokedSerials    map[string]RevokedEntry `json:"revoked_serials"`
	RevokedIdentities map[string]RevokedEntry `json:"revoked_identities"`
	RevokedIssuers    map[string]RevokedEntry `json:"revoked_issuers"`
	UpdatedAt         time.Time               `json:"updated_at"`
}

func newEmptyLedger() *RevocationLedger {
	return &RevocationLedger{
		Version:           revocationLedgerVersion,
		RevokedSerials:    make(map[string]RevokedEntry),
		RevokedIdentities: make(map[string]RevokedEntry),
		RevokedIssuers:    make(map[string]RevokedEntry),
	}
}

func (l *RevocationLedger) ensureMaps() {
	if l.Version == 0 {
		l.Version = revocationLedgerVersion
	}
	if l.RevokedSerials == nil {
		l.RevokedSerials = make(map[string]RevokedEntry)
	}
	if l.RevokedIdentities == nil {
		l.RevokedIdentities = make(map[string]RevokedEntry)
	}
	if l.RevokedIssuers == nil {
		l.RevokedIssuers = make(map[string]RevokedEntry)
	}
}

// loadRevocationLedger reads and validates the external revocation ledger.
// Returns `(nil, os.ErrNotExist)` when the file has not yet been created, or
// `ErrRevocationIntegrityLost` if the file is symlinked, oversized, or malformed.
func loadRevocationLedger(path string) (*RevocationLedger, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	if err := ensureNoSymlinkChain(path); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRevocationIntegrityLost, err)
	}
	raw, info, err := openRegularNoFollow(path, 8*1024*1024)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, os.ErrNotExist
		}
		return nil, fmt.Errorf("%w: %v", ErrRevocationIntegrityLost, err)
	}
	if (info.Mode().Perm() & 0o077) != 0 {
		return nil, fmt.Errorf("%w: revocation ledger %s has permissive mode %04o", ErrRevocationIntegrityLost, path, info.Mode().Perm())
	}
	var ledger RevocationLedger
	if err := json.Unmarshal(raw, &ledger); err != nil {
		return nil, fmt.Errorf("%w: malformed revocation ledger JSON: %v", ErrRevocationIntegrityLost, err)
	}
	if ledger.Version != revocationLedgerVersion {
		return nil, fmt.Errorf("%w: unsupported revocation ledger version %d", ErrRevocationIntegrityLost, ledger.Version)
	}
	ledger.ensureMaps()
	return &ledger, nil
}

func saveRevocationLedger(path string, ledger *RevocationLedger) error {
	if strings.TrimSpace(path) == "" || ledger == nil {
		return nil
	}
	ledger.ensureMaps()
	raw, err := json.MarshalIndent(ledger, "", "  ")
	if err != nil {
		return err
	}
	return WriteFileAtomic0600(path, raw)
}
