package v2

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
)

const ConfigAckVersion = 1
const MaxConfigAckBytes = 4096
const ConfigCandidateAccepted = "accepted_candidate_only"

// ConfigAck is a node's report of candidate acceptance. It contains no node
// selector, timestamp, capabilities or application claim. mTLS authenticates
// the reporter; it cannot prove the reporter's disk contents or local behavior.
type ConfigAck struct {
	Version  int    `json:"version"`
	Mode     string `json:"mode"`
	Revision uint64 `json:"revision"`
	Digest   string `json:"digest"`
}

func (a ConfigAck) Validate() error {
	b, err := hex.DecodeString(a.Digest)
	if a.Version != ConfigAckVersion || a.Mode != ConfigCandidateAccepted || a.Revision == 0 || a.Revision > math.MaxInt64 || err != nil || len(b) != 32 || hex.EncodeToString(b) != a.Digest {
		return errors.New("invalid configuration acknowledgement")
	}
	return nil
}

// ConfigReceipt is a Hub persistence result, not an authorization artifact.
// ReceivedAt is Hub time, not a caller-supplied acceptance timestamp.
type ConfigReceipt struct {
	Version            int    `json:"version"`
	NodeUUID           string `json:"node_uuid"`
	Mode               string `json:"mode"`
	Revision           uint64 `json:"revision"`
	Digest             string `json:"digest"`
	ReceivedAt         int64  `json:"received_at"`
	PublicationAuditID uint64 `json:"publication_audit_id"`
	AuditID            uint64 `json:"audit_id"`
}

func (r ConfigReceipt) ValidateFor(node string, a ConfigAck) error {
	if a.Validate() != nil || r.Version != ConfigAckVersion || r.NodeUUID != node || r.Mode != a.Mode || r.Revision != a.Revision || r.Digest != a.Digest || r.ReceivedAt <= 0 || r.PublicationAuditID == 0 || r.AuditID == 0 {
		return errors.New("configuration receipt mismatch")
	}
	return nil
}

func decodeConfigAckJSON(r io.Reader, dst any) error {
	b, err := io.ReadAll(io.LimitReader(r, MaxConfigAckBytes+1))
	if err != nil || len(b) > MaxConfigAckBytes {
		return errors.New("invalid configuration receipt size")
	}
	if err = json.Unmarshal(b, dst); err != nil {
		return err
	}
	canonical, err := json.Marshal(dst)
	if err != nil || !bytes.Equal(b, canonical) {
		return errors.New("noncanonical configuration acknowledgement")
	}
	return nil
}

func DecodeConfigAck(r io.Reader) (ConfigAck, error) {
	var a ConfigAck
	if err := decodeConfigAckJSON(r, &a); err != nil {
		return ConfigAck{}, err
	}
	if err := a.Validate(); err != nil {
		return ConfigAck{}, err
	}
	return a, nil
}

func DecodeConfigReceipt(r io.Reader) (ConfigReceipt, error) {
	var receipt ConfigReceipt
	if err := decodeConfigAckJSON(r, &receipt); err != nil {
		return ConfigReceipt{}, err
	}
	return receipt, nil
}
