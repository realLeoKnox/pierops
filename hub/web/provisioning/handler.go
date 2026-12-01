// Package provisioning adapts configuration publication and pull. Dependencies
// must be explicitly supplied; no default signer, key loader or migration exists.
package provisioning

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/internal/access"
	"github.com/komari-monitor/komari/internal/machine"
	"github.com/komari-monitor/komari/internal/pki"
	store "github.com/komari-monitor/komari/internal/provisioning"
	"github.com/komari-monitor/komari/internal/requestlimit"
	"github.com/komari-monitor/komari/pkg/rpc"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	"github.com/komari-monitor/komari/web/api"
	enrollweb "github.com/komari-monitor/komari/web/enrollment"
)

const MaxPublishBytes = 16 * 1024

type Handler struct {
	reviewMu  sync.Mutex
	reviews   map[string]configurationReview
	seenMu    sync.Mutex
	seen      map[string]activitySeen
	store     *store.Store
	identity  *machine.Service
	slots     chan struct{}
	perSource *requestlimit.Limiter
	global    *requestlimit.Limiter
}

// NewHandler never creates keys or tables. Nil dependencies stay disabled.
func NewHandler(s *store.Store, identity *machine.Service) *Handler {
	return &Handler{store: s, identity: identity, slots: make(chan struct{}, 8), perSource: requestlimit.New(1, 20, 1024, 5*time.Minute), global: requestlimit.New(20, 100, 1, time.Minute)}
}

func headers(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
}

func (h *Handler) acquire(c *gin.Context) (func(), bool) {
	if h == nil || h.store == nil || h.identity == nil {
		c.Status(503)
		return nil, false
	}
	now := time.Now()
	if !h.global.Allow("all", 1, now) || !h.perSource.Allow(c.ClientIP(), 1, now) {
		c.Status(429)
		return nil, false
	}
	select {
	case h.slots <- struct{}{}:
		return func() { <-h.slots }, true
	default:
		c.Status(503)
		return nil, false
	}
}

func ownerSession(c *gin.Context) (*rpc.ContextMeta, bool) {
	meta := api.OperationMeta(c)
	if meta == nil || meta.Principal == nil || meta.Principal.Type != rpc.PrincipalUser || meta.Principal.UserUUID == "" {
		c.Status(403)
		return nil, false
	}
	return meta, true
}

// AdminPublish reuses Identity Center's owner/JSON/origin/step-up boundary.
// Actor is resolved from the authenticated session, never accepted in JSON.
func (h *Handler) AdminPublish(c *gin.Context) {
	headers(c)
	// Bound body before step-up fallback parsing. Real socket deadlines are set
	// by machine.ProtectIngress outside identity middleware.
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
	node, err := pki.ValidateNodeUUID(c.Param("uuid"))
	if err != nil {
		c.Status(400)
		return
	}
	var req struct {
		ConfirmUUID string            `json:"confirm_uuid"`
		Proposal    v2.ConfigProposal `json:"proposal"`
	}
	if strictBody(c, &req) != nil || req.ConfirmUUID != node || req.Proposal.NodeUUID != node || (c.Request.URL.RawQuery != "" || c.Request.URL.ForceQuery) {
		c.Status(400)
		return
	}
	if req.Proposal.ValidateFor(node, req.Proposal.BaseRevision, time.Now().UTC()) != nil {
		c.Status(400)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	var result store.Publication
	err = h.identity.WithConfigurationNode(ctx, node, func() error {
		if err := access.Default().Check(meta, access.Manage, node); err != nil {
			return err
		}
		var err error
		result, err = h.store.Publish(ctx, node, meta.Principal.UserUUID, c.GetHeader("Idempotency-Key"), req.Proposal)
		return err
	})
	if err != nil {
		respondError(c, err)
		return
	}
	api.RespondSuccess(c, result)
}

func (h *Handler) AdminCurrent(c *gin.Context) {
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
	node, err := pki.ValidateNodeUUID(c.Param("uuid"))
	if err != nil || (c.Request.URL.RawQuery != "" || c.Request.URL.ForceQuery) {
		c.Status(400)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	var result store.Publication
	err = h.identity.WithConfigurationNode(ctx, node, func() error { var err error; result, err = h.store.Current(ctx, node); return err })
	if err != nil {
		respondError(c, err)
		return
	}
	api.RespondSuccess(c, result)
}

// MachineCurrent never accepts node selectors. Both the tracked TLS context
// and the certificate/mode are revalidated under the existing revocation gate.
// The exact canonical envelope is returned with no JSON wrapper or newline.
func (h *Handler) MachineCurrent(c *gin.Context) {
	headers(c)
	release, ok := h.acquire(c)
	if !ok {
		return
	}
	defer release()
	if c.Request.URL.RawQuery != "" || c.Request.URL.ForceQuery || c.GetHeader("Authorization") != "" || c.Request.ContentLength != 0 || len(c.Request.TransferEncoding) != 0 {
		c.Status(400)
		return
	}
	verified := machine.FromContext(c.Request.Context())
	if verified == nil {
		c.Status(403)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	var encoded []byte
	err := h.identity.WithIdentity(ctx, func(ctx context.Context) error {
		result, err := h.store.Current(ctx, verified.NodeUUID())
		if err != nil {
			return err
		}
		encoded, err = json.Marshal(result.Signed)
		return err
	})
	if err != nil {
		respondError(c, err)
		return
	}
	c.Data(200, "application/json", encoded)
}

func respondError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, machine.ErrDenied), errors.Is(err, access.ErrDenied):
		c.Status(403)
	case errors.Is(err, store.ErrNoConfiguration):
		c.Status(404)
	case errors.Is(err, store.ErrInvalidPublish):
		c.Status(400)
	case errors.Is(err, v2.ErrConfigRecovery), errors.Is(err, v2.ErrConfigTrust), errors.Is(err, v2.ErrConfigRevision), errors.Is(err, store.ErrRequestConflict), errors.Is(err, store.ErrAckConflict):
		api.RespondError(c, 409, "configuration revision or request conflict")
	default:
		api.RespondError(c, 503, "configuration unavailable")
	}
}

