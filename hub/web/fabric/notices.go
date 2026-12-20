package fabric

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/database"
	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/internal/access"
	"github.com/komari-monitor/komari/internal/config"
	fabricstore "github.com/komari-monitor/komari/internal/fabric"
	"github.com/komari-monitor/komari/pkg/rpc"
	logger "github.com/komari-monitor/komari/utils/log"
	"github.com/komari-monitor/komari/utils/messageSender"
	"github.com/komari-monitor/komari/web/api"
)

// The global sender silently returns nil when disabled. Resolve eligibility
// explicitly so that only a channel call can produce an accepted result.
func noticeChannel() (string, string) {
	// Read both settings together. Nil defaults prevent GetMany from writing
	// settings during a status query or background poll.
	settings, err := config.GetMany(map[string]any{
		config.NotificationEnabledKey: nil,
		config.NotificationMethodKey:  nil,
	})
	if err != nil {
		return "", ""
	}
	enabled, _ := settings[config.NotificationEnabledKey].(bool)
	method, _ := settings[config.NotificationMethodKey].(string)
	if !enabled || method == "" || method == "none" || !messageSender.NotificationChannelRegistered(method) {
		return "", ""
	}
	cfg, err := database.GetMessageSenderConfigByName(method)
	if err != nil {
		return method, ""
	}
	return method, cfg.Revision
}

// The separator cannot appear in the random revision suffix.
func noticeBinding(method, revision string) string {
	if method == "" || revision == "" {
		return ""
	}
	return method + ":" + revision
}

func HandleNotices(c *gin.Context) {
	s, id := snapshotRequest(c)
	if s == nil {
		return
	}
	policy, rows, err := s.Notices(id)
	if err != nil {
		api.RespondError(c, 500, "notice history unavailable")
		return
	}
	method, revision := noticeChannel()
	api.RespondSuccess(c, gin.H{"paused": fabricstore.BackgroundPaused(), "policy": policy, "records": rows, "channel": method, "channel_revision": revision, "changed": policy.Enabled && policy.Channel != noticeBinding(method, revision)})
}

func HandleConfigureNotices(c *gin.Context) {
	meta := api.OperationMeta(c)
	_, key := c.Get("api_key")
	if key || meta.Principal == nil || meta.Principal.Type != rpc.PrincipalUser || c.GetHeader("Authorization") != "" {
		api.RespondError(c, 403, "owner session required")
		return
	}
	var req struct {
		Version         uint   `json:"version"`
		Enabled         *bool  `json:"enabled"`
		Channel         string `json:"channel"`
		ChannelRevision string `json:"channel_revision"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2048)
	if c.ShouldBindJSON(&req) != nil || req.Enabled == nil {
		api.RespondError(c, 400, "invalid notification policy")
		return
	}
	if *req.Enabled {
		if api.VerifySensitive2FA(c) != nil {
			api.RespondError(c, 401, "sensitive verification required")
			return
		}
		method, revision := noticeChannel()
		if method == "" || revision == "" || req.Channel != method || req.ChannelRevision != revision {
			api.RespondError(c, 409, "channel unavailable or changed")
			return
		}
	}
	s, id := snapshotRequest(c)
	if s == nil {
		return
	}
	err := s.ConfigureNotices(c.Request.Context(), id, req.Version, access.Actor(meta), noticeBinding(req.Channel, req.ChannelRevision), *req.Enabled)
	switch {
	case errors.Is(err, fabricstore.ErrBackgroundPaused):
		api.RespondError(c, 423, "Fabric background work paused")
	case errors.Is(err, fabricstore.ErrRevisionConflict):
		api.RespondError(c, 409, "policy changed")
	case errors.Is(err, access.ErrDenied):
		api.RespondError(c, 403, "owner required")
	case err != nil:
		api.RespondError(c, 500, "policy unavailable")
	default:
		api.RespondSuccess(c, gin.H{"enabled": *req.Enabled})
	}
}

func digest(n fabricstore.AlertNotice) messageSender.Notification {
	title := "PierOps Fabric"
	message := fmt.Sprintf("Fabric network #%d / snapshot #%d / opened %d / cleared %d", n.NetworkID, n.Snapshot, n.Opened, n.Cleared)
	return messageSender.Notification{Title: title, Message: message, Event: models.EventMessage{Event: "fabric.alerts", Message: message, Time: n.CreatedAt.UTC()}}
}

func deliveryState(ctx context.Context, err error) string {
	var timeout interface{ Timeout() bool }
	switch {
	case err == nil:
		return "accepted"
	case errors.Is(err, messageSender.ErrChannelChanged):
		return "unavailable"
	case ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
		errors.Is(err, messageSender.ErrDeliveryUnknown) || (errors.As(err, &timeout) && timeout.Timeout()):
		return "unknown"
	default:
		return "failed"
	}
}

func RunNotices(ctx context.Context) {
	if fabricstore.BackgroundPaused() {
		return
	}
	timer := time.NewTicker(10 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			s, err := fabricstore.Default()
			if err != nil {
				continue
			}
			method, revision := noticeChannel()
			n, err := s.ClaimNotice(ctx, noticeBinding(method, revision))
			if err != nil {
				if ctx.Err() == nil {
					logger.Warnf("fabric", "notification claim failed")
				}
				continue
			}
			if n.State != "sending" {
				continue
			}
			sendCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			err = messageSender.CallPinnedChannel(sendCtx, method, revision, digest(n))
			state := deliveryState(sendCtx, err)
			cancel()
			if s.FinishNotice(n.ID, state) != nil {
				logger.Warnf("fabric", "notification outcome unavailable")
			}
		}
	}
}

func HandleOverview(c *gin.Context) { serveOverview(c, false) }
func HandleHandoff(c *gin.Context)  { serveOverview(c, true) }

func serveOverview(c *gin.Context, export bool) {
	c.Header("Cache-Control", "no-store")
	s, err := fabricstore.Default()
	if err != nil {
		api.RespondError(c, 503, "fabric store unavailable")
		return
	}
	now := time.Now().UTC()
	rows, err := s.Overview(c.Request.Context(), now)
	if err != nil {
		api.RespondError(c, 500, "overview unavailable")
		return
	}
	if export {
		if access.Default().Audit(api.OperationMeta(c), "network.overview.export", "", "success", "summary_created") != nil {
			api.RespondError(c, 503, "audit unavailable")
			return
		}
		c.Header("Content-Disposition", `attachment; filename="pierops-fabric-handoff.json"`)
		c.Header("X-Content-Type-Options", "nosniff")
		c.JSON(http.StatusOK, fabricstore.SummarizeOverview(now, rows))
		return
	}
	api.RespondSuccess(c, gin.H{"paused": fabricstore.BackgroundPaused(), "as_of": now, "networks": rows})
}
