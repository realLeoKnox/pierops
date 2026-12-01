package provisioning

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/komari-monitor/komari-agent/internal/mtlstransport"
	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
)

type recoveryProgress struct {
	Version     int                      `json:"version"`
	Node        string                   `json:"node"`
	TrustDigest string                   `json:"trust_digest"`
	Request     v2.ConfigRecoveryRequest `json:"request"`
	Started     int64                    `json:"started"`
	Updated     int64                    `json:"updated"`
	Attempts    int                      `json:"attempts"`
	Bytes       int                      `json:"bytes"`
	Pages       []string                 `json:"pages"`
	Complete    bool                     `json:"complete"`
}

func (r *Receiver) trustDigest() string {
	if p := r.verifier.policy(); p != nil {
		return v2.ConfigTrustDigest(*p)
	}
	return r.state.KeyID
}
func recoveryPageName(digest string) string { return "recovery-page-" + digest + ".json" }
func (r *Receiver) saveRecovery(p recoveryProgress) error {
	raw, e := json.Marshal(p)
	if e != nil || len(raw) > maxStateBytes {
		return v2.ErrConfigRecovery
	}
	if e = r.writeProtected("recovery.json", raw); e != nil {
		r.poison()
	}
	return e
}
func (r *Receiver) recoveryState(now time.Time) (recoveryProgress, error) {
	raw, e := r.disk.read("recovery.json")
	if e != nil {
		return recoveryProgress{}, e
	}
	var p recoveryProgress
	if decodeCanonical(raw, &p) != nil || p.Version != 1 || p.Node != r.node || p.TrustDigest != r.trustDigest() || p.Started <= 0 || p.Updated < p.Started || now.Unix() < p.Updated || p.Attempts < 0 || p.Attempts > v2.MaxConfigRecoveryAttempts || p.Bytes < 0 || p.Bytes > v2.MaxConfigRecoveryBytes || p.Pages == nil || len(p.Pages) > v2.MaxConfigRecoveryRevisions/v2.MaxConfigSyncRevisions {
		return p, v2.ErrConfigRecovery
	}
	return p, nil
}
func (r *Receiver) newRecovery(now time.Time) recoveryProgress {
	anchor := ""
	if r.state.Revision > 0 {
		e, _ := v2.DecodeSignedConfig(bytes.NewReader(r.state.Envelope))
		anchor = v2.ConfigEnvelopeDigest(e)
	}
	return recoveryProgress{Version: 1, Node: r.node, TrustDigest: r.trustDigest(), Request: v2.ConfigRecoveryRequest{Version: 1, BaseRevision: r.state.Revision, AnchorDigest: anchor, TrustGeneration: r.verifier.epoch(), Cursor: r.state.Revision, CursorDigest: anchor}, Started: now.Unix(), Updated: now.Unix(), Pages: []string{}}
}

// replayRecovery rechecks every original page after restart and before any
// continuation or final commit. Metadata is externally fenced; page blobs are
// immutable evidence addressed by full digest, never runtime configurations.
func (r *Receiver) replayRecovery(p recoveryProgress, now time.Time) (v2.ConfigRecoveryRequest, v2.SignedConfig, error) {
	q := p.Request
	q.TargetRevision = 0
	q.TargetDigest = ""
	q.HistoryDigest = ""
	q.Cursor = q.BaseRevision
	q.CursorDigest = q.AnchorDigest
	if q.Validate() != nil {
		return q, v2.SignedConfig{}, v2.ErrConfigRecovery
	}
	if r.state.Revision != q.BaseRevision {
		return q, v2.SignedConfig{}, v2.ErrConfigRecovery
	}
	if q.BaseRevision > 0 {
		e, _ := v2.DecodeSignedConfig(bytes.NewReader(r.state.Envelope))
		if v2.ConfigEnvelopeDigest(e) != q.AnchorDigest {
			return q, v2.SignedConfig{}, v2.ErrConfigRecovery
		}
	}
	h := v2.NewConfigHistoryHash()
	total := 0
	var final v2.SignedConfig
	for i, digest := range p.Pages {
		if !isDigest(digest) {
			return q, final, v2.ErrConfigRecovery
		}
		raw, e := r.disk.read(recoveryPageName(digest))
		if e != nil {
			return q, final, e
		}
		total += len(raw)
		if total > v2.MaxConfigRecoveryBytes {
			return q, final, v2.ErrConfigRecovery
		}
		if rawDigest(raw) != digest {
			return q, final, v2.ErrConfigRecovery
		}
		page, e := v2.DecodeConfigRecoveryPage(bytes.NewReader(raw))
		if e != nil || page.Match(q, r.node) != nil {
			return q, final, v2.ErrConfigRecovery
		}
		if _, e = v2.VerifyConfigHistory(page.Page, r.node, q.Cursor, now, func(e v2.SignedConfig, base uint64, at time.Time, hist bool) (v2.ConfigProposal, error) {
			return r.verifier.verify(e, r.node, base, at, hist)
		}); e != nil {
			return q, final, e
		}
		for j, e := range page.Page.Configs {
			if i > 0 && j == 0 {
				continue
			}
			v2.WriteConfigHistory(h, e)
		}
		final = page.Page.Configs[len(page.Page.Configs)-1]
		q.TargetRevision = page.TargetRevision
		q.TargetDigest = page.TargetDigest
		q.HistoryDigest = page.HistoryDigest
		q.Cursor = page.Page.HeadRevision
		q.CursorDigest = v2.ConfigEnvelopeDigest(final)
		if q.Cursor == q.TargetRevision && (i != len(p.Pages)-1 || q.CursorDigest != q.TargetDigest || v2.ConfigHistoryHash(h) != q.HistoryDigest) {
			return q, final, v2.ErrConfigRecovery
		}
	}
	if total != p.Bytes || q != p.Request {
		return q, final, v2.ErrConfigRecovery
	}
	return q, final, nil
}
func rawDigest(raw []byte) string { sum := sha256.Sum256(raw); return hex.EncodeToString(sum[:]) }

