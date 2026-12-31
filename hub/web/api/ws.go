package api

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/database/clients"
	"github.com/komari-monitor/komari/internal/access"
	"github.com/komari-monitor/komari/internal/config"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	agent_runtime "github.com/komari-monitor/komari/web/agent"
)

func GetClients(c *gin.Context) {
	// 升级到ws
	if !IsWebSocketUpgrade(c) {
		c.JSON(http.StatusBadRequest, gin.H{"status": "error", "error": "Require WebSocket upgrade"})
		return
	}
	// Upgrade the HTTP connection to a WebSocket connection
	conn, err := UpgradeSafeConn(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"status": "error", "error": "Failed to upgrade to WebSocket." + err.Error()})
		return
	}
	defer conn.Close()

	// 请求
	for {
		var resp struct {
			Online []string             `json:"online"` // 已建立连接的客户端uuid列表
			Data   map[string]v2.Report `json:"data"`   // 最后上报的数据
		}

		resp.Online = []string{}
		resp.Data = map[string]v2.Report{}

		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		// The handshake can predate logout, a private-site switch or share expiry.
		private, err := config.GetAs[bool](config.PrivateSiteKey, false)
		if err != nil || (private && !hasTempAccess(c) && access.Default().Check(OperationMeta(c), access.Self, "") != nil) {
			return
		}
		visible, err := clients.PublicIDs()
		if err != nil {
			return
		}
		message := string(data)

		uuID := ""
		if message != "get" { // 非请求全部内容
			if strings.HasPrefix(message, "get ") {
				uuID = strings.TrimSpace(strings.TrimPrefix(message, "get "))
			} else {
				conn.WriteJSON(gin.H{"status": "error", "error": "Invalid message"})
				continue
			}
		}

		// 在线客户端uuid列表（WebSocket 与非 WebSocket）
		for _, key := range agent_runtime.GetAllOnlineUUIDs() {
			if !visible[key] {
				continue
			}
			if uuID != "" && key != uuID {
				continue
			}
			resp.Online = append(resp.Online, key)
		}

		//过往节点数据信息
		for key, report := range agent_runtime.GetLatestReport() {
			if !visible[key] {
				continue
			}
			if uuID != "" && key != uuID {
				continue
			}

			resp.Data[key] = PublicReport(*report)
		}

		err = conn.WriteJSON(gin.H{"status": "success", "data": resp})
		if err != nil {
			return
		}
	}
}

// PublicReport excludes control-plane metadata and arbitrary Agent messages.
// Keep zero measurements intact and never modify the Agent's cached report.
func PublicReport(r v2.Report) v2.Report {
	return v2.Report{CPU: r.CPU, Ram: r.Ram, Swap: r.Swap, Load: r.Load, Disk: r.Disk, Network: r.Network,
		Connections: r.Connections, GPU: r.GPU, Uptime: r.Uptime, Process: r.Process, UpdatedAt: r.UpdatedAt}
}
