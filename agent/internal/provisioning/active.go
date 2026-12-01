package provisioning

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
)

type agentFence struct {
	disk  *diskStore
	state fenceState
}
type fenceState struct {
	Version  int              `json:"version"`
	Node     string           `json:"node"`
	Key      string           `json:"key"`
	Sequence uint64           `json:"sequence"`
	Digest   string           `json:"digest"`
	Pending  string           `json:"pending,omitempty"`
	Reviews  []RecoveryReview `json:"recovery_reviews,omitempty"`
}
type activeState struct {
	Version     int             `json:"version"`
	Revision    uint64          `json:"revision"`
	ActivatedAt int64           `json:"activated_at"`
	Envelope    json.RawMessage `json:"envelope"`
}

// OpenProtectedReceiver requires separately retained, explicitly initialized
// candidate and external watermark directories. A pending old state is never
// silently discarded. Root restoring both directories remains outside scope.
func OpenProtectedReceiver(dir, fence, node string, verifier *Verifier, now time.Time, initialize bool) (*Receiver, error) {
	return openProtectedReceiver(dir, fence, node, verifier, now, initialize, true)
}

// Administrative operations never silently repair a previous pending operation.
// Use read-only config-check and explicitly reviewed config-recover first.
func OpenProtectedReceiverForAdministration(dir, fence, node string, verifier *Verifier, now time.Time) (*Receiver, error) {
	return openProtectedReceiver(dir, fence, node, verifier, now, false, false)
}
func openProtectedReceiver(dir, fence, node string, verifier *Verifier, now time.Time, initialize, allowForward bool) (*Receiver, error) {
	a, e := filepath.EvalSymlinks(dir)
	if e != nil {
		return nil, e
	}
	b, e := filepath.EvalSymlinks(fence)
	if e != nil {
		return nil, e
	}
	contains := func(a, b string) bool {
		r, e := filepath.Rel(a, b)
		return e != nil || r == "." || r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator))
	}
	if contains(a, b) || contains(b, a) {
		return nil, errors.New("independent agent fence required")
	}
	f, e := openDiskStore(fence)
	if e != nil {
		return nil, e
	}
	ok := false
	defer func() {
		if !ok {
			f.close()
		}
	}()
	if initialize {
		file, e := f.root.Open(".")
		if e != nil {
			return nil, e
		}
		entries, e := file.ReadDir(-1)
		file.Close()
		if e != nil {
			return nil, e
		}
		for _, entry := range entries {
			if entry.Name() != ".configuration.lock" {
				return nil, errors.New("external fence is not empty")
			}
		}
	}
	r, e := openReceiver(dir, node, verifier, now, initialize, true)
	if e != nil {
		return nil, e
	}
	success := false
	defer func() {
		if !success {
			r.Close()
		}
	}()
	af := &agentFence{disk: f}
	r.fence = af
	// r now owns f, including failure cleanup.
	ok = true
	digest, e := r.stateDigest("", nil)
	if e != nil {
		return nil, e
	}
	if initialize {
		af.state = fenceState{Version: 1, Node: node, Key: r.state.KeyID, Digest: digest}
		if e = af.save(); e != nil {
			return nil, e
		}
	} else {
		raw, e := f.read("fence.json")
		if e != nil {
			return nil, e
		}
		if e = decodeCanonical(raw, &af.state); e != nil {
			return nil, e
		}
		s := af.state
		if len(s.Reviews) > 32 {
			return nil, errors.New("invalid recovery review history")
		}
		for _, review := range s.Reviews {
			if !validReview(review.Action, review.Reason, review.At) || !isDigest(review.Target) {
				return nil, errors.New("invalid recovery review")
			}
		}
		if s.Version != 1 || s.Node != node || s.Key != r.state.KeyID || !isDigest(s.Digest) || s.Pending != "" && !isDigest(s.Pending) {
			return nil, errors.New("agent fence binding invalid")
		}
		if s.Pending != "" {
			if !allowForward {
				return nil, errors.New("explicit forward recovery required before administration")
			}
			if s.Sequence == math.MaxUint64 {
				return nil, errors.New("agent fence sequence exhausted")
			}
			if digest != s.Pending {
				return nil, errors.New("agent fence recovery required")
			}
			af.state.Digest = s.Pending
			af.state.Pending = ""
			af.state.Sequence++
			if e = af.save(); e != nil {
				return nil, e
			}
		} else if digest != s.Digest {
			return nil, errors.New("agent configuration rollback detected")
		}
	}
	raw, e := r.disk.read("active.json")
	if e == nil {
		var a activeState
		if e = decodeCanonical(raw, &a); e != nil {
			return nil, e
		}
		r.active = &a
		if _, e = r.validateActive(now, false, nil, nil); e != nil {
			return nil, e
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return nil, e
	}
	success = true
	return r, nil
}
func decodeCanonical(raw []byte, out any) error {
	if e := json.Unmarshal(raw, out); e != nil {
		return e
	}
	b, e := json.Marshal(out)
	if e != nil || !bytes.Equal(raw, b) {
		return errors.New("noncanonical protected state")
	}
	return nil
}
func isDigest(s string) bool {
	b, e := hex.DecodeString(s)
	return e == nil && len(b) == 32 && strings.ToLower(s) == s
}
func (f *agentFence) save() error {
	b, e := json.Marshal(f.state)
	if e != nil {
		return e
	}
	return f.disk.write("fence.json", b)
}
func (r *Receiver) stateDigest(replace string, data []byte) (string, error) {
	h := sha256.New()
	for _, name := range []string{"accepted.json", "active.json", "trust.json", "recovery.json"} {
		b, e := r.disk.read(name)
		if (name == "trust.json" || name == "recovery.json") && name != replace && errors.Is(e, os.ErrNotExist) {
			continue
		}
		if name == replace {
			b = data
			e = nil
		}
		if errors.Is(e, os.ErrNotExist) && name == "active.json" {
			b = nil
			e = nil
		}
		if e != nil {
			return "", e
		}
		h.Write([]byte(name))
		h.Write([]byte{0})
		h.Write(b)
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
func (r *Receiver) poison() {
	if !r.closed {
		r.closed = true
		r.disk.close()
		if r.fence != nil {
			r.fence.disk.close()
		}
	}
}
func (r *Receiver) checkProtection() error {
	if r.closed {
		return errors.New("configuration receiver closed")
	}
	if r.fence == nil {
		return nil
	}
	// Re-read the external file as well: deleted/replaced directories and old
	// files must not pass merely because an in-memory digest still matches.
	raw, e := r.fence.disk.read("fence.json")
	want, _ := json.Marshal(r.fence.state)
	digest, de := r.stateDigest("", nil)
	path, pe := os.Stat(r.disk.root.Name())
	pinned, pie := r.disk.root.Stat(".")
	fp, fe := os.Stat(r.fence.disk.root.Name())
	fpin, fie := r.fence.disk.root.Stat(".")
	if e != nil || de != nil || !bytes.Equal(raw, want) || digest != r.fence.state.Digest || r.fence.state.Pending != "" || pe != nil || pie != nil || path.Mode().Perm()&0077 != 0 || !os.SameFile(path, pinned) || fe != nil || fie != nil || fp.Mode().Perm()&0077 != 0 || !os.SameFile(fp, fpin) {
		r.poison()
		return errors.New("configuration protection recovery required")
	}
	return nil
}
func (r *Receiver) writeProtected(name string, data []byte) error {
	if e := r.checkProtection(); e != nil {
		return e
	}
	if r.fence == nil {
		return r.disk.write(name, data)
	}
	digest, e := r.stateDigest(name, data)
	if e != nil {
		return e
	}
	if r.fence.state.Sequence == math.MaxUint64 {
		return errors.New("agent fence sequence exhausted")
	}
	r.fence.state.Pending = digest
	if e = r.fence.save(); e != nil {
		return e
	}
	if e = r.disk.write(name, data); e != nil {
		return e
	}
	r.fence.state.Digest = digest
	r.fence.state.Pending = ""
	r.fence.state.Sequence++
	return r.fence.save()
}
func (r *Receiver) validateActive(now time.Time, live bool, local, supported []string) (Preview, error) {
	a := r.active
	if a == nil {
		return Preview{}, errors.New("no active configuration")
	}
	if a.Version != 1 || a.Revision == 0 || a.Revision > r.state.Revision || a.ActivatedAt > now.Unix() {
		return Preview{}, errors.New("invalid active configuration binding")
	}
	at := time.Unix(a.ActivatedAt, 0)
	if live {
		at = now
	}
	envelope, e := v2.DecodeSignedConfig(bytes.NewReader(a.Envelope))
	if e != nil {
		return Preview{}, e
	}
	proposal, e := r.verifier.verify(envelope, r.node, a.Revision-1, at, !live)
	if e != nil {
		return Preview{}, e
	}
	p, e := Plan(r.node, a.Revision-1, proposal, local, supported, at)
	if e == nil && a.Revision == r.state.Revision && !bytes.Equal(a.Envelope, r.state.Envelope) {
		e = errors.New("active candidate mismatch")
	}
	return p, e
}

// Activate persists only a verified monitoring overlay, never capabilities.
// Durable active commit precedes runtime visibility. Restart revalidates it.
func (r *Receiver) Activate(local, supported []string, now time.Time) (err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	defer func() { r.applyFailed = err != nil }()
	if e := r.checkProtection(); e != nil {
		return e
	}
	if r.fence == nil {
		return errors.New("active mode requires external fence")
	}
	if r.state.Revision == 0 {
		return nil
	}
	if now.Unix() < r.state.AcceptedAt {
		return errors.New("configuration clock rollback")
	}
	if _, e := r.verifier.VerifyAndPlan(bytes.NewReader(r.state.Envelope), r.node, r.state.Revision-1, local, supported, now); e != nil {
		return e
	}
	if r.active != nil && r.active.Revision == r.state.Revision {
		_, e := r.validateActive(now, true, local, supported)
		return e
	}
	a := activeState{Version: 1, Revision: r.state.Revision, ActivatedAt: now.Unix(), Envelope: r.state.Envelope}
	b, e := json.Marshal(a)
	if e == nil {
		e = r.writeProtected("active.json", b)
	}
	if e != nil {
		r.poison()
		return e
	}
	r.active = &a
	return nil
}

// Effective rechecks expiration and today's policy. Both monitoring parameters
// come from a single locked snapshot. Failure uses immutable local base values.
func (r *Receiver) Effective(base v2.MonitoringConfig, local, supported []string, now time.Time) (v2.MonitoringConfig, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e := r.checkProtection(); e != nil {
		return base, "recovery_required"
	}
	if now.Unix() < r.state.AcceptedAt {
		return base, "recovery_required"
	}
	if r.active == nil {
		return base, "local_base"
	}
	p, e := r.validateActive(now, true, local, supported)
	if e != nil {
		return base, "expired_or_invalid"
	}
	return p.Monitoring, "active"
}
