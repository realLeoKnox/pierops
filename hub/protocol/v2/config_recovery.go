package v2

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"math"
	"time"
)

const MaxConfigRecoveryRevisions = 4096
const MaxConfigRecoveryBytes = 64 * 1024 * 1024
const MaxConfigRecoverySeconds = 1800
const MaxConfigRecoveryAttempts = 32
const MaxConfigRecoveryPageBytes = MaxConfigSyncBytes + 4096

var ErrConfigRecovery = errors.New("configuration recovery rejected or requires offline administrator review")

type ConfigRecoveryRequest struct {
	Version         int    `json:"version"`
	BaseRevision    uint64 `json:"base_revision"`
	AnchorDigest    string `json:"anchor_digest"`
	TargetRevision  uint64 `json:"target_revision"`
	TargetDigest    string `json:"target_digest"`
	HistoryDigest   string `json:"history_digest"`
	TrustGeneration uint64 `json:"trust_generation"`
	Cursor          uint64 `json:"cursor"`
	CursorDigest    string `json:"cursor_digest"`
}

func (r ConfigRecoveryRequest) Validate() error {
	if r.Version != 1 || r.BaseRevision > math.MaxInt64 || r.TrustGeneration > math.MaxInt64 || r.Cursor < r.BaseRevision || (r.BaseRevision == 0) != (r.AnchorDigest == "") || r.BaseRevision > 0 && !validConfigDigest(r.AnchorDigest) || (r.Cursor == 0) != (r.CursorDigest == "") || r.Cursor > 0 && !validConfigDigest(r.CursorDigest) {
		return ErrConfigRecovery
	}
	if r.TargetRevision == 0 {
		if r.TargetDigest != "" || r.HistoryDigest != "" || r.Cursor != r.BaseRevision || r.CursorDigest != r.AnchorDigest {
			return ErrConfigRecovery
		}
	} else if r.TargetRevision <= r.BaseRevision || r.TargetRevision > math.MaxInt64 || r.TargetRevision-r.BaseRevision > MaxConfigRecoveryRevisions || r.Cursor >= r.TargetRevision || !validConfigDigest(r.TargetDigest) || !validConfigDigest(r.HistoryDigest) {
		return ErrConfigRecovery
	}
	return nil
}

type ConfigRecoveryPage struct {
	Version         int        `json:"version"`
	NodeUUID        string     `json:"node_uuid"`
	BaseRevision    uint64     `json:"base_revision"`
	AnchorDigest    string     `json:"anchor_digest"`
	TargetRevision  uint64     `json:"target_revision"`
	TargetDigest    string     `json:"target_digest"`
	HistoryDigest   string     `json:"history_digest"`
	TrustGeneration uint64     `json:"trust_generation"`
	Page            ConfigSync `json:"page"`
}

func decodeRecovery(r io.Reader, limit int64, out any) error {
	b, e := io.ReadAll(io.LimitReader(r, limit+1))
	if e != nil || int64(len(b)) > limit || json.Unmarshal(b, out) != nil {
		return ErrConfigRecovery
	}
	raw, e := json.Marshal(out)
	if e != nil || !bytes.Equal(b, raw) {
		return ErrConfigRecovery
	}
	return nil
}
func DecodeConfigRecoveryRequest(r io.Reader) (ConfigRecoveryRequest, error) {
	var q ConfigRecoveryRequest
	e := decodeRecovery(r, 2048, &q)
	if e == nil {
		e = q.Validate()
	}
	return q, e
}
func DecodeConfigRecoveryPage(r io.Reader) (ConfigRecoveryPage, error) {
	// Delegate the nested list to the original bounded parser before allocating
	// its structs. Never unmarshal an unrestricted envelope array.
	var wire struct {
		Version         int             `json:"version"`
		NodeUUID        string          `json:"node_uuid"`
		BaseRevision    uint64          `json:"base_revision"`
		AnchorDigest    string          `json:"anchor_digest"`
		TargetRevision  uint64          `json:"target_revision"`
		TargetDigest    string          `json:"target_digest"`
		HistoryDigest   string          `json:"history_digest"`
		TrustGeneration uint64          `json:"trust_generation"`
		Page            json.RawMessage `json:"page"`
	}
	if e := decodeRecovery(r, MaxConfigRecoveryPageBytes, &wire); e != nil {
		return ConfigRecoveryPage{}, e
	}
	page, e := DecodeConfigSync(bytes.NewReader(wire.Page))
	if e != nil {
		return ConfigRecoveryPage{}, e
	}
	return ConfigRecoveryPage{wire.Version, wire.NodeUUID, wire.BaseRevision, wire.AnchorDigest, wire.TargetRevision, wire.TargetDigest, wire.HistoryDigest, wire.TrustGeneration, page}, nil
}
func (p ConfigRecoveryPage) Match(q ConfigRecoveryRequest, node string) error {
	if q.Validate() != nil || p.Version != 1 || p.NodeUUID != node || p.BaseRevision != q.BaseRevision || p.AnchorDigest != q.AnchorDigest || p.TrustGeneration != q.TrustGeneration || p.TargetRevision <= q.BaseRevision || p.TargetRevision > math.MaxInt64 || p.TargetRevision-q.BaseRevision > MaxConfigRecoveryRevisions || !validConfigDigest(p.TargetDigest) || !validConfigDigest(p.HistoryDigest) || p.Page.BaseRevision != q.Cursor || p.Page.HeadRevision <= q.Cursor || p.Page.HeadRevision > p.TargetRevision || p.Page.NodeUUID != node {
		return ErrConfigRecovery
	}
	if q.TargetRevision > 0 && (p.TargetRevision != q.TargetRevision || p.TargetDigest != q.TargetDigest || p.HistoryDigest != q.HistoryDigest) {
		return ErrConfigRecovery
	}
	if q.Cursor > 0 && (len(p.Page.Configs) == 0 || ConfigEnvelopeDigest(p.Page.Configs[0]) != q.CursorDigest) {
		return ErrConfigRecovery
	}
	return nil
}
func NewConfigHistoryHash() hash.Hash {
	h := sha256.New()
	h.Write([]byte("pierops-config-history-v1\x00"))
	return h
}
func WriteConfigHistory(h hash.Hash, e SignedConfig) {
	b, _ := json.Marshal(e)
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], uint64(len(b)))
	h.Write(n[:])
	h.Write(b)
}
func ConfigHistoryHash(h hash.Hash) string { return hex.EncodeToString(h.Sum(nil)) }

// VerifyConfigHistory verifies bounded original signatures as evidence only.
// It never makes an intermediate page eligible for acceptance or activation.
func VerifyConfigHistory(s ConfigSync, node string, base uint64, now time.Time, verify func(SignedConfig, uint64, time.Time, bool) (ConfigProposal, error)) (ConfigProposal, error) {
	return verifyConfigSyncWithMode(s, node, base, now, verify, false)
}