// RecoveryRequest charges one durable attempt BEFORE network I/O, so outages,
// crashes and restarts cannot grant an unbounded retry budget. A verified page
// refunds only its own attempt; earlier failures remain charged across pages.
func (r *Receiver) RecoveryRequest(now time.Time) (v2.ConfigRecoveryRequest, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e := r.checkProtection(); e != nil {
		return v2.ConfigRecoveryRequest{}, e
	}
	if r.fence == nil || now.Unix() < r.state.AcceptedAt {
		return v2.ConfigRecoveryRequest{}, v2.ErrConfigRecovery
	}
	p, e := r.recoveryState(now)
	var obsolete []string
	if errors.Is(e, os.ErrNotExist) {
		obsolete = append(obsolete, p.Pages...)
		p = r.newRecovery(now)
	} else if e != nil {
		return p.Request, e
	}
	if p.Complete {
		if r.state.Revision != p.Request.TargetRevision {
			return p.Request, v2.ErrConfigRecovery
		}
		p = r.newRecovery(now)
	} else if p.Request.TargetRevision > 0 && r.state.Revision == p.Request.TargetRevision {
		envelope, _ := v2.DecodeSignedConfig(bytes.NewReader(r.state.Envelope))
		if v2.ConfigEnvelopeDigest(envelope) != p.Request.TargetDigest {
			return p.Request, v2.ErrConfigRecovery
		}
		// Candidate commit survived but progress completion did not. The same
		// independently fenced target is already durable; never accept it again.
		p.Complete = true
		p.Updated = now.Unix()
		return p.Request, r.saveRecovery(p)
	}
	if now.Unix()-p.Started > v2.MaxConfigRecoverySeconds || p.Attempts >= v2.MaxConfigRecoveryAttempts {
		return p.Request, v2.ErrConfigRecovery
	}
	if _, _, e = r.replayRecovery(p, now); e != nil {
		return p.Request, e
	}
	p.Attempts++
	p.Updated = now.Unix()
	err := r.saveRecovery(p)
	if err == nil {
		r.cleanupRecoveryPages(obsolete)
	}
	return p.Request, err
}

