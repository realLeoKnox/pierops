package platform

import (
	_ "embed"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/internal/access"
	"github.com/komari-monitor/komari/pkg/rpc"
	v2 "github.com/komari-monitor/komari/protocol/v2"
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
	UUID         string            `json:"uuid"`
	Name         string            `json:"name"`
	Online       bool              `json:"online"`
	Actions      []string          `json:"actions"`
	Modules      []string          `json:"modules"`
	Capabilities []string          `json:"capabilities,omitempty"`
	Readiness    map[string]string `json:"readiness,omitempty"`
	*monitoringFields
}

type monitoringFields struct {
	CPUName       string     `json:"cpu_name"`
	Region        string     `json:"region"`
	OS            string     `json:"os"`
	Arch          string     `json:"arch"`
	CPUCores      int        `json:"cpu_cores"`
	MemTotal      int64      `json:"mem_total"`
	DiskTotal     int64      `json:"disk_total"`
	Version       string     `json:"version"`
	UpdatedAt     *time.Time `json:"updated_at,omitempty"`
	CPUUsage      float64    `json:"cpu_usage"`
	MemUsed       int64      `json:"mem_used"`
	DiskUsed      int64      `json:"disk_used"`
	NetUp         int64      `json:"net_up"`
	NetDown       int64      `json:"net_down"`
	Uptime        int64      `json:"uptime"`
	PolicyVersion int        `json:"policy_version,omitempty"`
	KeyID         string     `json:"key_id,omitempty"`
	KeyMatchesHub bool       `json:"key_matches_hub,omitempty"`
}

var workspaceActions = []string{access.NodeRead, access.CommandRead, access.CommandExec, access.Terminal, access.FileRead, access.FileWrite, access.DockerRead, access.DockerWrite, access.NetworkRead, access.NetworkInterfaceWrite, access.NetworkPeerWrite, access.NetworkACLWrite, access.NetworkKeyRotate}

func modulesFor(actions []string) []string {
	modules := []string{}
	if slices.Contains(actions, access.NodeRead) {
		modules = append(modules, "monitoring")
	}
	if slices.Contains(actions, access.CommandExec) || slices.Contains(actions, access.FileRead) {
		modules = append(modules, "ops")
	}
	if slices.Contains(actions, access.Terminal) {
		modules = append(modules, "terminal")
	}
	if slices.Contains(actions, access.DockerRead) {
		modules = append(modules, "docker")
	}
	if slices.Contains(actions, access.NetworkRead) {
		modules = append(modules, "fabric")
	}
	return modules
}

func DashboardSummary(c *gin.Context) { workspace(c, true, "") }

// Capabilities never returns monitoring details. Request a single node for
// current readiness, avoiding a machine identity verification per dashboard row.
func Capabilities(c *gin.Context) {
	values, err := url.ParseQuery(c.Request.URL.RawQuery)
	node := values.Get("node")
	if err != nil || len(values) > 0 && (len(values) != 1 || len(values["node"]) != 1 || strings.TrimSpace(node) == "" || len(node) > 36) {
		api.RespondError(c, 400, "Expected one optional node")
		return
	}
	workspace(c, false, node)
}

