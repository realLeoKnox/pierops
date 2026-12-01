package v2

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"time"
)

const ConfigSyncVersion = 1
const MaxConfigSyncRevisions = 16
const MaxConfigSyncBytes = (MaxConfigSyncRevisions+1)*MaxSignedConfigBytes + 4096

// ConfigSync carries an anchor (when base > 0) and every successor through the
// current head. Historical envelopes are evidence only, never configurations to
// apply. The wrapper is not independently signed; every entry must be verified.
type ConfigSync struct {
	Version      int            `json:"version"`
	NodeUUID     string         `json:"node_uuid"`
	BaseRevision uint64         `json:"base_revision"`
	HeadRevision uint64         `json:"head_revision"`
	Configs      []SignedConfig `json:"configs"`
}

func DecodeConfigSync(r io.Reader) (ConfigSync, error) {
	b, err := io.ReadAll(io.LimitReader(r, MaxConfigSyncBytes+1))
	if err != nil || len(b) > MaxConfigSyncBytes {
		return ConfigSync{}, errors.New("invalid configuration sync size")
	}
	var wire struct {
		Version      int               `json:"version"`
		NodeUUID     string            `json:"node_uuid"`
		BaseRevision uint64            `json:"base_revision"`
		HeadRevision uint64            `json:"head_revision"`
		Configs      boundedConfigList `json:"configs"`
	}
	if err = json.Unmarshal(b, &wire); err != nil {
		return ConfigSync{}, err
	}
	s := ConfigSync{Version: wire.Version, NodeUUID: wire.NodeUUID, BaseRevision: wire.BaseRevision, HeadRevision: wire.HeadRevision, Configs: wire.Configs}
	canonical, err := json.Marshal(s)
	if err != nil || !bytes.Equal(b, canonical) {
		return ConfigSync{}, errors.New("noncanonical configuration sync")
	}
	return s, nil
}

// Reject excess entries before allocating an unbounded list of envelope structs.
type boundedConfigList []SignedConfig

func (list *boundedConfigList) UnmarshalJSON(b []byte) error {
	d := json.NewDecoder(bytes.NewReader(b))
	token, err := d.Token()
	if err != nil || token != json.Delim('[') {
		return errors.New("configuration list required")
	}
	*list = make([]SignedConfig, 0, MaxConfigSyncRevisions+1)
	for d.More() {
		if len(*list) >= MaxConfigSyncRevisions+1 {
			return errors.New("configuration history limit")
		}
		var e SignedConfig
		if err = d.Decode(&e); err != nil {
			return err
		}
		*list = append(*list, e)
	}
	if _, err = d.Token(); err != nil {
		return err
	}
	if _, err = d.Token(); err != io.EOF {
		return errors.New("trailing configuration list")
	}
	return nil
}

// VerifyConfigSync verifies a bounded contiguous history. The caller must
// separately compare the anchor to its durable envelope before accepting a
// result. Expired historical entries are checked at signed issue time; only the
// final head is eligible as a live candidate. No historical entry is applied.
func VerifyConfigSync(s ConfigSync, node string, base uint64, now time.Time, pinned ed25519.PublicKey) (ConfigProposal, error) {
	return verifyConfigSyncWith(s, node, base, now, func(e SignedConfig, revision uint64, at time.Time, historical bool) (ConfigProposal, error) {
		return VerifyConfig(e, node, revision, at, pinned)
	})
}
func VerifyConfigSyncTrust(s ConfigSync, node string, base uint64, now time.Time, trust ConfigTrustPolicy) (ConfigProposal, error) {
	return verifyConfigSyncWith(s, node, base, now, func(e SignedConfig, revision uint64, at time.Time, historical bool) (ConfigProposal, error) {
		return trust.Verify(e, node, revision, at, historical)
	})
}
func verifyConfigSyncWith(s ConfigSync, node string, base uint64, now time.Time, verify func(SignedConfig, uint64, time.Time, bool) (ConfigProposal, error)) (ConfigProposal, error) {
	return verifyConfigSyncWithMode(s, node, base, now, verify, true)
}
func verifyConfigSyncWithMode(s ConfigSync, node string, base uint64, now time.Time, verify func(SignedConfig, uint64, time.Time, bool) (ConfigProposal, error), live bool) (ConfigProposal, error) {
	if s.Version != ConfigSyncVersion || s.NodeUUID != node || s.BaseRevision != base || s.HeadRevision == 0 || s.HeadRevision < base || s.HeadRevision-base > MaxConfigSyncRevisions {
		return ConfigProposal{}, ErrConfigRevision
	}
	count := s.HeadRevision - base
	if base > 0 {
		count++
	}
	if uint64(len(s.Configs)) != count || len(s.Configs) == 0 {
		return ConfigProposal{}, ErrConfigRevision
	}
	revision := base
	if base > 0 {
		revision--
	}
	var final ConfigProposal
	for _, e := range s.Configs {
		if len(e.Payload) > base64.RawURLEncoding.EncodedLen(MaxConfigProposalBytes) {
			return ConfigProposal{}, errors.New("configuration payload too large")
		}
		b, err := base64.RawURLEncoding.DecodeString(e.Payload)
		if err != nil {
			return ConfigProposal{}, err
		}
		hint, err := DecodeConfigProposal(bytes.NewReader(b))
		if err != nil {
			return ConfigProposal{}, err
		}
		// The untrusted timestamp only selects a verification context. Signature,
		// canonical payload, time window and exact revision still have to pass.
		final, err = verify(e, revision, time.Unix(hint.IssuedAt, 0), true)
		if err != nil {
			return ConfigProposal{}, err
		}
		if final.IssuedAt > now.Unix() {
			return ConfigProposal{}, errors.New("future configuration history")
		}
		revision = final.Revision
	}
	if revision != s.HeadRevision {
		return ConfigProposal{}, ErrConfigRevision
	}
	if !live {
		return final, nil
	}
	return verify(s.Configs[len(s.Configs)-1], s.HeadRevision-1, now, false)
}