func (r *Receiver) AcceptRecovery(raw []byte, local, supported []string, now time.Time) (Preview, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	fail := func(e error) (Preview, bool, error) { return Preview{}, false, e }
	if e := r.checkProtection(); e != nil {
		return fail(e)
	}
	p, e := r.recoveryState(now)
	if e != nil {
		return fail(e)
	}
	if p.Complete || p.Attempts == 0 || now.Unix()-p.Started > v2.MaxConfigRecoverySeconds || len(raw) > v2.MaxConfigRecoveryPageBytes || p.Bytes+len(raw) > v2.MaxConfigRecoveryBytes {
		return fail(v2.ErrConfigRecovery)
	}
	q, _, e := r.replayRecovery(p, now)
	if e != nil {
		return fail(e)
	}
	page, e := v2.DecodeConfigRecoveryPage(bytes.NewReader(raw))
	if e != nil || page.Match(q, r.node) != nil {
		return fail(v2.ErrConfigRecovery)
	}
	if _, e = v2.VerifyConfigHistory(page.Page, r.node, q.Cursor, now, func(e v2.SignedConfig, b uint64, at time.Time, hist bool) (v2.ConfigProposal, error) {
		return r.verifier.verify(e, r.node, b, at, hist)
	}); e != nil {
		return fail(e)
	}
	digest := rawDigest(raw)
	name := recoveryPageName(digest)
	if old, e := r.disk.read(name); e == nil {
		if !bytes.Equal(old, raw) {
			return fail(v2.ErrConfigRecovery)
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return fail(e)
	} else if e = r.disk.write(name, raw); e != nil {
		r.poison()
		return fail(e)
	}
	p.Pages = append(p.Pages, digest)
	p.Bytes += len(raw)
	p.Attempts--
	p.Updated = now.Unix()
	p.Request.TargetRevision = page.TargetRevision
	p.Request.TargetDigest = page.TargetDigest
	p.Request.HistoryDigest = page.HistoryDigest
	p.Request.Cursor = page.Page.HeadRevision
	p.Request.CursorDigest = v2.ConfigEnvelopeDigest(page.Page.Configs[len(page.Page.Configs)-1])
	// Reverify full branch against target, including all persisted evidence.
	_, final, e := r.replayRecovery(p, now)
	if e != nil {
		return fail(e)
	}
	if e = r.saveRecovery(p); e != nil {
		return fail(e)
	}
	if p.Request.Cursor != p.Request.TargetRevision {
		return Preview{}, false, nil
	}
	proposal, e := r.verifier.verify(final, r.node, p.Request.TargetRevision-1, now, false)
	if e != nil {
		return fail(e)
	}
	preview, e := Plan(r.node, proposal.BaseRevision, proposal, local, supported, now)
	if e != nil {
		return fail(e)
	}
	preview.SignatureVerified = true
	preview.Mode = "accepted_candidate_only"
	envelope, _ := json.Marshal(final)
	result, e := r.commitCandidate(envelope, preview, now)
	if e != nil {
		return fail(e)
	}
	p.Complete = true
	p.Updated = now.Unix()
	if e = r.saveRecovery(p); e != nil {
		return fail(e)
	}
	r.historyRecovery = false
	return result, true, nil
}

func (r *Receiver) PullRecovery(ctx context.Context, transport *mtlstransport.Client, local, supported []string) (Preview, error) {
	r.recoveryMu.Lock()
	defer r.recoveryMu.Unlock()
	if transport == nil || transport.Metadata().NodeUUID != r.node {
		return Preview{}, v2.ErrConfigRecovery
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	for i := 0; i < 16; i++ {
		q, e := r.RecoveryRequest(time.Now().UTC())
		if e != nil {
			return Preview{}, e
		}
		if q.TargetRevision > 0 && q.Cursor == q.TargetRevision {
			return Preview{}, ErrHistoryRecoveryRequired
		}
		raw, _ := json.Marshal(q)
		req, e := http.NewRequestWithContext(ctx, http.MethodPost, transport.URL("/api/agent/config/recovery"), bytes.NewReader(raw))
		if e != nil {
			return Preview{}, e
		}
		req.Header.Set("Content-Type", "application/json")
		res, e := transport.HTTPClient(15 * time.Second).Do(req)
		if e != nil {
			return Preview{}, ErrHistoryRecoveryRequired
		}
		body, e := io.ReadAll(io.LimitReader(res.Body, v2.MaxConfigRecoveryPageBytes+1))
		res.Body.Close()
		if e != nil || res.StatusCode != 200 || ctx.Err() != nil {
			return Preview{}, ErrHistoryRecoveryRequired
		}
		preview, done, e := r.AcceptRecovery(body, local, supported, time.Now().UTC())
		if e != nil {
			return Preview{}, e
		}
		if done {
			return preview, nil
		}
	}
	return Preview{}, ErrHistoryRecoveryRequired
}

// Remove only exact page blobs named by the previous protected manifest, after
// its references have been durably replaced. Never scan/remove unrelated files.
func (r *Receiver) cleanupRecoveryPages(pages []string) {
	for _, digest := range pages {
		if !isDigest(digest) {
			continue
		}
		name := recoveryPageName(digest)
		raw, e := r.disk.read(name)
		if e == nil && rawDigest(raw) == digest {
			_ = r.disk.root.Remove(name)
		}
	}
	_ = r.disk.syncDir(".")
}