func workspace(c *gin.Context, summary bool, selected string) {
	c.Header("Cache-Control", "no-store")
	meta := api.OperationMeta(c)
	subject, err := access.Default().Resolve(meta)
	if err != nil {
		api.RespondError(c, 403, "Operation not permitted")
		return
	}
	owner := subject.Role == access.Owner
	db := dbcore.GetDBInstance()
	q := db.Order("weight asc, name asc")
	if !summary {
		q = q.Select("uuid", "name")
	}
	if selected != "" {
		q = q.Where("uuid = ?", selected)
	}
	byNode := map[string][]string{}
	if !owner {
		var grants []models.AccessGrant
		if err = db.Where("user_uuid = ?", subject.ID).Find(&grants).Error; err != nil {
			api.RespondError(c, 500, "Cannot load grants")
			return
		}
		for _, g := range grants {
			if access.Grantable(subject.Role, g.Action) {
				byNode[g.ClientUUID] = append(byNode[g.ClientUUID], g.Action)
			}
		}
		ids := make([]string, 0, len(byNode))
		for id := range byNode {
			ids = append(ids, id)
		}
		q = q.Where("uuid IN ?", ids)
	}
	var nodes []models.Client
	if err = q.Find(&nodes).Error; err != nil {
		api.RespondError(c, 500, "Cannot load nodes")
		return
	}
	if selected != "" && len(nodes) != 1 {
		api.RespondError(c, 404, "Node unavailable")
		return
	}

	online := map[string]bool{}
	for _, id := range agent_runtime.GetAllOnlineUUIDs() {
		online[id] = true
	}
	reports := agent_runtime.GetLatestReport()
	_, hubKeyID, _ := agent_runtime.SigningPublicKeyInfo()
	out := make([]dashboardNode, 0, len(nodes))
	onlineCount, readyCount := 0, 0
	ownerActions := workspaceActions
	modules := []string{"dashboard", "account"}
	if owner {
		modules = append(modules, "identity", "enrollment", "access", "audit", "settings", "fabric", "ops", "docker", "monitoring")
		if meta.Principal.Type == rpc.PrincipalUser {
			modules = append(modules, "terminal")
		} else {
			ownerActions = slices.DeleteFunc(slices.Clone(workspaceActions), func(a string) bool { return a == access.Terminal })
		}
	}
	for _, cl := range nodes {
		actions := byNode[cl.UUID]
		if owner {
			actions = ownerActions
		} else {
			slices.Sort(actions)
		}
		item := dashboardNode{UUID: cl.UUID, Name: cl.Name, Online: online[cl.UUID], Actions: actions, Modules: modulesFor(actions)}
		if item.Online {
			onlineCount++
		}
		for _, m := range item.Modules {
			if !slices.Contains(modules, m) {
				modules = append(modules, m)
			}
		}
		if selected != "" {
			item.Readiness = agent_runtime.ControlReadiness(cl.UUID, actions)
			if !owner {
				for _, action := range []string{access.NetworkPeerWrite, access.NetworkACLWrite} {
					if _, ok := item.Readiness[action]; ok {
						item.Readiness[action] = "owner_required"
					}
				}
			}
		}
		rep := reports[cl.UUID]
		if rep != nil && rep.ControlPolicy != nil {
			pol := rep.ControlPolicy
			for _, capability := range pol.Capabilities {
				if slices.Contains(actions, capability) {
					item.Capabilities = append(item.Capabilities, capability)
				}
			}
		}
		if summary && slices.Contains(actions, access.NodeRead) {
			item.monitoringFields = &monitoringFields{Region: cl.Region, OS: cl.OS, Arch: cl.Arch, CPUName: cl.CpuName, CPUCores: cl.CpuCores, MemTotal: cl.MemTotal, DiskTotal: cl.DiskTotal, Version: cl.Version}
			if rep != nil {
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
				if owner && rep.ControlPolicy != nil {
					p := rep.ControlPolicy
					item.PolicyVersion = p.Version
					item.KeyID = p.KeyID
					item.KeyMatchesHub = hubKeyID != "" && p.KeyID == hubKeyID
					if item.Online && p.Version == v2.ControlPolicyVersion && item.KeyMatchesHub && p.Node == cl.UUID && len(p.Epoch) == 32 {
						readyCount++
					}
				}
			}
		}
		out = append(out, item)
	}
	result := gin.H{"role": subject.Role, "modules": modules, "generated_at": time.Now().UTC(), "nodes": out}
	if summary {
		result["total_nodes"] = len(out)
		result["online_nodes"] = onlineCount
		result["offline_nodes"] = len(out) - onlineCount
		if owner {
			result["hub_key_id"] = hubKeyID
			result["ed25519_ready"] = readyCount
		}
	}
	api.RespondSuccess(c, result)
}
