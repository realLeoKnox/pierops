package provisioning

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/komari-monitor/komari/database/models"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	"gorm.io/gorm"
)

func stringRevision(n uint64) string { return strconv.FormatUint(n, 10) }

// signerTrust is shared only inside a Signer. Published policies are immutable.
type signerTrust struct {
	mu     sync.RWMutex
	policy *v2.ConfigTrustPolicy
}

func (s *Signer) policy() *v2.ConfigTrustPolicy {
	s.trust.mu.RLock()
	defer s.trust.mu.RUnlock()
	return s.trust.policy
}
func (s *Signer) setPolicy(p *v2.ConfigTrustPolicy) {
	s.trust.mu.Lock()
	s.trust.policy = p
	s.trust.mu.Unlock()
}
func (s *Signer) trustID() string {
	if s.rootID != "" {
		return s.rootID
	}
	return v2.ConfigSigningKeyID(s.key.Public().(ed25519.PublicKey))
}
func (s *Signer) archiveKey() ed25519.PublicKey {
	if len(s.legacyPub) == 32 {
		return s.legacyPub
	}
	return s.key.Public().(ed25519.PublicKey)
}
func (s *Signer) CanSign() bool {
	p := s.policy()
	if p == nil {
		return s.trustID() == v2.ConfigSigningKeyID(s.key.Public().(ed25519.PublicKey))
	}
	return p.ActiveKeyID() == v2.ConfigSigningKeyID(s.key.Public().(ed25519.PublicKey))
}
func (s *Signer) verify(e v2.SignedConfig, node string, base uint64, at time.Time, historical bool) (v2.ConfigProposal, error) {
	if p := s.policy(); p != nil {
		return p.Verify(e, node, base, at, historical)
	}
	return v2.VerifyConfig(e, node, base, at, s.archiveKey())
}
func (s *Signer) canUse(id string) bool {
	if p := s.policy(); p != nil {
		return p.CanUse(id)
	}
	return id == s.trustID()
}
func (s *Signer) verifySync(batch v2.ConfigSync, node string, base uint64, now time.Time) (v2.ConfigProposal, error) {
	if p := s.policy(); p != nil {
		return v2.VerifyConfigSyncTrust(batch, node, base, now, *p)
	}
	return v2.VerifyConfigSync(batch, node, base, now, s.archiveKey())
}
func (s *Signer) publicKeys() []ed25519.PublicKey {
	if p := s.policy(); p != nil {
		keys := []ed25519.PublicKey{}
		for _, k := range p.Keys {
			pub, _ := k.Public()
			keys = append(keys, pub)
		}
		return keys
	}
	return []ed25519.PublicKey{s.archiveKey(), s.key.Public().(ed25519.PublicKey)}
}

func (s *Store) loadTrust() error {
	var row models.OperationAudit
	e := s.db.Where("action = ?", "config.trust").Order("id DESC").First(&row).Error
	if errors.Is(e, gorm.ErrRecordNotFound) {
		if s.signer.trustID() != v2.ConfigSigningKeyID(s.signer.archiveKey()) {
			return v2.ErrConfigTrust
		}
		return nil
	}
	if e != nil {
		return e
	}
	p, e := v2.DecodeConfigTrust(bytes.NewBufferString(row.Details))
	if e != nil || p.RootKeyID != s.signer.trustID() || p.ScopeNode != "" || row.Actor != "local-admin" || row.ClientUUID != "" || row.Outcome != "ok" || row.Reason != "policy_updated" || row.Time.Unix() <= 0 {
		return v2.ErrConfigTrust
	}
	s.signer.setPolicy(&p)
	return nil
}

