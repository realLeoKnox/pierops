package platform

import (
	"context"
	_ "embed"
	"encoding/json"
	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/internal/access"
	"github.com/komari-monitor/komari/internal/machine"
	"github.com/komari-monitor/komari/web/api"
	enrollweb "github.com/komari-monitor/komari/web/enrollment"
	"io"
	"net/http"
	"strconv"
	"time"
)

//go:embed identity.html
var identityPage []byte

//go:embed identity.js
var identityScript []byte

func IdentityPage(c *gin.Context) {
	if !api.AuthorizeOperation(c, access.Manage, "") {
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	c.Data(200, "text/html; charset=utf-8", identityPage)
}
func IdentityScript(c *gin.Context) {
	if !api.AuthorizeOperation(c, access.Manage, "") {
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(200, "text/javascript; charset=utf-8", identityScript)
}
func IdentityNodes(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !api.AuthorizeOperation(c, access.Manage, "") {
		return
	}
	service := machine.Default()
	if service == nil {
		c.Status(503)
		return
	}
	page := 0
	var err error
	if c.Query("page") != "" {
		page, err = strconv.Atoi(c.Query("page"))
		if err != nil || page < 0 || page > 100000 {
			c.Status(400)
			return
		}
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()
	nodes, err := service.ListNodes(ctx, page, time.Now().UTC())
	if err != nil {
		api.RespondError(c, 503, "identity state unavailable")
		return
	}
	api.RespondSuccess(c, nodes)
}
func IdentityAudits(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !api.AuthorizeOperation(c, access.Manage, "") {
		return
	}
	service := machine.Default()
	if service == nil {
		c.Status(503)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	result, err := service.NodeAudits(ctx, c.Param("uuid"))
	if err != nil {
		api.RespondError(c, 503, "identity audit unavailable")
		return
	}
	api.RespondSuccess(c, result)
}
func IdentityManage(c *gin.Context) {
	if !enrollweb.AuthorizeAdminMutation(c) {
		return
	}
	service := machine.Default()
	if service == nil {
		c.Status(503)
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8192)
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	var req *machine.AdminRequest
	if decoder.Decode(&req) != nil || req == nil {
		c.Status(400)
		return
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		c.Status(400)
		return
	}
	meta := api.OperationMeta(c)
	if meta == nil || meta.Principal == nil || meta.Principal.UserUUID == "" {
		c.Status(403)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()
	result, err := service.ManageIdentity(ctx, c.Param("uuid"), meta.Principal.UserUUID, *req, time.Now().UTC())
	if err != nil {
		api.RespondError(c, 409, "identity operation rejected; refresh state and audit before retrying")
		return
	}
	api.RespondSuccess(c, result)
}
