package provisioning

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/internal/access"
	"github.com/komari-monitor/komari/internal/pki"
	store "github.com/komari-monitor/komari/internal/provisioning"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	"github.com/komari-monitor/komari/web/api"
	enrollweb "github.com/komari-monitor/komari/web/enrollment"
)

type configurationReview struct {
	ActivityAudit   uint64
	Actor           string
	Node            string
	Proposal        v2.ConfigProposal
	TrustGeneration uint64
	KeyID           string
	Expires         int64
}

func (h *Handler) AdminContext(c *gin.Context) {
	headers(c)
	if !api.AuthorizeOperation(c, access.Manage, "") {
		return
	}
	if _, ok := ownerSession(c); !ok {
		return
	}
	release, ok := h.acquire(c)
	if !ok {
		return
	}
	defer release()
	node, e := pki.ValidateNodeUUID(c.Param("uuid"))
	if e != nil || c.Request.URL.RawQuery != "" || c.Request.URL.ForceQuery {
		c.Status(400)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	var out store.ConfigurationContext
	e = h.identity.WithConfigurationNode(ctx, node, func() error { var e error; out, e = h.store.ReviewContext(ctx, node); return e })
	if e != nil {
		respondError(c, e)
		return
	}
	api.RespondSuccess(c, out)
}
func (h *Handler) AdminPreview(c *gin.Context) {
	headers(c)
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, MaxPublishBytes)
	// Preview is unsigned and read-only; step-up is required at publish.
	release, ok := h.acquire(c)
	if !ok {
		return
	}
	defer release()
	if !enrollweb.AuthorizeAdminPreview(c) {
		return
	}
	meta, ok := ownerSession(c)
	if !ok {
		return
	}
	node, e := pki.ValidateNodeUUID(c.Param("uuid"))
	if e != nil || c.Request.URL.RawQuery != "" || c.Request.URL.ForceQuery {
		c.Status(400)
		return
	}
	var req struct {
		ConfirmUUID string            `json:"confirm_uuid"`
		Proposal    v2.ConfigProposal `json:"proposal"`
	}
	if strictBody(c, &req) != nil || req.ConfirmUUID != node || req.Proposal.NodeUUID != node {
		c.Status(400)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	var basis store.ConfigurationContext
	e = h.identity.WithConfigurationNode(ctx, node, func() error {
		if e := access.Default().Check(meta, access.Manage, node); e != nil {
			return e
		}
		var e error
		basis, e = h.store.ReviewContext(ctx, node)
		if e != nil {
			return e
		}
		_, e = store.Prepare(node, basis.Revision, req.Proposal, time.Now().UTC())
		return e
	})
	if e != nil {
		respondError(c, e)
		return
	}
	now := time.Now().Unix()
	deadline := min(now+120, req.Proposal.ExpiresAt)
	var nonce [32]byte
	if _, e = rand.Read(nonce[:]); e != nil {
		c.Status(503)
		return
	}
	id := base64.RawURLEncoding.EncodeToString(nonce[:])
	h.reviewMu.Lock()
	if h.reviews == nil {
		h.reviews = make(map[string]configurationReview)
	}
	for key, r := range h.reviews {
		if r.Expires <= now {
			delete(h.reviews, key)
		}
	}
	if len(h.reviews) >= 128 {
		h.reviewMu.Unlock()
		c.Status(503)
		return
	}
	// Deep copy JSON input before it becomes an immutable in-memory review.
	raw, _ := json.Marshal(req.Proposal)
	var proposal v2.ConfigProposal
	json.Unmarshal(raw, &proposal)
	activityAudit := uint64(0)
	if basis.Activity != nil {
		activityAudit = basis.Activity.AuditID
	}
	h.reviews[id] = configurationReview{ActivityAudit: activityAudit, Actor: meta.Principal.UserUUID, Node: node, Proposal: proposal, TrustGeneration: basis.TrustGeneration, KeyID: basis.SigningKeyID, Expires: deadline}
	h.reviewMu.Unlock()
	effective, blocked := []string{}, []string{}
	known := basis.Activity != nil && basis.Activity.Report.PolicyReported
	if known {
		local := v2.ConfigCapabilityNames(basis.Activity.Report.CapabilityMask)
		effective, blocked, _ = v2.PreviewConfigCapabilities(proposal.RequestedCapabilities, local, local)
	}
	api.RespondSuccess(c, gin.H{"local_policy_known": known, "effective_capabilities": effective, "blocked_capabilities": blocked, "mode": "unsigned_preview", "review_id": id, "review_expires_at": deadline, "basis": basis, "proposal": proposal, "capability_authorization": "advisory_only_never_authorization", "expiration_behavior": "local_base_after_expiry"})
}
func (h *Handler) AdminReviewedPublish(c *gin.Context) {
	headers(c)
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, MaxPublishBytes)
	release, ok := h.acquire(c)
	if !ok {
		return
	}
	defer release()
	if !enrollweb.AuthorizeAdminMutation(c) {
		return
	}
	meta, ok := ownerSession(c)
	if !ok {
		return
	}
	node, e := pki.ValidateNodeUUID(c.Param("uuid"))
	if e != nil || c.Request.URL.RawQuery != "" || c.Request.URL.ForceQuery {
		c.Status(400)
		return
	}
	var req struct {
		ConfirmUUID string `json:"confirm_uuid"`
		ReviewID    string `json:"review_id"`
	}
	if strictBody(c, &req) != nil || req.ConfirmUUID != node {
		c.Status(400)
		return
	}
	review, found := h.reviewFor(req.ReviewID, node, meta.Principal.UserUUID, time.Now().Unix())
	if !found {
		c.Status(409)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	var result store.Publication
	e = h.identity.WithConfigurationNode(ctx, node, func() error {
		if e := access.Default().Check(meta, access.Manage, node); e != nil {
			return e
		}
		var e error
		result, e = h.store.PublishReviewed(ctx, node, meta.Principal.UserUUID, c.GetHeader("Idempotency-Key"), review.Proposal, review.TrustGeneration, review.KeyID, review.Expires, review.ActivityAudit)
		return e
	})
	if e != nil {
		respondError(c, e)
		return
	}
	api.RespondSuccess(c, result)
}

func (h *Handler) reviewFor(id, node, actor string, now int64) (configurationReview, bool) {
	h.reviewMu.Lock()
	defer h.reviewMu.Unlock()
	r, ok := h.reviews[id]
	return r, ok && r.Node == node && r.Actor == actor && r.Expires > now
}
