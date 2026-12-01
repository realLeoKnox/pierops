package machine

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	identity "github.com/komari-monitor/komari/internal/machine"
	"github.com/komari-monitor/komari/pkg/rpc"
	"github.com/komari-monitor/komari/web/api"
	"github.com/komari-monitor/komari/web/api/client"
	"github.com/komari-monitor/komari/web/api/terminal"
	"github.com/komari-monitor/komari/web/filemanager"
	provisionweb "github.com/komari-monitor/komari/web/provisioning"
)

// NewRouter deliberately registers only machine transport endpoints. No
// ordinary administration, plugin, enrollment, static frontend or RPC2 route.
func NewRouter(service *identity.Service) *gin.Engine {
	return NewRouterWithProvisioning(service, nil)
}

// NewRouterWithProvisioning requires explicit configuration dependencies. The
// production runtime uses NewRouter, leaving configuration delivery disabled.
func NewRouterWithProvisioning(service *identity.Service, configuration *provisionweb.Handler) *gin.Engine {
	router := gin.New()
	_ = router.SetTrustedProxies(nil)
	router.Use(gin.Recovery())
	router.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Header("X-Content-Type-Options", "nosniff")
		if c.FullPath() == "" {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		if c.Query("token") != "" || c.Query("Authorization") != "" || c.GetHeader("Authorization") != "" {
			c.AbortWithStatusJSON(400, gin.H{"status": "error", "message": "legacy credentials are not accepted on mTLS transport"})
			return
		}
		pending := c.FullPath() == "/api/agent/identity/confirm"
		ctx, err := service.AuthenticateRequest(c.Request, pending)
		if err != nil {
			c.AbortWithStatusJSON(403, gin.H{"status": "error", "message": "machine authentication rejected"})
			return
		}
		c.Request = c.Request.WithContext(ctx)
		verified := identity.FromContext(ctx)
		api.SetPrincipal(c, rpc.NewAgentPrincipal(verified.NodeUUID()))
		c.Set("role", api.RoleClient)
		c.Set("client_uuid", verified.NodeUUID())
		c.Next()
	})
	router.POST("/api/agent/identity/confirm", func(c *gin.Context) {
		if !emptyObject(c) {
			return
		}
		verified := identity.FromContext(c.Request.Context())
		result, err := service.Confirm(c.Request.Context(), verified.ChainPEM(), time.Now().UTC())
		if err != nil {
			c.JSON(403, gin.H{"status": "error", "message": "identity confirmation rejected"})
			return
		}
		c.JSON(200, gin.H{"status": "success", "data": gin.H{"node_uuid": result.NodeUUID, "serial_number": result.SerialNumber, "auth_mode": identity.ModeMTLSOnly}})
	})
	router.POST("/api/agent/identity/renew", func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 32*1024)
		decoder := json.NewDecoder(c.Request.Body)
		decoder.DisallowUnknownFields()
		var request *identity.RenewalRequest
		if decoder.Decode(&request) != nil || request == nil {
			c.AbortWithStatus(400)
			return
		}
		var extra any
		if decoder.Decode(&extra) != io.EOF {
			c.AbortWithStatus(400)
			return
		}
		verified := identity.FromContext(c.Request.Context())
		result, err := service.Renew(c.Request.Context(), verified.ChainPEM(), *request, time.Now().UTC())
		if err != nil {
			c.JSON(403, gin.H{"status": "error", "message": "certificate renewal rejected"})
			return
		}
		c.JSON(200, gin.H{"status": "success", "data": result})
	})
	router.GET("/api/agent/config", configuration.MachineCurrent)
	router.GET("/api/agent/config/sync", configuration.MachineSync)
	router.POST("/api/agent/config/recovery", configuration.MachineRecovery)
	router.POST("/api/agent/config/ack", configuration.MachineAck)
	router.POST("/api/agent/config/active", configuration.MachineActive)
	router.GET("/api/clients/v2/rpc", client.WebSocketV2RPC)
	router.POST("/api/clients/v2/rpc", client.UploadV2RPC)
	router.GET("/api/clients/transfer/:id", filemanager.AgentTransfer)
	router.POST("/api/clients/transfer/:id", filemanager.AgentTransfer)
	router.GET("/api/clients/terminal", terminal.EstablishConnection)
	return router
}
func emptyObject(c *gin.Context) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 32*1024)
	decoder := json.NewDecoder(c.Request.Body)
	var raw json.RawMessage
	var object map[string]json.RawMessage
	if decoder.Decode(&raw) != nil || !strings.HasPrefix(strings.TrimSpace(string(raw)), "{") || json.Unmarshal(raw, &object) != nil || object == nil || len(object) != 0 {
		c.AbortWithStatusJSON(400, gin.H{"status": "error", "message": "empty JSON object required"})
		return false
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		c.AbortWithStatusJSON(400, gin.H{"status": "error", "message": "single JSON object required"})
		return false
	}
	return true
}
