package router

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/web/api"
	"github.com/komari-monitor/komari/web/api/admin"
	"github.com/komari-monitor/komari/web/api/client"
	public_api "github.com/komari-monitor/komari/web/api/public"
	"github.com/komari-monitor/komari/web/api/terminal"
	docker_relay "github.com/komari-monitor/komari/web/docker"
	enroll_handler "github.com/komari-monitor/komari/web/enrollment"
	fabric_relay "github.com/komari-monitor/komari/web/fabric"
	"github.com/komari-monitor/komari/web/filemanager"
	"github.com/komari-monitor/komari/web/platform"
	provisionweb "github.com/komari-monitor/komari/web/provisioning"
	"github.com/komari-monitor/komari/web/public"
	jsonRpc "github.com/komari-monitor/komari/web/rpc/jsonrpc"
	"github.com/komari-monitor/komari/web/security"
)

// Register binds all HTTP, WebSocket, JSON-RPC and static frontend routes.
//
// 设计：JSON 类接口统一经声明式路由桥 jsonRpc.Bind 绑定到对应 RPC2 方法，
// 不再有 per-resource gin handler 层。仅二进制/流/重定向/特殊鉴权类接口保留为 REST handler。
func Register(r *gin.Engine) { RegisterWithProvisioning(r, nil) }

// RegisterWithProvisioning explicitly injects configuration adapters. Default
// startup supplies nil, so no signing key, migration or publisher is activated.
func RegisterWithProvisioning(r *gin.Engine, configuration *provisionweb.Handler) {
	r.Any("/ping", func(c *gin.Context) {
		c.String(200, "pong")
	})
	r.GET("/admin", func(c *gin.Context) {
		c.Redirect(http.StatusFound, "/admin/dashboard")
	})

	registerPublicRoutes(r)
	registerAgentRoutes(r)
	registerAdminRoutesWithProvisioning(r, configuration)

	public.Static(r.Group("/"), func(handlers ...gin.HandlerFunc) {
		r.NoRoute(handlers...)
	})
}

// registerPublicRoutes 公开路由。JSON 读接口经 Bind 绑定到 public: 命名空间方法。
func registerPublicRoutes(r *gin.Engine) {
	// 非 JSON / 特殊流程，保留 REST handler。
	r.POST("/api/login", public_api.Login)
	r.POST("/api/logout", security.RequireBrowserMutation(), public_api.Logout)
	registerPublicOAuthRoutes(r)
	registerPublicPluginRoutes(r)
	// 短期文件预览令牌公开下载入口，供 Office 在线预览等服务端抓取。
	r.GET("/api/preview/client/:uuid/file/download", filemanager.PreviewDownload)
	r.HEAD("/api/preview/client/:uuid/file/download", filemanager.PreviewDownload)
	// /api/clients 是 WebSocket 端点（客户端发 "get"/"get <uuid>" 拉取在线列表与最新上报），
	// 非 JSON-RPC，保留为 WS handler。
	r.GET("/api/clients", api.GetClients)

	// JSON 接口 -> RPC2。
	r.GET("/api/me", jsonRpc.Bind("public:getMe", jsonRpc.WithRaw()))
	r.GET("/api/nodes", jsonRpc.Bind("public:getNodesInformation"))
	r.GET("/api/public", jsonRpc.Bind("public:getPublicSettings"))
	r.GET("/api/version", jsonRpc.Bind("public:getVersion"))
	r.GET("/api/recent/:uuid", jsonRpc.Bind("public:getClientRecentRecords", jsonRpc.WithPath("uuid")))
	r.GET("/api/records/load", jsonRpc.Bind("public:getRecordsByUUID", jsonRpc.WithQuery("uuid", "load_type", "hours")))
	r.GET("/api/records/ping", jsonRpc.Bind("public:getPingRecords", jsonRpc.WithQuery("uuid", "task_id", "hours")))
	r.GET("/api/task/ping", jsonRpc.Bind("public:getPublicPingTasks"))

	// JSON-RPC 直连入口。
	rpcHandler := jsonRpc.NewHandler()
	r.GET("/api/rpc2", rpcHandler)
	r.POST("/api/rpc2", rpcHandler)

	// PierOps Identity P10.3: Agent enrollment endpoints over verified HTTPS.
	// Disabled cleanly (HTTP 503) when PKI is unconfigured.
	enrollGroup := r.Group("/api/enrollment/v1")
	{
		enrollGroup.POST("/bootstrap", enroll_handler.HandleBootstrap)
		enrollGroup.POST("/redeem", enroll_handler.HandleRedeem)
		enrollGroup.POST("/recover/challenge", enroll_handler.HandleRecoverChallenge)
		enrollGroup.POST("/recover/complete", enroll_handler.HandleRecoverComplete)
	}
}

