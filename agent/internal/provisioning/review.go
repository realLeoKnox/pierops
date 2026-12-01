package provisioning

import (
	"encoding/json"
	"errors"
	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
	"os"
	"strings"
	"time"
)

type RecoveryReview struct {
	Action           string `json:"action"`
	Reason           string `json:"reason"`
	At               int64  `json:"at"`
	PreviousSequence uint64 `json:"previous_sequence"`
	Target           string `json:"target_digest"`
}
type RecoveryProgressDiagnosis struct {
	State      string `json:"state"`
	Target     uint64 `json:"target_revision"`
	Cursor     uint64 `json:"cursor"`
	Attempts   int    `json:"charged_attempts"`
	Bytes      int    `json:"bytes"`
	Pages      int    `json:"pages"`
	AgeSeconds int64  `json:"age_seconds"`
}
type RecoveryDiagnosis struct {
	Progress         *RecoveryProgressDiagnosis `json:"progress,omitempty"`
	Status           string                     `json:"status"`
	AcceptedRevision uint64                     `json:"accepted_revision"`
	TrustGeneration  uint64                     `json:"trust_generation"`
	RecoveryPresent  bool                       `json:"recovery_present"`
}

func validReview(action, reason string, at int64) bool {
	return (action == "finalize_forward" || action == "discard_progress") && strings.TrimSpace(reason) != "" && len(reason) <= 255 && at > 0
}

// InspectRuntime never initializes state and never finalizes pending I/O in
// check mode. Explicit recovery permits only the exact independently fenced
// forward target. Pending-old, missing state or unrelated snapshots fail closed.
func InspectRuntime(m RuntimeManifest, node string, now time.Time, recover bool, reason string) (RecoveryDiagnosis, error) {
	invalid := errors.New("protected configuration diagnosis or forward recovery rejected")
	var out RecoveryDiagnosis
	if m.FenceDirectory == "" {
		return out, invalid
	}
	v, e := LoadVerifier(m.KeyDirectory, m.PublicKeyFile, m.ExpectedKeyID)
	if e != nil {
		return out, invalid
	}
	f, e := openDiskStore(m.FenceDirectory)
	if e != nil {
		return out, invalid
	}
	defer f.close()
	r, e := openReceiver(m.StateDirectory, node, v, now, false, true)
	if e != nil {
		return out, invalid
	}
	defer r.Close()
	af := &agentFence{disk: f}
	raw, e := f.read("fence.json")
	if e != nil || decodeCanonical(raw, &af.state) != nil {
		return out, invalid
	}
	s := af.state
	if s.Version != 1 || s.Node != node || s.Key != r.state.KeyID || !isDigest(s.Digest) || s.Pending != "" && !isDigest(s.Pending) || len(s.Reviews) > 32 {
		return out, invalid
	}
	for _, review := range s.Reviews {
		if !validReview(review.Action, review.Reason, review.At) || !isDigest(review.Target) {
			return out, invalid
		}
	}
	digest, e := r.stateDigest("", nil)
	if e != nil {
		return out, invalid
	}
	out.AcceptedRevision = r.state.Revision
	out.TrustGeneration = r.verifier.epoch()
	if _, e = r.disk.read("recovery.json"); e == nil {
		out.RecoveryPresent = true
	} else if !errors.Is(e, os.ErrNotExist) {
		return out, invalid
	}
	switch {
	case s.Pending == "" && digest == s.Digest:
		out.Status = "clean"
	case s.Pending != "" && digest == s.Pending:
		out.Status = "pending_forward"
	case s.Pending != "" && digest == s.Digest:
		out.Status = "pending_old_review_required"
	default:
		out.Status = "inconsistent_review_required"
	}
	if out.RecoveryPresent && (digest == s.Digest || digest == s.Pending) {
		progressRaw, e := r.disk.read("recovery.json")
		var p recoveryProgress
		if e != nil || decodeCanonical(progressRaw, &p) != nil || p.Version != 1 || p.Node != node || p.Pages == nil || len(p.Pages) > v2.MaxConfigRecoveryRevisions/v2.MaxConfigSyncRevisions || p.Attempts < 0 || p.Attempts > v2.MaxConfigRecoveryAttempts || p.Bytes < 0 || p.Bytes > v2.MaxConfigRecoveryBytes {
			out.Progress = &RecoveryProgressDiagnosis{State: "progress_review_required"}
		} else {
			summary := &RecoveryProgressDiagnosis{State: "local_evidence_not_yet_verified", Target: p.Request.TargetRevision, Cursor: p.Request.Cursor, Attempts: p.Attempts, Bytes: p.Bytes, Pages: len(p.Pages), AgeSeconds: max(int64(0), now.Unix()-p.Started)}
			switch {
			case p.TrustDigest != r.trustDigest():
				summary.State = "trust_update_review_required"
			case now.Unix() < p.Updated:
				summary.State = "clock_review_required"
			case p.Complete:
				summary.State = "complete"
			case now.Unix()-p.Started > v2.MaxConfigRecoverySeconds || p.Attempts >= v2.MaxConfigRecoveryAttempts || p.Bytes >= v2.MaxConfigRecoveryBytes:
				summary.State = "budget_exhausted"
			case p.Request.TargetRevision > 0 && p.Request.Cursor == p.Request.TargetRevision:
				summary.State = "finalization_review_required"
			default:
				if _, _, e = r.replayRecovery(p, now); e != nil {
					summary.State = "evidence_review_required"
				} else {
					summary.State = "local_evidence_valid_remote_recheck_required"
				}
			}
			out.Progress = summary
		}
	}
	if !recover {
		return out, nil
	}
	if out.Status != "pending_forward" || !validReview("finalize_forward", reason, now.Unix()) || len(s.Reviews) >= 32 || s.Sequence == ^uint64(0) {
		return out, invalid
	}
	af.state.Reviews = append(af.state.Reviews, RecoveryReview{Action: "finalize_forward", Reason: reason, At: now.Unix(), PreviousSequence: s.Sequence, Target: digest})
	af.state.Digest = digest
	af.state.Pending = ""
	af.state.Sequence++
	if af.save() != nil {
		return out, invalid
	}
	out.Status = "forward_recovered"
	return out, nil
}

