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
	"math"
	"sort"
	"strings"
	"time"
)

const MaxConfigTrustBytes = 8 * 1024 * 1024
const MaxConfigTrustPins = 65536

var ErrConfigTrust = errors.New("configuration trust rejected or requires offline update")

type ConfigTrustKey struct {
	ID        string `json:"id"`
	PublicKey string `json:"public_key"`
	State     string `json:"state"`
}
type ConfigHistoryPin struct {
	NodeUUID string `json:"node_uuid"`
	Revision uint64 `json:"revision"`
	Digest   string `json:"digest"`
}

// ConfigTrustPolicy is installed by a local administrator, not authorized by
// ordinary configuration signatures. RootKeyID is a stable domain identifier;
// it cannot authorize policy changes, including when that old key is revoked.
type ConfigTrustPolicy struct {
	Version    int                `json:"version"`
	RootKeyID  string             `json:"root_key_id"`
	Generation uint64             `json:"generation"`
	ScopeNode  string             `json:"scope_node"`
	Reason     string             `json:"reason"`
	Keys       []ConfigTrustKey   `json:"keys"`
	History    []ConfigHistoryPin `json:"history"`
}

func NewConfigTrustKey(pub ed25519.PublicKey, state string) ConfigTrustKey {
	return ConfigTrustKey{ID: ConfigSigningKeyID(pub), PublicKey: base64.RawURLEncoding.EncodeToString(pub), State: state}
}
func (k ConfigTrustKey) Public() (ed25519.PublicKey, error) {
	b, e := base64.RawURLEncoding.Strict().DecodeString(k.PublicKey)
	if e != nil || len(b) != ed25519.PublicKeySize || base64.RawURLEncoding.EncodeToString(b) != k.PublicKey || ConfigSigningKeyID(ed25519.PublicKey(b)) != k.ID {
		return nil, ErrConfigTrust
	}
	return ed25519.PublicKey(b), nil
}
func validConfigDigest(s string) bool {
	b, e := hex.DecodeString(s)
	return e == nil && len(b) == 32 && hex.EncodeToString(b) == s
}
func ValidConfigKeyID(s string) bool {
	return strings.HasPrefix(s, "config-ed25519-sha256:") && validConfigDigest(strings.TrimPrefix(s, "config-ed25519-sha256:"))
}
func pinLess(a, b ConfigHistoryPin) bool {
	if a.NodeUUID != b.NodeUUID {
		return a.NodeUUID < b.NodeUUID
	}
	return a.Revision < b.Revision
}
func (p ConfigTrustPolicy) Validate() error {
	if p.Version != 1 || !ValidConfigKeyID(p.RootKeyID) || p.Generation == 0 || p.Generation > math.MaxInt64 || p.ScopeNode != "" && !configNodePattern.MatchString(p.ScopeNode) || strings.TrimSpace(p.Reason) == "" || len(p.Reason) > 255 || len(p.Keys) == 0 || len(p.Keys) > 32 || p.History == nil || len(p.History) > MaxConfigTrustPins {
		return ErrConfigTrust
	}
	active, root := 0, false
	for i, k := range p.Keys {
		if _, e := k.Public(); e != nil {
			return e
		}
		if i > 0 && p.Keys[i-1].ID >= k.ID {
			return ErrConfigTrust
		}
		switch k.State {
		case "active":
			active++
		case "overlap", "retired", "revoked":
		default:
			return ErrConfigTrust
		}
		root = root || k.ID == p.RootKeyID
	}
	if active != 1 || !root {
		return ErrConfigTrust
	}
	for i, pin := range p.History {
		if !configNodePattern.MatchString(pin.NodeUUID) || pin.Revision == 0 || pin.Revision > math.MaxInt64 || !validConfigDigest(pin.Digest) || p.ScopeNode != "" && pin.NodeUUID != p.ScopeNode || i > 0 && !pinLess(p.History[i-1], pin) {
			return ErrConfigTrust
		}
	}
	return nil
}
func DecodeConfigTrust(r io.Reader) (ConfigTrustPolicy, error) {
	var p ConfigTrustPolicy
	b, e := io.ReadAll(io.LimitReader(r, MaxConfigTrustBytes+1))
	if e != nil || len(b) > MaxConfigTrustBytes {
		return p, ErrConfigTrust
	}
	if json.Unmarshal(b, &p) != nil {
		return p, ErrConfigTrust
	}
	canonical, e := json.Marshal(p)
	if e != nil || !bytes.Equal(b, canonical) {
		return p, ErrConfigTrust
	}
	return p, p.Validate()
}
func ConfigTrustDigest(p ConfigTrustPolicy) string {
	b, _ := json.Marshal(p)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
func (p ConfigTrustPolicy) Key(id string) (ConfigTrustKey, bool) {
	i := sort.Search(len(p.Keys), func(i int) bool { return p.Keys[i].ID >= id })
	if i < len(p.Keys) && p.Keys[i].ID == id {
		return p.Keys[i], true
	}
	return ConfigTrustKey{}, false
}
func (p ConfigTrustPolicy) ActiveKeyID() string {
	for _, k := range p.Keys {
		if k.State == "active" {
			return k.ID
		}
	}
	return ""
}
func (p ConfigTrustPolicy) CanUse(id string) bool {
	k, ok := p.Key(id)
	return ok && (k.State == "active" || k.State == "overlap")
}
func (p ConfigTrustPolicy) Pinned(node string, revision uint64, digest string) bool {
	want := ConfigHistoryPin{NodeUUID: node, Revision: revision}
	i := sort.Search(len(p.History), func(i int) bool { return !pinLess(p.History[i], want) })
	return i < len(p.History) && p.History[i].NodeUUID == node && p.History[i].Revision == revision && p.History[i].Digest == digest
}
func ConfigEnvelopeDigest(e SignedConfig) string {
	b, _ := json.Marshal(e)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
func (p ConfigTrustPolicy) Verify(e SignedConfig, node string, base uint64, at time.Time, historical bool) (ConfigProposal, error) {
	if p.ScopeNode != "" && p.ScopeNode != node {
		return ConfigProposal{}, ErrConfigTrust
	}
	key, ok := p.Key(e.KeyID)
	if !ok {
		return ConfigProposal{}, ErrConfigTrust
	}
	pub, err := key.Public()
	if err != nil {
		return ConfigProposal{}, err
	}
	if !historical && !p.CanUse(e.KeyID) {
		return ConfigProposal{}, ErrConfigTrust
	}
	proposal, err := VerifyConfig(e, node, base, at, pub)
	if err != nil {
		return ConfigProposal{}, err
	}
	if historical && (key.State == "retired" || key.State == "revoked") && !p.Pinned(node, proposal.Revision, ConfigEnvelopeDigest(e)) {
		return ConfigProposal{}, ErrConfigTrust
	}
	return proposal, nil
}

// Updates are authenticated out of band. These checks enforce monotonicity and
// prohibit resurrection or forgetting exact previously authorized history.
func ValidateConfigTrustUpdate(old *ConfigTrustPolicy, next ConfigTrustPolicy, root ed25519.PublicKey, node string) error {
	if next.Validate() != nil || next.RootKeyID != ConfigSigningKeyID(root) || next.ScopeNode != "" && next.ScopeNode != node {
		return ErrConfigTrust
	}
	rootKey, ok := next.Key(next.RootKeyID)
	pub, e := rootKey.Public()
	if !ok || e != nil || !bytes.Equal(pub, root) {
		return ErrConfigTrust
	}
	if old == nil {
		return nil
	}
	if old.RootKeyID != next.RootKeyID || next.Generation <= old.Generation || old.ScopeNode != next.ScopeNode {
		return ErrConfigTrust
	}
	for _, before := range old.Keys {
		after, ok := next.Key(before.ID)
		if !ok || after.PublicKey != before.PublicKey || before.State == "revoked" && after.State != "revoked" || before.State == "retired" && after.State != "retired" && after.State != "revoked" {
			return ErrConfigTrust
		}
	}
	for _, pin := range old.History {
		if !next.Pinned(pin.NodeUUID, pin.Revision, pin.Digest) {
			return ErrConfigTrust
		}
	}
	return nil
}
