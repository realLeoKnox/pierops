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
	"strconv"
	"time"

	"github.com/komari-monitor/komari-agent/internal/mtlstransport"
	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
)

var ErrHistoryRecoveryRequired = errors.New("configuration history requires controlled recovery")

// CandidateStatus reports local durable acceptance only, never application.
// It is not an authenticated remote ACK or runtime capability statement.
type CandidateStatus struct {
	Mode     string `json:"mode"`
	Revision uint64 `json:"revision"`
	Digest   string `json:"digest"`
}

func (r *Receiver) Status() (CandidateStatus, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.checkProtection(); err != nil {
		return CandidateStatus{}, err
	}
	status := CandidateStatus{Mode: "no_candidate", Revision: r.state.Revision}
	if r.state.Revision > 0 {
		sum := sha256.Sum256(r.state.Envelope)
		status.Mode = "accepted_candidate_only"
		status.Digest = hex.EncodeToString(sum[:])
	}
	return status, nil
}

// AcceptSync commits only the final live candidate after checking every signed
// revision and the exact durable anchor. Failure leaves the original watermark.
// Equal-head retries verify the anchor and recompute policy without a disk write.
func (r *Receiver) AcceptSync(raw io.Reader, local, supported []string, now time.Time) (Preview, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.checkProtection(); err != nil {
		return Preview{}, err
	}
	if now.Unix() < r.state.AcceptedAt {
		return Preview{}, errors.New("configuration clock rollback")
	}
	batch, err := v2.DecodeConfigSync(raw)
	if err != nil {
		return Preview{}, err
	}
	proposal, err := v2.VerifyConfigSync(batch, r.node, r.state.Revision, now, r.verifier.pinned)
	if err != nil {
		return Preview{}, err
	}
	if r.state.Revision > 0 {
		anchor, err := json.Marshal(batch.Configs[0])
		if err != nil || !bytes.Equal(anchor, r.state.Envelope) {
			return Preview{}, errors.New("configuration anchor mismatch")
		}
	}
	preview, err := Plan(r.node, proposal.BaseRevision, proposal, local, supported, now)
	if err != nil {
		return Preview{}, err
	}
	preview.SignatureVerified = true
	preview.Mode = "accepted_candidate_only"
	if batch.HeadRevision == r.state.Revision {
		r.historyRecovery = false
		return preview, nil
	}
	envelope, err := json.Marshal(batch.Configs[len(batch.Configs)-1])
	if err != nil {
		return Preview{}, err
	}
	result, err := r.commitCandidate(envelope, preview, now)
	if err == nil {
		r.historyRecovery = false
	}
	return result, err
}

// PullSync performs one bounded recovery request. The durable watermark is
// snapshotted before network IO and rechecked by AcceptSync before commit.
func (r *Receiver) PullSync(ctx context.Context, transport *mtlstransport.Client, local, supported []string) (Preview, error) {
	if transport == nil || transport.Metadata().NodeUUID != r.node {
		return Preview{}, errors.New("configuration transport identity mismatch")
	}
	status, err := r.Status()
	if err != nil {
		return Preview{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, transport.URL("/api/agent/config/sync"), nil)
	if err != nil {
		return Preview{}, err
	}
	req.Header.Set("X-PierOps-Config-Revision", strconv.FormatUint(status.Revision, 10))
	res, err := transport.HTTPClient(15 * time.Second).Do(req)
	if err != nil {
		return Preview{}, errors.New("configuration sync failed")
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusConflict {
		r.mu.Lock()
		if !r.closed && r.state.Revision == status.Revision {
			r.historyRecovery = true
		}
		r.mu.Unlock()
		return Preview{}, ErrHistoryRecoveryRequired
	}
	if res.StatusCode != http.StatusOK {
		return Preview{}, errors.New("configuration sync unavailable")
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, v2.MaxConfigSyncBytes+1))
	if err != nil {
		return Preview{}, errors.New("configuration sync incomplete")
	}
	if err = ctx.Err(); err != nil {
		return Preview{}, err
	}
	return r.AcceptSync(bytes.NewReader(raw), local, supported, time.Now().UTC())
}