// OpenTrustAdministrator is a stopped-Hub management scope. It validates the
// original external fence, not a new signer's authority. It cannot Publish.
func OpenTrustAdministrator(db *gorm.DB, signer *Signer, clock func() time.Time, options FenceOptions, root ed25519.PublicKey) (*Store, error) {
	if len(root) != 32 || v2.ConfigSigningKeyID(root) != signer.trustID() {
		return nil, v2.ErrConfigTrust
	}
	signer.legacyPub = append(ed25519.PublicKey{}, root...)
	s, e := openFencedStoreMode(db, signer, clock, options, false, true)
	if e != nil {
		return nil, e
	}
	s.administrative = true
	return s, nil
}
func (s *Store) TrustPolicy(ctx context.Context, node string) (*v2.ConfigTrustPolicy, error) {
	return guardedResult(s, ctx, false, func(s *Store) (*v2.ConfigTrustPolicy, error) {
		p := s.signer.policy()
		if p == nil {
			return nil, nil
		}
		raw, _ := json.Marshal(p)
		copy, e := v2.DecodeConfigTrust(bytes.NewReader(raw))
		if e != nil {
			return nil, e
		}
		if node != "" {
			copy.ScopeNode = node
			copy.History = []v2.ConfigHistoryPin{}
			for _, pin := range p.History {
				if pin.NodeUUID == node {
					copy.History = append(copy.History, pin)
				}
			}
		}
		return &copy, nil
	})
}
func (s *Store) UpdateTrust(ctx context.Context, proposal v2.ConfigTrustPolicy, expected uint64) (v2.ConfigTrustPolicy, error) {
	if !s.administrative {
		return v2.ConfigTrustPolicy{}, v2.ErrConfigTrust
	}
	var committed v2.ConfigTrustPolicy
	e := s.guard(ctx, true, func(s *Store) error {
		old := s.signer.policy()
		generation := uint64(0)
		if old != nil {
			generation = old.Generation
		}
		if expected != generation || proposal.Generation <= expected || proposal.ScopeNode != "" {
			return v2.ErrConfigTrust
		}
		// Preserve old pins and bind every current historical row to this explicit
		// offline authorization. A compromised key cannot invent unseen history.
		pins := map[string]v2.ConfigHistoryPin{}
		if old != nil {
			for _, pin := range old.History {
				pins[pin.NodeUUID+":"+stringRevision(pin.Revision)] = pin
			}
		}
		var rows []configRevision
		if e := s.db.Order("node_uuid, revision").Find(&rows).Error; e != nil {
			return e
		}
		if len(rows) > v2.MaxConfigTrustPins {
			return v2.ErrConfigTrust
		}
		for _, row := range rows {
			if _, e := s.checkRow(s.db, row); e != nil {
				return e
			}
			pin := v2.ConfigHistoryPin{NodeUUID: row.NodeUUID, Revision: row.Revision, Digest: row.EnvelopeDigest}
			pins[row.NodeUUID+":"+stringRevision(row.Revision)] = pin
		}
		proposal.History = []v2.ConfigHistoryPin{}
		for _, pin := range pins {
			proposal.History = append(proposal.History, pin)
		}
		sort.Slice(proposal.History, func(i, j int) bool {
			a, b := proposal.History[i], proposal.History[j]
			return a.NodeUUID < b.NodeUUID || a.NodeUUID == b.NodeUUID && a.Revision < b.Revision
		})
		sort.Slice(proposal.Keys, func(i, j int) bool { return proposal.Keys[i].ID < proposal.Keys[j].ID })
		rootKey, ok := proposal.Key(proposal.RootKeyID)
		root, e := rootKey.Public()
		if !ok || e != nil || v2.ValidateConfigTrustUpdate(old, proposal, root, "") != nil || proposal.RootKeyID != s.signer.trustID() {
			return v2.ErrConfigTrust
		}
		if s.inventory == nil {
			return ErrKeyPurpose
		}
		prohibited, e := s.inventory()
		if e != nil {
			return ErrKeyPurpose
		}
		for _, key := range proposal.Keys {
			pub, _ := key.Public()
			for _, other := range prohibited {
				if pub.Equal(other) {
					return ErrKeyPurpose
				}
			}
		}
		raw, e := json.Marshal(proposal)
		if e != nil || len(raw) > v2.MaxConfigTrustBytes {
			return v2.ErrConfigTrust
		}
		row := models.OperationAudit{Actor: "local-admin", Action: "config.trust", Outcome: "ok", Reason: "policy_updated", Details: string(raw), Time: s.clock().UTC()}
		if e = s.db.Create(&row).Error; e != nil {
			return e
		}
		committed = proposal
		return nil
	})
	if e != nil {
		return v2.ConfigTrustPolicy{}, e
	}
	raw, _ := json.Marshal(committed)
	copy, e := v2.DecodeConfigTrust(bytes.NewReader(raw))
	if e != nil {
		return v2.ConfigTrustPolicy{}, e
	}
	s.signer.setPolicy(&copy)
	return copy, nil
}
func ExportTrustFile(path string, policy v2.ConfigTrustPolicy) error {
	if !filepath.IsAbs(path) || policy.Validate() != nil {
		return v2.ErrConfigTrust
	}
	dir, name := filepath.Split(path)
	if !publicationID.MatchString(name) || name == "fence.json" {
		return v2.ErrConfigTrust
	}
	disk, e := openFenceDisk(dir)
	if e != nil {
		return e
	}
	defer disk.close()
	raw, _ := json.Marshal(policy)
	file, e := disk.root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY|noFollow, 0600)
	if e != nil {
		return e
	}
	_, e = file.Write(raw)
	if e == nil {
		e = file.Sync()
	}
	closeErr := file.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	return disk.syncDir(".")
}

