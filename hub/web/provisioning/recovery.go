package provisioning

import (
	"context"
	"encoding/json"
	"mime"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/internal/machine"
	v2 "github.com/komari-monitor/komari/protocol/v2"
)

func (h *Handler) MachineRecovery(c *gin.Context) {
	headers(c)
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2048)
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
	q, e := v2.DecodeConfigRecoveryRequest(c.Request.Body)
	if e != nil {
		c.Status(400)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()
	var encoded []byte
	e = h.identity.WithIdentity(ctx, func(ctx context.Context) error {
		result, e := h.store.Recovery(ctx, verified.NodeUUID(), q)
		if e != nil {
			return e
		}
		encoded, e = json.Marshal(result)
		return e
	})
	if e != nil {
		respondError(c, e)
		return
	}
	if len(encoded) > v2.MaxConfigRecoveryPageBytes {
		c.Status(503)
		return
	}
	c.Data(200, "application/json", encoded)
}