// registerAgentRoutes agent（客户端）上报与拉取路由。
func registerAgentRoutes(r *gin.Engine) {
	// AutoDiscovery 注册使用独立的 Authorization key 鉴权，保留 REST handler。
	r.POST("/api/clients/register", client.RegisterClient)

	tokenAuthorized := r.Group("/api/clients", api.RequireRole(api.RoleClient))
	{
		// Agent 上报统一使用 v2 JSON-RPC。
		tokenAuthorized.GET("/v2/rpc", client.WebSocketV2RPC)
		tokenAuthorized.POST("/v2/rpc", client.UploadV2RPC)
		// File data uses a short-lived, raw HTTP stream opened by a file RPC.
		tokenAuthorized.GET("/transfer/:id", api.RequireMachineTransport(), filemanager.AgentTransfer)
		tokenAuthorized.POST("/transfer/:id", api.RequireMachineTransport(), filemanager.AgentTransfer)
		tokenAuthorized.GET("/terminal", api.RequireMachineTransport(), terminal.EstablishConnection)
	}
}

// registerAdminRoutes 管理员路由。除二进制/流类外全部经 Bind 绑定到 admin: 命名空间方法。
func registerAdminRoutes(r *gin.Engine) { registerAdminRoutesWithProvisioning(r, nil) }
func registerAdminRoutesWithProvisioning(r *gin.Engine, configuration *provisionweb.Handler) {
	g := r.Group("/api/admin", api.RequireRole(api.RoleAdmin), api.RequirePlatformAccess(), security.RequireAdminMutation())
	g.POST("/config/nodes/:uuid/publish", configuration.AdminPublish)
	g.GET("/config/nodes/:uuid/context", configuration.AdminContext)
	g.POST("/config/nodes/:uuid/preview", configuration.AdminPreview)
	g.POST("/config/nodes/:uuid/review-publish", configuration.AdminReviewedPublish)
	g.GET("/config/nodes/:uuid/current", configuration.AdminCurrent)
	g.GET("/config/nodes/:uuid/receipt", configuration.AdminReceipt)
	g.GET("/config/nodes/:uuid/active", configuration.AdminActive)
	g.GET("/access/ui", platform.AccessPage)
	g.GET("/access/ui.js", platform.AccessScript)
	g.GET("/access/signing-key", platform.SigningKeyInfo)
	g.GET("/dashboard/ui", platform.DashboardPage)
	g.GET("/dashboard/ui.js", platform.DashboardScript)
	g.GET("/dashboard/summary", platform.DashboardSummary)
	g.GET("/monitoring/probes/:uuid", platform.MonitoringProbes)
	g.POST("/monitoring/query", platform.MonitoringQuery)
	g.GET("/docker/ui", platform.DockerPage)
	g.GET("/docker/ui.js", platform.DockerScript)
	g.GET("/fabric/ui", platform.FabricPage)
	g.GET("/fabric/ui.js", platform.FabricScript)
	g.GET("/fabric/overview", fabric_relay.HandleOverview)
	g.GET("/fabric/overview/handoff", fabric_relay.HandleHandoff)
	g.GET("/fabric/networks", fabric_relay.HandleListNetworks)
	g.POST("/fabric/networks", fabric_relay.HandleCreateNetwork)
	g.GET("/fabric/networks/:id/notices", fabric_relay.HandleNotices)
	g.POST("/fabric/networks/:id/notices", fabric_relay.HandleConfigureNotices)
	g.GET("/fabric/networks/:id/patrol", fabric_relay.HandlePatrol)
	g.POST("/fabric/networks/:id/patrol", fabric_relay.HandleConfigurePatrol)
	g.GET("/fabric/networks/:id/alerts", fabric_relay.HandleAlerts)
	g.POST("/fabric/networks/:id/alerts/:alert/ack", fabric_relay.HandleAcknowledgeAlert)
	g.GET("/fabric/networks/:id/snapshots", fabric_relay.HandleListSnapshots)
	g.POST("/fabric/networks/:id/snapshots", fabric_relay.HandleCreateSnapshot)
	g.GET("/fabric/networks/:id/snapshots/:snapshot", fabric_relay.HandleSnapshot)
	g.GET("/fabric/networks/:id/allocations", fabric_relay.HandleListAllocations)
	g.POST("/fabric/networks/:id/allocate", fabric_relay.HandleAllocateNodeIP)
	g.PUT("/fabric/networks/:id/members/:uuid", fabric_relay.HandleConfigureMember)
	g.POST("/fabric/networks/:id/members/:uuid/inspection", fabric_relay.HandleMemberInspection)
	g.DELETE("/fabric/networks/:id/members/:uuid", fabric_relay.HandleDeleteMember)
	g.GET("/fabric/networks/:id/acls", fabric_relay.HandleListACLs)
	g.POST("/fabric/networks/:id/acls", fabric_relay.HandleCreateACL)
	g.DELETE("/fabric/networks/:id/acls/:rule_id", fabric_relay.HandleDeleteACL)
	g.GET("/fabric/networks/:id/plan", fabric_relay.HandlePreviewPlan)
	g.POST("/fabric/networks/:id/apply", fabric_relay.HandleApplyPlan)
	g.GET("/fabric/networks/:id/runs", fabric_relay.HandleListPlanRuns)
	g.GET("/fabric/runs/:plan_id", fabric_relay.HandleGetPlanRun)
	g.GET("/fabric/nodes/:uuid/status", fabric_relay.HandleNodeStatus)
	g.POST("/fabric/nodes/:uuid/keygen", fabric_relay.HandleNodeKeygen)
	g.POST("/fabric/nodes/:uuid/rotate-key", fabric_relay.HandleNodeRotateKey)
	g.GET("/identity/ui", platform.IdentityPage)
	g.GET("/identity/ui.js", platform.IdentityScript)
	g.GET("/identity/nodes", platform.IdentityNodes)
	g.GET("/identity/nodes/:uuid/audits", platform.IdentityAudits)
	g.POST("/identity/nodes/:uuid/manage", platform.IdentityManage)
	g.GET("/enrollment/ui", platform.EnrollmentPage)
	g.GET("/enrollment/ui.js", platform.EnrollmentScript)
	g.GET("/enrollment/grants", enroll_handler.HandleAdminListGrants)
	g.POST("/enrollment/grants", enroll_handler.HandleAdminCreateGrant)
	g.POST("/enrollment/grants/:id/revoke", enroll_handler.HandleAdminRevokeGrant)
	g.GET("/enrollment/identities", enroll_handler.HandleAdminListIdentities)
	g.GET("/enrollment/audits", enroll_handler.HandleAdminListAudits)
	g.GET("/ops/ui", platform.OpsPage)
	g.GET("/ops/ui.js", platform.OpsScript)
	g.GET("/audit/ui", platform.AuditPage)
	g.GET("/audit/ui.js", platform.AuditScript)
	g.GET("/audit/events", platform.AuditEvents)
	g.GET("/audit/events/export", platform.AuditEventsExport)
	g.GET("/audit/recordings", platform.AuditRecordings)
	g.POST("/audit/recordings/prune", platform.AuditRecordingsPrune)
	g.GET("/audit/recordings/:id", platform.AuditRecordingDetail)
	g.GET("/access/capabilities", platform.Capabilities)
	g.GET("/access/self", jsonRpc.Bind("admin:accessGetSelf"))
	g.GET("/access/users", jsonRpc.Bind("admin:accessListUsers"))
	g.POST("/access/users", api.RequireSensitive2FA(), jsonRpc.Bind("admin:accessCreateUser"))
	g.GET("/access/users/:uuid", jsonRpc.Bind("admin:accessGetPolicy", jsonRpc.WithPath("uuid")))
	g.PUT("/access/users/:uuid", api.RequireSensitive2FA(), jsonRpc.Bind("admin:accessSetPolicy", jsonRpc.WithPath("uuid")))
	g.POST("/access/audit", jsonRpc.Bind("admin:accessGetAudit"))
	admin.RegisterPprofRoutes(g)

	// --- 二进制/流/重定向类，保留 REST handler ---
	g.GET("/download/backup", admin.DownloadBackup)
	uploadHandler := admin.NewArchiveUploadHandler()
	uploadGroup := g.Group("/upload")
	{
		uploadGroup.POST("/init", uploadHandler.Init)
		uploadGroup.POST("/chunk", uploadHandler.Chunk)
		uploadGroup.POST("/merge", uploadHandler.Merge)
		uploadGroup.POST("/cancel", uploadHandler.Cancel)
	}
	g.GET("/test/geoip", jsonRpc.Bind("admin:testGeoip", jsonRpc.WithQuery("ip")))
	g.POST("/test/sendMessage", jsonRpc.Bind("admin:testSendMessage"))
	g.POST("/update/mmdb", admin.UpdateMmdbGeoIP)
	g.POST("/update/user", admin.UpdateUser)
	g.PUT("/update/favicon", admin.UploadFavicon)
	g.POST("/update/favicon", admin.DeleteFavicon)

	// theme 的安装流程通过统一的分片上传接口；其余主题接口保留 REST handler。
	theme := g.Group("/theme")
	{
		theme.GET("/list", admin.ListThemes)
		theme.POST("/delete", admin.DeleteTheme)
		theme.POST("/set", security.RequireBrowserMutation(), api.RequireSensitive2FA(), admin.SetTheme)
		theme.POST("/update", admin.UpdateTheme)
		theme.POST("/import", admin.ImportTheme)
		theme.POST("/settings", admin.UpdateThemeSettings)
		theme.GET("/market/sources", admin.ListThemeMarketSources)
		theme.POST("/market/sources", admin.CreateThemeMarketSource)
		theme.PUT("/market/sources/:id", admin.UpdateThemeMarketSource)
		theme.DELETE("/market/sources/:id", admin.DeleteThemeMarketSource)
		theme.GET("/market/catalog", admin.ListThemeMarketCatalog)
		theme.POST("/market/install", admin.InstallThemeFromMarket)
	}

	// 2FA 含二维码 PNG / 敏感操作，保留 REST handler。
	twoFactor := g.Group("/2fa")
	{
		twoFactor.GET("/status", admin.TwoFactorStatus)
		twoFactor.POST("/generate", admin.Generate2FA)
		twoFactor.POST("/cancel", admin.Cancel2FA)
		twoFactor.POST("/enable", admin.Enable2FA)
		twoFactor.POST("/disable", api.RequireSensitive2FA(), admin.Disable2FA)
	}

	// oauth2 绑定走重定向，保留 REST handler。
	oauth2 := g.Group("/oauth2")
	{
		oauth2.GET("/bind", admin.BindingExternalAccount)
		oauth2.POST("/unbind", admin.UnbindExternalAccount)
	}

	// --- 以下全部 JSON -> RPC2 ---

	// tasks（远程执行）
	task := g.Group("/task")
	{
		task.GET("/all", jsonRpc.Bind("admin:getTasks"))
		task.POST("/exec", api.RequireSensitive2FA(), jsonRpc.Bind("admin:exec"))
		task.GET("/:task_id", jsonRpc.Bind("admin:getTaskById", jsonRpc.WithPath("task_id")))
		task.GET("/:task_id/result", jsonRpc.Bind("admin:getTaskResultsByTaskId", jsonRpc.WithPath("task_id")))
		task.GET("/:task_id/result/:uuid", jsonRpc.Bind("admin:getSpecificTaskResult", jsonRpc.WithPath("task_id", "uuid")))
		task.GET("/client/:uuid", jsonRpc.Bind("admin:getTasksByClientId", jsonRpc.WithPath("uuid")))
	}

	// settings
	settings := g.Group("/settings")
	{
		settings.GET("/", jsonRpc.Bind("admin:getSettings"))
		settings.POST("/", jsonRpc.Bind("admin:editSettings"))
		settings.POST("/oidc", jsonRpc.Bind("admin:setOidcProvider"))
		settings.GET("/oidc", jsonRpc.Bind("admin:getOidcProvider", jsonRpc.WithQuery("provider")))
	}

	// database storage inspection and maintenance
	databaseGroup := g.Group("/database")
	{
		databaseGroup.GET("/size", jsonRpc.Bind("admin:getDatabaseSize"))
		databaseGroup.POST("/vacuum", jsonRpc.Bind("admin:vacuumDatabase"))
	}

	// clients
	clientGroup := g.Group("/client")
	{
		clientGroup.POST("/add", jsonRpc.Bind("admin:addClient", jsonRpc.WithFlat()))
		clientGroup.GET("/list", jsonRpc.Bind("admin:listClients", jsonRpc.WithRaw()))
		clientGroup.GET("/:uuid", jsonRpc.Bind("admin:getClient", jsonRpc.WithPath("uuid"), jsonRpc.WithRaw()))
		clientGroup.POST("/:uuid/edit", jsonRpc.Bind("admin:editClient", jsonRpc.WithPath("uuid")))
		clientGroup.POST("/:uuid/remove", jsonRpc.Bind("admin:removeClient", jsonRpc.WithPath("uuid")))
		clientGroup.GET("/:uuid/token", jsonRpc.Bind("admin:getClientToken", jsonRpc.WithPath("uuid"), jsonRpc.WithFlat()))
		clientGroup.POST("/order", jsonRpc.Bind("admin:orderClients"))
		clientGroup.POST("/:uuid/terminal/prepare", terminal.Prepare)
		clientGroup.GET("/:uuid/terminal", terminal.RequestTerminal)
		clientGroup.GET("/:uuid/docker/info", docker_relay.HandleInfo)
		clientGroup.GET("/:uuid/docker/containers", docker_relay.HandleContainers)
		clientGroup.GET("/:uuid/docker/containers/:id", docker_relay.HandleInspect)
		clientGroup.GET("/:uuid/docker/containers/:id/logs", docker_relay.HandleLogs)
		clientGroup.GET("/:uuid/docker/containers/:id/stats", docker_relay.HandleStats)
		clientGroup.POST("/:uuid/docker/containers/:id/start", docker_relay.HandleStart)
		clientGroup.POST("/:uuid/docker/containers/:id/stop", docker_relay.HandleStop)
		clientGroup.POST("/:uuid/docker/containers/:id/restart", docker_relay.HandleRestart)
		clientGroup.POST("/:uuid/file/upload", filemanager.Upload)
		clientGroup.GET("/:uuid/file/download", filemanager.Download)
		clientGroup.HEAD("/:uuid/file/download", filemanager.Download)
		clientGroup.GET("/:uuid/file/preview-token", filemanager.CreatePreviewToken)
	}

	// records
	record := g.Group("/record")
	{
		record.POST("/clear", jsonRpc.Bind("admin:clearRecords"))
		record.POST("/clear/all", jsonRpc.Bind("admin:clearAllRecords"))
	}

	// sessions
	session := g.Group("/session")
	{
		session.GET("/get", jsonRpc.Bind("admin:getSessions", jsonRpc.WithFlat()))
		session.POST("/remove", jsonRpc.Bind("admin:deleteSession"))
		session.POST("/remove/all", jsonRpc.Bind("admin:deleteAllSessions"))
	}

	g.GET("/logs", jsonRpc.Bind("admin:getLogs", jsonRpc.WithQuery("limit", "page")))

	registerAdminPluginRoutes(g)

	// notifications
	notificationGroup := g.Group("/notification")
	{
		notificationGroup.GET("/channels", jsonRpc.Bind("admin:listNotificationChannels"))
		notificationGroup.GET("/channel/configuration", jsonRpc.Bind("admin:getNotificationChannelConfiguration", jsonRpc.WithQuery("id")))
		notificationGroup.POST("/channel/configuration", jsonRpc.Bind("admin:setNotificationChannelConfiguration"))
		notificationGroup.GET("/offline", jsonRpc.Bind("admin:listOfflineNotifications"))
		notificationGroup.POST("/offline/edit", jsonRpc.Bind("admin:editOfflineNotification"))
		notificationGroup.POST("/offline/enable", jsonRpc.Bind("admin:enableOfflineNotification"))
		notificationGroup.POST("/offline/disable", jsonRpc.Bind("admin:disableOfflineNotification"))
	}

	// ping tasks
	pingTask := g.Group("/ping")
	{
		pingTask.GET("/", jsonRpc.Bind("admin:getAllPingTasks"))
		pingTask.POST("/add", jsonRpc.Bind("admin:addPingTask"))
		pingTask.POST("/delete", jsonRpc.Bind("admin:deletePingTask"))
		pingTask.POST("/edit", jsonRpc.Bind("admin:editPingTask"))
		pingTask.POST("/order", jsonRpc.Bind("admin:orderPingTask"))
	}
}
