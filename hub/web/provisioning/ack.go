package provisioning

import (
	"context"
	"encoding/json"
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

func (h *Handler) MachineAck(c *gin.Context) {
	headers(c)
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, v2.MaxConfigAckBytes)
	release, ok := h.acquire(c)
	if !ok {
		return
	}
	defer release()
	media, params, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || media != "application/json" || len(params) != 0 || c.Request.URL.RawQuery != "" || c.Request.URL.ForceQuery || c.GetHeader("Authorization") != "" {
		c.Status(400)
		return
	}
	verified := machine.FromContext(c.Request.Context())
	if verified == nil {
		c.Status(403)
		return
	}
	ack, err := v2.DecodeConfigAck(c.Request.Body)
	if err != nil {
		c.Status(400)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	var receipt v2.ConfigReceipt
	err = h.identity.WithIdentity(ctx, func(ctx context.Context) error {
		var err error
		receipt, err = h.store.Acknowledge(ctx, verified.NodeUUID(), verified.SerialNumber(), verified.Fingerprint(), ack)
		return err
	})
	if err != nil {
		respondError(c, err)
		return
	}
	encoded, err := json.Marshal(receipt)
	if err != nil {
		respondError(c, err)
		return
	}
	c.Data(200, "application/json", encoded)
}

func (h *Handler) AdminReceipt(c *gin.Context) {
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
	if err != nil || c.Request.URL.RawQuery != "" || c.Request.URL.ForceQuery {
		c.Status(400)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	var result store.ReceiptState
	err = h.identity.WithConfigurationNode(ctx, node, func() error { var err error; result, err = h.store.Receipt(ctx, node); return err })
	if err != nil {
		respondError(c, err)
		return
	}
	api.RespondSuccess(c, result)
}
