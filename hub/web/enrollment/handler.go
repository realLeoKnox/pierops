// Package enrollment provides the Hub HTTP endpoints for P10.3 Node
// Enrollment (Agent bootstrap/redeem/recovery over verified HTTPS with strict
// rate/concurrency/body limits and uniform errors) and Admin Grant management.
package enrollment

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/internal/access"
	enrollsvc "github.com/komari-monitor/komari/internal/enrollment"
	"github.com/komari-monitor/komari/internal/pki"
	agent_runtime "github.com/komari-monitor/komari/web/agent"
	"github.com/komari-monitor/komari/web/api"
)

const (
	maxConcurrentAgentRequests = 16
	rateLimitWindow            = time.Minute
	rateLimitMaxPerIP          = 30
	requestTimeout             = 10 * time.Second
)

// Handler serves both the Agent-facing enrollment endpoints and the
// owner-only Admin enrollment management endpoints.
type Handler struct {
	svc     *enrollsvc.Service
	sem     chan struct{}
	rateMu  sync.Mutex
	buckets map[string][]time.Time
}

var (
	defaultHandlerMu sync.Mutex
	defaultHandler   *Handler
)

// DefaultHandler returns the process-wide Enrollment HTTP handler backed by
// the Hub database and `pki.DefaultService()`.
func DefaultHandler() (*Handler, error) {
	defaultHandlerMu.Lock()
	defer defaultHandlerMu.Unlock()
	if defaultHandler != nil {
		return defaultHandler, nil
	}
	svc, err := enrollsvc.NewService(dbcore.GetDBInstance(), pki.DefaultService(), agent_runtime.SigningPublicKeyInfo)
	if err != nil {
		return nil, err
	}
	defaultHandler = NewHandler(svc)
	return defaultHandler, nil
}

// NewHandler constructs an Enrollment HTTP handler (used directly by tests).
func NewHandler(svc *enrollsvc.Service) *Handler {
	return &Handler{
		svc:     svc,
		sem:     make(chan struct{}, maxConcurrentAgentRequests),
		buckets: make(map[string][]time.Time),
	}
}

func (h *Handler) acquireSlotAndRate(c *gin.Context) (release func(), ok bool) {
	ip := strings.TrimSpace(c.ClientIP())
	if ip == "" {
		ip = "unknown"
	}
	now := time.Now().UTC()

	h.rateMu.Lock()
	hist := h.buckets[ip]
	cutoff := now.Add(-rateLimitWindow)
	kept := hist[:0]
	for _, ts := range hist {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= rateLimitMaxPerIP {
		h.buckets[ip] = kept
		h.rateMu.Unlock()
		c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{"status": "error", "message": "enrollment rate limit exceeded"})
		return nil, false
	}
	kept = append(kept, now)
	h.buckets[ip] = kept
	h.rateMu.Unlock()

	select {
	case h.sem <- struct{}{}:
		return func() { <-h.sem }, true
	default:
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"status": "error", "message": "enrollment service busy"})
		return nil, false
	}
}

func decodeStrictJSON(c *gin.Context, dst any) error {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, enrollsvc.MaxEnrollmentBodyLen)
	dec := json.NewDecoder(c.Request.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("trailing JSON data prohibited")
	}
	return nil
}

// HandleBootstrap provides server-assigned `(node_uuid, trust_domain)` for a
// valid unconsumed token without consuming the grant.
func (h *Handler) HandleBootstrap(c *gin.Context) {
	if h == nil || h.svc == nil || !h.svc.Enabled() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"status": "error", "message": "enrollment is disabled"})
		return
	}
	release, ok := h.acquireSlotAndRate(c)
	if !ok {
		return
	}
	defer release()

	var req struct {
		Token string `json:"token"`
	}
	if err := decodeStrictJSON(c, &req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"status": "error", "message": "invalid enrollment request"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), requestTimeout)
	defer cancel()

	info, err := h.svc.Bootstrap(ctx, req.Token, c.ClientIP(), time.Now().UTC())
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"status": "error", "message": enrollsvc.ErrEnrollmentRejected.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success", "data": info})
}

