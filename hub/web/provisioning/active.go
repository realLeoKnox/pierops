package provisioning

import (
	"context"
	"mime"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/internal/access"
	"github.com/komari-monitor/komari/internal/machine"
	"github.com/komari-monitor/komari/internal/pki"
	store "github.com/komari-monitor/komari/internal/provisioning"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	"github.com/komari-monitor/komari/web/api"
)

type activitySeen struct {
	audit uint64
	at    int64
}

// Heartbeat freshness deliberately expires on Hub restart. No heartbeat is
// represented as a fresh durable audit, and identical retries don't grow history.
func (h *Handler) noteActivity(a store.Activity) {
	h.seenMu.Lock()
	defer h.seenMu.Unlock()
	if h.seen == nil {
		h.seen = make(map[string]activitySeen)
	}
	if _, exists := h.seen[a.NodeUUID]; !exists && len(h.seen) >= 1024 {
		oldest := ""
		var at int64
		for node, item := range h.seen {
			if oldest == "" || item.at < at {
				oldest = node
				at = item.at
			}
		}
		delete(h.seen, oldest)
	}
	old := h.seen[a.NodeUUID]
	if old.audit > a.AuditID {
		return
	}
	h.seen[a.NodeUUID] = activitySeen{audit: a.AuditID, at: time.Now().Unix()}
}
func (h *Handler) MachineActive(c *gin.Context) {
	headers(c)
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, v2.MaxConfigAckBytes)
	release, ok := h.acquire(c)
	if !ok {
		return
	}
	defer release()
	media, params, e := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if e != nil || media != "application/json" || len(params) != 0 || c.Request.URL.RawQuery != "" || c.Request.URL.ForceQuery || c.GetHeader("Authorization") != "" {
		c.Status(400)
		return
	}
	verified := machine.FromContext(c.Request.Context())
	if verified == nil {
		c.Status(403)
		return
	}
	claim, e := v2.DecodeConfigActiveReport(c.Request.Body)
	if e != nil {
		c.Status(400)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	var activity store.Activity
	e = h.identity.WithIdentity(ctx, func(ctx context.Context) error {
		var e error
		activity, e = h.store.RecordActivity(ctx, verified.NodeUUID(), verified.SerialNumber(), verified.Fingerprint(), claim)
		return e
	})
	if e != nil {
		respondError(c, e)
		return
	}
	h.noteActivity(activity)
	c.Status(http.StatusNoContent)
}
func (h *Handler) AdminActive(c *gin.Context) {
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
	var state store.ActivityState
	e = h.identity.WithConfigurationNode(ctx, node, func() error { var e error; state, e = h.store.Activity(ctx, node); return e })
	if e != nil {
		respondError(c, e)
		return
	}
	var last int64
	stale := true
	valid := false
	if a := state.Activity; a != nil {
		h.seenMu.Lock()
		seen := h.seen[node]
		h.seenMu.Unlock()
		if seen.audit == a.AuditID && seen.at >= a.ReceivedAt && seen.at <= time.Now().Unix() {
			last = seen.at
			stale = time.Now().Unix()-last > 600
		}
		valid = a.ActiveExpiresAt > time.Now().Unix() && a.Report.ActiveRevision > 0 && state.ActiveKeyAllowed
	}
	api.RespondSuccess(c, gin.H{"published_revision": state.PublishedRevision, "activity": state.Activity, "last_report_at": last, "report_may_be_stale": stale, "active_configuration_valid": valid, "trust_generation": state.TrustGeneration, "trust_key_id": state.TrustKeyID, "trust_update_required": state.Activity != nil && state.Activity.Report.TrustGeneration < state.TrustGeneration})
}
