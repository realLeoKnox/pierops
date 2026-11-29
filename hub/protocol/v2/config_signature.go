package v2

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"time"
)

const ConfigSignatureVersion = 1
const MaxSignedConfigBytes = 128 * 1024
const configSignatureDomain = "pierops-config-v1\x00"

// SignedConfig contains no caller-selected trust root. KeyID selects only a
// separately pinned configuration key; it cannot introduce a new key.
type SignedConfig struct {
	Version   int    `json:"version"`
	KeyID     string `json:"key_id"`
	Payload   string `json:"payload"`
	Signature string `json:"signature"`
}

func ConfigSigningKeyID(pub ed25519.PublicKey) string {
	if len(pub) != ed25519.PublicKeySize {
		return ""
	}
	sum := sha256.Sum256(pub)
	return "config-ed25519-sha256:" + hex.EncodeToString(sum[:])
}

// CanonicalConfigProposal defines this protocol's exact signing bytes (not a
// general-purpose JSON canonicalization). All fields are emitted in struct
// order, integers use Go decimal encoding and capabilities are sorted.
func CanonicalConfigProposal(p ConfigProposal, node string, revision uint64, now time.Time) ([]byte, error) {
	if err := p.ValidateFor(node, revision, now); err != nil {
		return nil, err
	}
	p.RequestedCapabilities = append([]string{}, p.RequestedCapabilities...)
	sort.Strings(p.RequestedCapabilities)
	return json.Marshal(p)
}

func configSigningMessage(e SignedConfig, payload []byte) []byte {
	// Version is fixed at one by both entry points. KeyID has a fixed alphabet
	// and length; the NUL separators prevent ambiguous concatenation.
	return append([]byte(configSignatureDomain+e.KeyID+"\x00"), payload...)
}

func SignConfig(p ConfigProposal, node string, revision uint64, now time.Time, key ed25519.PrivateKey) (SignedConfig, error) {
	if len(key) != ed25519.PrivateKeySize || !bytes.Equal(ed25519.NewKeyFromSeed(key[:ed25519.SeedSize]), key) {
		return SignedConfig{}, errors.New("invalid configuration signing key")
	}
	b, err := CanonicalConfigProposal(p, node, revision, now)
	if err != nil {
		return SignedConfig{}, err
	}
	e := SignedConfig{Version: ConfigSignatureVersion, KeyID: ConfigSigningKeyID(key.Public().(ed25519.PublicKey)), Payload: base64.RawURLEncoding.EncodeToString(b)}
	e.Signature = base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, configSigningMessage(e, b)))
	return e, nil
}

// DecodeSignedConfig requires exact wire bytes. Re-encoding equality rejects
// duplicate/unknown/missing fields, nulls, alternate number spellings, escapes,
// padding and trailing/leading data instead of silently normalizing ambiguity.
func DecodeSignedConfig(r io.Reader) (SignedConfig, error) {
	b, err := io.ReadAll(io.LimitReader(r, MaxSignedConfigBytes+1))
	if err != nil || len(b) > MaxSignedConfigBytes {
		return SignedConfig{}, errors.New("cannot read bounded signed configuration")
	}
	var e SignedConfig
	if json.Unmarshal(b, &e) != nil {
		return SignedConfig{}, errors.New("invalid signed configuration JSON")
	}
	canonical, err := json.Marshal(e)
	if err != nil || !bytes.Equal(b, canonical) {
		return SignedConfig{}, errors.New("noncanonical signed configuration envelope")
	}
	return e, nil
}

// VerifyConfig requires an out-of-band pinned configuration public key. It
// checks the caller's revision snapshot, not persistent replay state or CAS.
func VerifyConfig(e SignedConfig, node string, revision uint64, now time.Time, pinned ed25519.PublicKey) (ConfigProposal, error) {
	if e.Version != ConfigSignatureVersion || len(pinned) != ed25519.PublicKeySize || e.KeyID != ConfigSigningKeyID(pinned) || len(e.Payload) > MaxSignedConfigBytes || len(e.Signature) != 86 {
		return ConfigProposal{}, errors.New("configuration signature metadata rejected")
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(e.Payload)
	if err != nil || len(b) > MaxConfigProposalBytes || base64.RawURLEncoding.EncodeToString(b) != e.Payload {
		return ConfigProposal{}, errors.New("invalid configuration payload encoding")
	}
	sig, err := base64.RawURLEncoding.Strict().DecodeString(e.Signature)
	if err != nil || len(sig) != ed25519.SignatureSize || !ed25519.Verify(pinned, configSigningMessage(e, b), sig) {
		return ConfigProposal{}, errors.New("configuration signature verification failed")
	}
	p, err := DecodeConfigProposal(bytes.NewReader(b))
	if err != nil {
		return ConfigProposal{}, err
	}
	canonical, err := CanonicalConfigProposal(p, node, revision, now)
	if err != nil {
		return ConfigProposal{}, err
	}
	if !bytes.Equal(b, canonical) {
		return ConfigProposal{}, errors.New("noncanonical configuration payload")
	}
	return p, nil
}