// DiscardRecovery abandons non-accepted progress only, with a separately pinned
// metadata digest and an audit retained in the protected fence. It cannot lower
// accepted/active/trust watermarks or repair an inconsistent fence.
func (r *Receiver) DiscardRecovery(expectedDigest, reason string, now time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e := r.checkProtection(); e != nil {
		return e
	}
	if r.fence == nil || len(r.fence.state.Reviews) >= 32 || !validReview("discard_progress", reason, now.Unix()) {
		return errors.New("offline progress review rejected")
	}
	raw, e := r.disk.read("recovery.json")
	if e != nil || rawDigest(raw) != expectedDigest {
		return errors.New("progress confirmation mismatch")
	}
	// A completed placeholder preserves the target watermark; a later request
	// starts from the actual accepted candidate. No evidence file is removed.
	var previous recoveryProgress
	_ = json.Unmarshal(raw, &previous)
	p := r.newRecovery(now)
	p.Complete = true
	p.Request.TargetRevision = r.state.Revision
	if r.state.Revision > 0 {
		p.Request.TargetDigest = rawDigest(r.state.Envelope)
	}
	r.fence.state.Reviews = append(r.fence.state.Reviews, RecoveryReview{Action: "discard_progress", Reason: reason, At: now.Unix(), PreviousSequence: r.fence.state.Sequence, Target: expectedDigest})
	// Persist review before changing progress; a crash may leave the old progress
	// blocked but cannot silently grant a fresh budget without a durable review.
	if e = r.fence.save(); e != nil {
		r.poison()
		return e
	}
	// Refresh protection's in-memory ledger and preserve its independently stored
	// digest. The normal pending/write/commit protocol binds the placeholder.
	b, _ := json.Marshal(p)
	if e = r.writeProtected("recovery.json", b); e != nil {
		r.poison()
	} else {
		r.cleanupRecoveryPages(previous.Pages)
	}
	return e
}
