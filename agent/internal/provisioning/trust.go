package provisioning

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"time"

	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
)

type verifierTrust struct {
	mu     sync.RWMutex
	policy *v2.ConfigTrustPolicy
}

func (v *Verifier) policy() *v2.ConfigTrustPolicy {
	v.trust.mu.RLock()
	defer v.trust.mu.RUnlock()
	return v.trust.policy
}
func (v *Verifier) setPolicy(p *v2.ConfigTrustPolicy) {
	v.trust.mu.Lock()
	v.trust.policy = p
	v.trust.mu.Unlock()
}
func (v *Verifier) clone() *Verifier {
	return &Verifier{pinned: append(ed25519.PublicKey{}, v.pinned...), trust: verifierTrust{policy: v.policy()}}
}
func (v *Verifier) verify(e v2.SignedConfig, node string, base uint64, at time.Time, historical bool) (v2.ConfigProposal, error) {
	if p := v.policy(); p != nil {
		return p.Verify(e, node, base, at, historical)
	}
	return v2.VerifyConfig(e, node, base, at, v.pinned)
}
func (v *Verifier) verifySync(batch v2.ConfigSync, node string, base uint64, now time.Time) (v2.ConfigProposal, error) {
	if p := v.policy(); p != nil {
		return v2.VerifyConfigSyncTrust(batch, node, base, now, *p)
	}
	return v2.VerifyConfigSync(batch, node, base, now, v.pinned)
}
func (v *Verifier) canUse(e v2.SignedConfig) bool {
	if p := v.policy(); p != nil {
		return p.CanUse(e.KeyID)
	}
	return e.KeyID == v2.ConfigSigningKeyID(v.pinned)
}
func (v *Verifier) epoch() uint64 {
	if p := v.policy(); p != nil {
		return p.Generation
	}
	return 0
}
func (r *Receiver) loadTrust() error {
	raw, e := r.disk.read("trust.json")
	if errors.Is(e, os.ErrNotExist) {
		return nil
	}
	if e != nil {
		return e
	}
	if !r.state.Guarded {
		return v2.ErrConfigTrust
	}
	policy, e := v2.DecodeConfigTrust(bytes.NewReader(raw))
	if e != nil || policy.RootKeyID != r.state.KeyID || policy.ScopeNode != "" && policy.ScopeNode != r.node {
		return v2.ErrConfigTrust
	}
	r.verifier.setPolicy(&policy)
	return nil
}

// UpdateTrust is an offline, explicitly confirmed administrator operation. The
// caller supplies independently authenticated bytes/pin and actual purpose keys.
// The state lock excludes a running Agent; ordinary remote configs cannot call it.
func (r *Receiver) UpdateTrust(policy v2.ConfigTrustPolicy, expected uint64, prohibited []ed25519.PublicKey, now time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e := r.checkProtection(); e != nil {
		return e
	}
	if r.fence == nil || len(prohibited) == 0 || r.verifier.epoch() != expected {
		return v2.ErrConfigTrust
	}
	old := r.verifier.policy()
	if e := v2.ValidateConfigTrustUpdate(old, policy, r.verifier.pinned, r.node); e != nil {
		return e
	}
	for _, key := range policy.Keys {
		pub, _ := key.Public()
		for _, other := range prohibited {
			if len(other) != 32 || pub.Equal(other) {
				return v2.ErrConfigTrust
			}
		}
	}
	raw, e := json.Marshal(policy)
	if e != nil || len(raw) > v2.MaxConfigTrustBytes {
		return v2.ErrConfigTrust
	}
	copy, e := v2.DecodeConfigTrust(bytes.NewReader(raw))
	if e != nil {
		return e
	}
	// Reverify retained candidate/active as exact history before committing the
	// new authority. Revoked/retired keys cannot continue runtime authorization.
	verifyStored := func(b []byte, revision uint64, at int64) error {
		if revision == 0 {
			return nil
		}
		envelope, e := v2.DecodeSignedConfig(bytes.NewReader(b))
		if e != nil {
			return e
		}
		_, e = copy.Verify(envelope, r.node, revision-1, time.Unix(at, 0), true)
		return e
	}
	if e = verifyStored(r.state.Envelope, r.state.Revision, r.state.AcceptedAt); e != nil {
		return e
	}
	if r.active != nil {
		if e = verifyStored(r.active.Envelope, r.active.Revision, r.active.ActivatedAt); e != nil {
			return e
		}
	}
	if now.Unix() < r.state.AcceptedAt {
		return v2.ErrConfigTrust
	}
	if e = r.writeProtected("trust.json", raw); e != nil {
		r.poison()
		return e
	}
	r.verifier.setPolicy(&copy)
	return nil
}
func (r *Receiver) TrustStatus() (uint64, string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e := r.checkProtection(); e != nil {
		return 0, "", e
	}
	if p := r.verifier.policy(); p != nil {
		return p.Generation, p.ActiveKeyID(), nil
	}
	return 0, v2.ConfigSigningKeyID(r.verifier.pinned), nil
}
