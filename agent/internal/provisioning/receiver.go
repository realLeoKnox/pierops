package provisioning

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/komari-monitor/komari-agent/internal/mtlstransport"
	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
)

// Receiver persists accepted candidates. Only explicitly fenced active mode
// exposes a verified monitoring overlay; capabilities always stay advisory.
// A dedicated private directory and an independently pinned key are mandatory.
type Receiver struct {
	mu              sync.Mutex
	disk            *diskStore
	verifier        *Verifier
	node            string
	state           acceptedState
	closed          bool
	fence           *agentFence
	active          *activeState
	applyFailed     bool
	historyRecovery bool
	recoveryMu      sync.Mutex
}

type acceptedState struct {
	Guarded    bool            `json:"guarded,omitempty"`
	Version    int             `json:"version"`
	Node       string          `json:"node"`
	KeyID      string          `json:"key_id"`
	Revision   uint64          `json:"revision"`
	AcceptedAt int64           `json:"accepted_at"`
	Envelope   json.RawMessage `json:"envelope"`
}

// OpenReceiver never initializes missing state. InitializeReceiver is a separate,
// explicit bootstrap operation; normal restarts must fail on missing state.
func OpenReceiver(dir, node string, verifier *Verifier, now time.Time) (*Receiver, error) {
	return openReceiver(dir, node, verifier, now, false, false)
}

func InitializeReceiver(dir, node string, verifier *Verifier, now time.Time) (*Receiver, error) {
	return openReceiver(dir, node, verifier, now, true, false)
}

func openReceiver(dir, node string, verifier *Verifier, now time.Time, initialize, guarded bool) (*Receiver, error) {
	// Reuse protocol validation without trusting any remote UUID.
	p := v2.ConfigProposal{SchemaVersion: 1, NodeUUID: node, Revision: 1, IssuedAt: now.Unix(), ExpiresAt: now.Add(time.Minute).Unix(), Monitoring: v2.MonitoringConfig{ReportIntervalSeconds: 1, BasicInfoMinutes: 1}}
	if verifier == nil {
		return nil, errors.New("configuration trust unavailable")
	}
	if err := p.ValidateFor(node, 0, now); err != nil {
		return nil, err
	}
	d, err := openDiskStore(dir)
	if err != nil {
		return nil, err
	}
	r := &Receiver{disk: d, verifier: verifier.clone(), node: node}
	ok := false
	defer func() {
		if !ok {
			d.close()
		}
	}()
	raw, err := d.read("accepted.json")
	if initialize {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("configuration state already exists or is unsafe")
		}
		// Reject foreign state, crash debris and accidental identity-directory reuse.
		entries, e := d.root.Open(".")
		if e != nil {
			return nil, e
		}
		names, e := entries.ReadDir(-1)
		entries.Close()
		if e != nil {
			return nil, e
		}
		for _, name := range names {
			if name.Name() != ".configuration.lock" {
				return nil, errors.New("configuration directory is not empty")
			}
		}
		r.state = acceptedState{Guarded: guarded, Version: 1, Node: node, KeyID: v2.ConfigSigningKeyID(verifier.pinned)}
		raw, err = json.Marshal(r.state)
		if err == nil {
			err = d.write("accepted.json", raw)
		}
	} else if err == nil {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		err = dec.Decode(&r.state)
		canonical, e := json.Marshal(r.state)
		if err == nil && (e != nil || !bytes.Equal(raw, canonical)) {
			err = errors.New("noncanonical configuration state")
		}
	}
	if err != nil {
		return nil, err
	}
	if r.state.Guarded != guarded {
		return nil, errors.New("configuration external fence required")
	}
	if err = r.loadTrust(); err != nil {
		return nil, err
	}
	if err = r.validateStored(now); err != nil {
		return nil, err
	}
	ok = true
	return r, nil
}