// HandleRedeem atomically redeems a one-time enrollment token and CSR.
func (h *Handler) HandleRedeem(c *gin.Context) {
	if h == nil || h.svc == nil || !h.svc.Enabled() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"status": "error", "message": "enrollment is disabled"})
		return
	}
	release, ok := h.acquireSlotAndRate(c)
	if !ok {
		return
	}
	defer release()

	var req enrollsvc.RedeemRequest
	if err := decodeStrictJSON(c, &req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"status": "error", "message": "invalid enrollment request"})
		return
	}
	req.SourceIP = c.ClientIP()

	ctx, cancel := context.WithTimeout(c.Request.Context(), requestTimeout)
	defer cancel()

	res, err := h.svc.Redeem(ctx, req)
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"status": "error", "message": enrollsvc.ErrEnrollmentRejected.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success", "data": res})
}

// HandleRecoverChallenge issues a short-lived cryptographic challenge for
// lost-response recovery.
func (h *Handler) HandleRecoverChallenge(c *gin.Context) {
	if h == nil || h.svc == nil || !h.svc.Enabled() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"status": "error", "message": "enrollment is disabled"})
		return
	}
	release, ok := h.acquireSlotAndRate(c)
	if !ok {
		return
	}
	defer release()

	var req enrollsvc.RecoverChallengeRequest
	if err := decodeStrictJSON(c, &req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"status": "error", "message": "invalid recovery request"})
		return
	}
	req.SourceIP = c.ClientIP()

	ctx, cancel := context.WithTimeout(c.Request.Context(), requestTimeout)
	defer cancel()

	ch, err := h.svc.IssueRecoveryChallenge(ctx, req)
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"status": "error", "message": enrollsvc.ErrRecoveryRejected.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success", "data": ch})
}

// HandleRecoverComplete completes lost-response recovery after verifying the
// Agent's Ed25519 challenge signature.
func (h *Handler) HandleRecoverComplete(c *gin.Context) {
	if h == nil || h.svc == nil || !h.svc.Enabled() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"status": "error", "message": "enrollment is disabled"})
		return
	}
	release, ok := h.acquireSlotAndRate(c)
	if !ok {
		return
	}
	defer release()

	var req enrollsvc.RecoverCompleteRequest
	if err := decodeStrictJSON(c, &req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"status": "error", "message": "invalid recovery request"})
		return
	}
	req.SourceIP = c.ClientIP()

	ctx, cancel := context.WithTimeout(c.Request.Context(), requestTimeout)
	defer cancel()

	res, err := h.svc.CompleteRecovery(ctx, req)
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"status": "error", "message": enrollsvc.ErrRecoveryRejected.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success", "data": res})
}

// --- Admin REST Handlers (Owner-only via RequirePlatformAccess + access.Manage) ---

func (h *Handler) HandleAdminListGrants(c *gin.Context) {
	if !api.AuthorizeOperation(c, access.Manage, "") {
		return
	}
	grants, err := h.svc.ListGrants(c.Request.Context(), 100)
	if err != nil {
		api.RespondError(c, http.StatusInternalServerError, "failed to list enrollment grants")
		return
	}
	api.RespondSuccess(c, gin.H{
		"pki_enabled": h.svc.Enabled(),
		"grants":      grants,
	})
}