// Strict duplicate-key checking includes nested monitoring/proposal objects.
// Unknown fields and concatenated bodies are rejected independently below.
func strictBody(c *gin.Context, dst any) error {
	b, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, MaxPublishBytes))
	if err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	if err = uniqueObject(d, 0); err != nil {
		return err
	}
	if _, err = d.Token(); err != io.EOF {
		return errors.New("trailing JSON")
	}
	d = json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	return d.Decode(dst)
}
func uniqueObject(d *json.Decoder, depth int) error {
	if depth > 16 {
		return errors.New("JSON nesting limit")
	}
	token, err := d.Token()
	if err != nil {
		return err
	}
	delim, ok := token.(json.Delim)
	if !ok {
		if depth == 0 {
			return errors.New("object required")
		}
		return nil
	}
	switch delim {
	case '{':
		keys := map[string]bool{}
		for d.More() {
			token, err := d.Token()
			if err != nil {
				return err
			}
			key, ok := token.(string)
			if !ok || key != strings.ToLower(key) || keys[key] {
				return errors.New("duplicate JSON key")
			}
			keys[key] = true
			if err = uniqueObject(d, depth+1); err != nil {
				return err
			}
		}
	case '[':
		if depth == 0 {
			return errors.New("object required")
		}
		for d.More() {
			if err := uniqueObject(d, depth+1); err != nil {
				return err
			}
		}
	default:
		return errors.New("unexpected delimiter")
	}
	_, err = d.Token()
	return err
}

// MachineSync accepts only a canonical numeric watermark, never a node or
// application claim. It shares the same admission and revocation boundaries.
func (h *Handler) MachineSync(c *gin.Context) {
	headers(c)
	release, ok := h.acquire(c)
	if !ok {
		return
	}
	defer release()
	values := c.Request.Header.Values("X-PierOps-Config-Revision")
	if len(values) != 1 || c.Request.URL.RawQuery != "" || c.Request.URL.ForceQuery || c.GetHeader("Authorization") != "" || c.Request.ContentLength != 0 || len(c.Request.TransferEncoding) != 0 {
		c.Status(400)
		return
	}
	base, err := strconv.ParseUint(values[0], 10, 64)
	if err != nil || strconv.FormatUint(base, 10) != values[0] {
		c.Status(400)
		return
	}
	verified := machine.FromContext(c.Request.Context())
	if verified == nil {
		c.Status(403)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	var encoded []byte
	err = h.identity.WithIdentity(ctx, func(ctx context.Context) error {
		result, e := h.store.Sync(ctx, verified.NodeUUID(), base)
		if e != nil {
			return e
		}
		encoded, e = json.Marshal(result)
		return e
	})
	if err != nil {
		respondError(c, err)
		return
	}
	if len(encoded) > v2.MaxConfigSyncBytes {
		respondError(c, store.ErrStoreIntegrity)
		return
	}
	c.Data(200, "application/json", encoded)
}