func (r *Receiver) validateStored(now time.Time) error {
	s := r.state
	if s.Version != 1 || s.Node != r.node || s.KeyID != v2.ConfigSigningKeyID(r.verifier.pinned) {
		return errors.New("configuration state binding mismatch")
	}
	if s.Revision == 0 {
		if s.AcceptedAt != 0 || len(s.Envelope) != 0 && string(s.Envelope) != "null" {
			return errors.New("invalid initial configuration state")
		}
		return nil
	}
	if s.AcceptedAt > now.Unix() {
		return errors.New("configuration clock rollback")
	}
	e, err := v2.DecodeSignedConfig(bytes.NewReader(s.Envelope))
	if err != nil {
		return err
	}
	_, err = r.verifier.verify(e, r.node, s.Revision-1, time.Unix(s.AcceptedAt, 0), true)
	return err
}

func (r *Receiver) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.poison()
}

// Accept verifies against the durable watermark and computes a fresh local
// policy intersection. Errors never return a successful preview. A disk error
// poisons the receiver, requiring reopen to resolve an uncertain rename/fsync.
func (r *Receiver) Accept(raw io.Reader, local, supported []string, now time.Time) (Preview, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.checkProtection(); err != nil {
		return Preview{}, err
	}
	b, err := io.ReadAll(io.LimitReader(raw, v2.MaxSignedConfigBytes+1))
	if err != nil {
		return Preview{}, err
	}
	if now.Unix() < r.state.AcceptedAt {
		return Preview{}, errors.New("configuration clock rollback")
	}
	preview, err := r.verifier.VerifyAndPlan(bytes.NewReader(b), r.node, r.state.Revision, local, supported, now)
	if err != nil {
		return Preview{}, err
	}
	return r.commitCandidate(b, preview, now)
}

// commitCandidate requires r.mu held; no caller observes success before fsync.
func (r *Receiver) commitCandidate(b []byte, preview Preview, now time.Time) (Preview, error) {
	next := acceptedState{Guarded: r.state.Guarded, Version: 1, Node: r.node, KeyID: r.state.KeyID, Revision: preview.Revision, AcceptedAt: now.Unix(), Envelope: b}
	encoded, err := json.Marshal(next)
	if err == nil {
		err = r.writeProtected("accepted.json", encoded)
	}
	if err != nil {
		r.poison()
		return Preview{}, err
	}
	r.state = next
	preview.Mode = "accepted_candidate_only"
	return preview, nil
}

// Current rechecks validity and today's local limits. Expiration prevents use
// but does not erase the durable revision, so a later valid successor can land.
func (r *Receiver) Current(local, supported []string, now time.Time) (Preview, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.checkProtection(); err != nil {
		return Preview{}, err
	}
	if r.state.Revision == 0 {
		return Preview{}, errors.New("no accepted configuration")
	}
	if now.Unix() < r.state.AcceptedAt {
		return Preview{}, errors.New("configuration clock rollback")
	}
	p, err := r.verifier.VerifyAndPlan(bytes.NewReader(r.state.Envelope), r.node, r.state.Revision-1, local, supported, now)
	if err == nil {
		p.Mode = "accepted_candidate_only"
	}
	return p, err
}

// Pull uses only the concrete existing mTLS transport: no generic client,
// caller-selected route, credentials, redirects, legacy fallback or query.
func (r *Receiver) Pull(ctx context.Context, transport *mtlstransport.Client, local, supported []string) (Preview, error) {
	if transport == nil || transport.Metadata().NodeUUID != r.node {
		return Preview{}, errors.New("configuration transport identity mismatch")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, transport.URL("/api/agent/config"), nil)
	if err != nil {
		return Preview{}, err
	}
	res, err := transport.HTTPClient(15 * time.Second).Do(req)
	if err != nil {
		return Preview{}, errors.New("configuration pull failed")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return Preview{}, errors.New("configuration pull unavailable")
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, v2.MaxSignedConfigBytes+1))
	if err != nil {
		return Preview{}, errors.New("configuration response incomplete")
	}
	if err = ctx.Err(); err != nil {
		return Preview{}, err
	}
	// Validate time after the entire bounded response, not before a slow body.
	return r.Accept(bytes.NewReader(raw), local, supported, time.Now().UTC())
}
