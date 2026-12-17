package platform

import (
	_ "embed"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/internal/access"
	agent_runtime "github.com/komari-monitor/komari/web/agent"
	"github.com/komari-monitor/komari/web/api"
)

//go:embed dashboard.html
var dashboardPage []byte

//go:embed dashboard.js
var dashboardScript []byte

func DashboardPage(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self'; img-src 'self' blob:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, "text/html; charset=utf-8", dashboardPage)
}

func DashboardScript(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, "text/javascript; charset=utf-8", dashboardScript)
}

type dashboardNode struct {
	UUID          string     `json:"uuid"`
	Name          string     `json:"name"`
	Region        string     `json:"region"`
	OS            string     `json:"os"`
	Arch          string     `json:"arch"`
	CPUCores      int        `json:"cpu_cores"`
	MemTotal      int64      `json:"mem_total"`
	DiskTotal     int64      `json:"disk_total"`
	Version       string     `json:"version"`
	Online        bool       `json:"online"`
	UpdatedAt     *time.Time `json:"updated_at,omitempty"`
	CPUUsage      float64    `json:"cpu_usage"`
	MemUsed       int64      `json:"mem_used"`
	DiskUsed      int64      `json:"disk_used"`
	NetUp         int64      `json:"net_up"`
	NetDown       int64      `json:"net_down"`
	Uptime        int64      `json:"uptime"`
	PolicyVersion int        `json:"policy_version"`
	KeyID         string     `json:"key_id,omitempty"`
	KeyMatchesHub bool       `json:"key_matches_hub"`
	Capabilities  []string   `json:"capabilities,omitempty"`
}

func DashboardSummary(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	meta := api.OperationMeta(c)
	subject, err := access.Default().Resolve(meta)
	if err != nil {
		api.RespondError(c, http.StatusForbidden, "Operation not permitted")
		return
	}
	db := dbcore.GetDBInstance()
	var clients []models.Client
	if subject.Role == access.Owner {
		if err := db.Order("weight asc, name asc").Find(&clients).Error; err != nil {
			api.RespondError(c, http.StatusInternalServerError, "failed to load nodes")
			return
		}
	} else {
		var grants []models.AccessGrant
		if err := db.Where("user_uuid = ?", subject.ID).Find(&grants).Error; err != nil {
			api.RespondError(c, http.StatusInternalServerError, "failed to load grants")
			return
		}
		seen := make(map[string]struct{}, len(grants))
		uuids := make([]string, 0, len(grants))
		for _, g := range grants {
			if _, ok := seen[g.ClientUUID]; !ok {
				seen[g.ClientUUID] = struct{}{}
				uuids = append(uuids, g.ClientUUID)
			}
		}
		if len(uuids) > 0 {
			if err := db.Where("uuid IN ?", uuids).Order("weight asc, name asc").Find(&clients).Error; err != nil {
				api.RespondError(c, http.StatusInternalServerError, "failed to load nodes")
				return
			}
		}
	}

	reports := agent_runtime.GetLatestReport()
	_, hubKeyID, _ := agent_runtime.SigningPublicKeyInfo()

	out := make([]dashboardNode, 0, len(clients))
	onlineCount := 0
	p2ReadyCount := 0
	for _, cl := range clients {
		online := agent_runtime.IsAgentOnline(cl.UUID)
		if online {
			onlineCount++
		}
		item := dashboardNode{
			UUID:      cl.UUID,
			Name:      cl.Name,
			Region:    cl.Region,
			OS:        cl.OS,
			Arch:      cl.Arch,
			CPUCores:  cl.CpuCores,
			MemTotal:  cl.MemTotal,
			DiskTotal: cl.DiskTotal,
			Version:   cl.Version,
			Online:    online,
		}
		if rep := reports[cl.UUID]; rep != nil {
			ts := rep.UpdatedAt
			item.UpdatedAt = &ts
			item.CPUUsage = rep.CPU.Usage
			item.MemUsed = rep.Ram.Used
			if rep.Ram.Total > 0 {
				item.MemTotal = rep.Ram.Total
			}
			item.DiskUsed = rep.Disk.Used
			if rep.Disk.Total > 0 {
				item.DiskTotal = rep.Disk.Total
			}
			item.NetUp = rep.Network.Up
			item.NetDown = rep.Network.Down
			item.Uptime = rep.Uptime
			if rep.ControlPolicy != nil {
				item.PolicyVersion = rep.ControlPolicy.Version
				item.KeyID = rep.ControlPolicy.KeyID
				item.KeyMatchesHub = hubKeyID != "" && rep.ControlPolicy.KeyID == hubKeyID
				item.Capabilities = rep.ControlPolicy.Capabilities
				if online && item.PolicyVersion == 3 && item.KeyMatchesHub {
					p2ReadyCount++
				}
			}
		}
		out = append(out, item)
	}

	api.RespondSuccess(c, gin.H{
		"role":          subject.Role,
		"hub_key_id":    hubKeyID,
		"total_nodes":   len(out),
		"online_nodes":  onlineCount,
		"offline_nodes": len(out) - onlineCount,
		"ed25519_ready": p2ReadyCount,
		"generated_at":  time.Now().UTC(),
		"nodes":         out,
	})
}