// AdministratorRoot discovers only the public key matching the separately
// fixed domain fingerprint. Untrusted SQL cannot introduce another root hash;
// the complete policy is not trusted until the external fence is checked.
func AdministratorRoot(db *gorm.DB, signer *Signer, supplied ed25519.PublicKey) (ed25519.PublicKey, error) {
	if len(supplied) > 0 {
		if v2.ConfigSigningKeyID(supplied) != signer.trustID() {
			return nil, v2.ErrConfigTrust
		}
		return supplied, nil
	}
	if pub := signer.key.Public().(ed25519.PublicKey); v2.ConfigSigningKeyID(pub) == signer.trustID() {
		return pub, nil
	}
	var row models.OperationAudit
	if db.Where("action = ?", "config.trust").Order("id DESC").First(&row).Error != nil {
		return nil, v2.ErrConfigTrust
	}
	p, e := v2.DecodeConfigTrust(bytes.NewBufferString(row.Details))
	if e != nil {
		return nil, e
	}
	key, ok := p.Key(signer.trustID())
	pub, e := key.Public()
	if !ok || e != nil || v2.ConfigSigningKeyID(pub) != signer.trustID() {
		return nil, v2.ErrConfigTrust
	}
	return pub, nil
}
func (s *Store) PlanTrust(ctx context.Context, newPublic ed25519.PublicKey, expected uint64, oldState, reason string) (v2.ConfigTrustPolicy, error) {
	if !s.administrative || len(newPublic) != 32 || oldState != "overlap" && oldState != "retired" && oldState != "revoked" {
		return v2.ConfigTrustPolicy{}, v2.ErrConfigTrust
	}
	if s.inventory == nil {
		return v2.ConfigTrustPolicy{}, ErrKeyPurpose
	}
	prohibited, err := s.inventory()
	if err != nil {
		return v2.ConfigTrustPolicy{}, ErrKeyPurpose
	}
	for _, other := range prohibited {
		if len(other) != 32 || newPublic.Equal(other) {
			return v2.ConfigTrustPolicy{}, ErrKeyPurpose
		}
	}
	policy, e := s.TrustPolicy(ctx, "")
	if e != nil {
		return v2.ConfigTrustPolicy{}, e
	}
	var next v2.ConfigTrustPolicy
	if policy == nil {
		next = v2.ConfigTrustPolicy{Version: 1, RootKeyID: s.signer.trustID(), Keys: []v2.ConfigTrustKey{v2.NewConfigTrustKey(s.signer.archiveKey(), "active")}, History: []v2.ConfigHistoryPin{}}
	} else {
		next = *policy
	}
	if next.Generation != expected {
		return next, v2.ErrConfigTrust
	}
	next.Generation++
	next.Reason = reason
	next.History = []v2.ConfigHistoryPin{}
	id := v2.ConfigSigningKeyID(newPublic)
	for i, k := range next.Keys {
		if k.ID == id {
			return next, v2.ErrConfigTrust
		}
		if k.State == "active" {
			next.Keys[i].State = oldState
		}
	}
	next.Keys = append(next.Keys, v2.NewConfigTrustKey(newPublic, "active"))
	sort.Slice(next.Keys, func(i, j int) bool { return next.Keys[i].ID < next.Keys[j].ID })
	return next, next.Validate()
}

// PlanTrustState changes a non-active key's lifecycle without manufacturing a
// new signing key. Activation changes require PlanTrust's explicit new public key.
func (s *Store) PlanTrustState(ctx context.Context, id, state string, expected uint64, reason string) (v2.ConfigTrustPolicy, error) {
	if !s.administrative || state != "retired" && state != "revoked" {
		return v2.ConfigTrustPolicy{}, v2.ErrConfigTrust
	}
	old, err := s.TrustPolicy(ctx, "")
	if err != nil || old == nil || old.Generation != expected {
		return v2.ConfigTrustPolicy{}, v2.ErrConfigTrust
	}
	next := *old
	next.Keys = append([]v2.ConfigTrustKey{}, old.Keys...)
	next.Generation++
	next.Reason = reason
	found := false
	for i, k := range next.Keys {
		if k.ID == id {
			if k.State == "active" {
				return next, v2.ErrConfigTrust
			}
			next.Keys[i].State = state
			found = true
		}
	}
	root, _ := next.Key(next.RootKeyID)
	pub, _ := root.Public()
	if !found || v2.ValidateConfigTrustUpdate(old, next, pub, "") != nil {
		return next, v2.ErrConfigTrust
	}
	next.History = []v2.ConfigHistoryPin{}
	return next, nil
}