func (h *Handler) HandleAdminCreateGrant(c *gin.Context) {
	if !api.AuthorizeOperation(c, access.Manage, "") {
		return
	}
	if !h.svc.Enabled() {
		api.RespondError(c, http.StatusServiceUnavailable, "PierOps PKI is disabled; configure Issuing CA before creating enrollment grants")
		return
	}
	var req struct {
		NodeName                   string   `json:"node_name"`
		EnrollmentPurpose          string   `json:"enrollment_purpose"`
		AllowedInitialCapabilities []string `json:"allowed_initial_capabilities"`
		TTLMinutes                 int      `json:"ttl_minutes"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		api.RespondError(c, http.StatusBadRequest, "invalid enrollment grant payload")
		return
	}
	var ttl time.Duration
	if req.TTLMinutes > 0 {
		ttl = time.Duration(req.TTLMinutes) * time.Minute
	}
	meta := api.OperationMeta(c)
	actor := "admin"
	if meta != nil && meta.Principal != nil && meta.Principal.UserUUID != "" {
		actor = meta.Principal.UserUUID
	}
	created, err := h.svc.CreateGrant(c.Request.Context(), enrollsvc.CreateGrantRequest{
		NodeName:                   req.NodeName,
		EnrollmentPurpose:          req.EnrollmentPurpose,
		AllowedInitialCapabilities: req.AllowedInitialCapabilities,
		TTL:                        ttl,
		CreatedBy:                  actor,
	})
	if err != nil {
		api.RespondError(c, http.StatusBadRequest, err.Error())
		return
	}
	api.RespondSuccess(c, created)
}

func (h *Handler) HandleAdminRevokeGrant(c *gin.Context) {
	if !api.AuthorizeOperation(c, access.Manage, "") {
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	_ = c.ShouldBindJSON(&req)
	meta := api.OperationMeta(c)
	actor := "admin"
	if meta != nil && meta.Principal != nil && meta.Principal.UserUUID != "" {
		actor = meta.Principal.UserUUID
	}
	if err := h.svc.RevokeGrant(c.Request.Context(), c.Param("id"), actor, req.Reason, "", time.Now().UTC()); err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, enrollsvc.ErrGrantNotFound) {
			status = http.StatusNotFound
		}
		api.RespondError(c, status, err.Error())
		return
	}
	api.RespondSuccess(c, gin.H{"revoked": true, "grant_id": c.Param("id")})
}

func (h *Handler) HandleAdminListIdentities(c *gin.Context) {
	if !api.AuthorizeOperation(c, access.Manage, "") {
		return
	}
	ids, certs, err := h.svc.ListIdentities(c.Request.Context(), 100)
	if err != nil {
		api.RespondError(c, http.StatusInternalServerError, "failed to list node identities")
		return
	}
	api.RespondSuccess(c, gin.H{
		"identities":   ids,
		"certificates": certs,
	})
}

func (h *Handler) HandleAdminListAudits(c *gin.Context) {
	if !api.AuthorizeOperation(c, access.Manage, "") {
		return
	}
	events, err := h.svc.ListAudits(c.Request.Context(), 100)
	if err != nil {
		api.RespondError(c, http.StatusInternalServerError, "failed to list enrollment audits")
		return
	}
	api.RespondSuccess(c, events)
}

// Package-level Gin wrappers backed by DefaultHandler().

func withDefault(c *gin.Context, fn func(*Handler, *gin.Context)) {
	h, err := DefaultHandler()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"status": "error", "message": "enrollment handler unavailable"})
		return
	}
	fn(h, c)
}

func HandleBootstrap(c *gin.Context)           { withDefault(c, (*Handler).HandleBootstrap) }
func HandleRedeem(c *gin.Context)              { withDefault(c, (*Handler).HandleRedeem) }
func HandleRecoverChallenge(c *gin.Context)    { withDefault(c, (*Handler).HandleRecoverChallenge) }
func HandleRecoverComplete(c *gin.Context)     { withDefault(c, (*Handler).HandleRecoverComplete) }
func HandleAdminListGrants(c *gin.Context)     { withDefault(c, (*Handler).HandleAdminListGrants) }
func HandleAdminCreateGrant(c *gin.Context)    { withDefault(c, (*Handler).HandleAdminCreateGrant) }
func HandleAdminRevokeGrant(c *gin.Context)    { withDefault(c, (*Handler).HandleAdminRevokeGrant) }
func HandleAdminListIdentities(c *gin.Context) { withDefault(c, (*Handler).HandleAdminListIdentities) }
func HandleAdminListAudits(c *gin.Context)     { withDefault(c, (*Handler).HandleAdminListAudits) }
