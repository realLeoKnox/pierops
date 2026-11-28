//go:build pierops_plugins

package router

import (
	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/web/api/admin"
	public_api "github.com/komari-monitor/komari/web/api/public"
	jsonRpc "github.com/komari-monitor/komari/web/rpc/jsonrpc"
)

func registerPublicPluginRoutes(r *gin.Engine) {
	// 插件公开页面（visibility=public 的 iframe 页面），无需鉴权。
	r.GET("/api/plugin/:short/*filepath", public_api.ServePluginFile)
}

func registerAdminPluginRoutes(g *gin.RouterGroup) {
	// plugins: 安装流程通过统一的分片上传接口，启停/列表/日志走 RPC2，市场对齐主题市场。
	pluginGroup := g.Group("/plugin")
	{
		pluginGroup.GET("/list", jsonRpc.Bind("admin:listPlugins"))
		pluginGroup.POST("/enabled", jsonRpc.Bind("admin:setPluginEnabled"))
		pluginGroup.GET("/logs", jsonRpc.Bind("admin:getPluginLogs", jsonRpc.WithQuery("short")))
		pluginGroup.GET("/market/sources", admin.ListPluginMarketSources)
		pluginGroup.POST("/market/sources", admin.CreatePluginMarketSource)
		pluginGroup.PUT("/market/sources/:id", admin.UpdatePluginMarketSource)
		pluginGroup.DELETE("/market/sources/:id", admin.DeletePluginMarketSource)
		pluginGroup.GET("/market/catalog", admin.ListPluginMarketCatalog)
		pluginGroup.POST("/market/install", admin.InstallPluginFromMarket)
		pluginGroup.POST("/delete", jsonRpc.Bind("admin:deletePlugin"))
		pluginGroup.GET("/configuration", jsonRpc.Bind("admin:getPluginConfiguration", jsonRpc.WithQuery("short")))
		pluginGroup.POST("/configuration", jsonRpc.Bind("admin:setPluginConfiguration"))
		// 插件注入的管理页面静态文件
		pluginGroup.GET("/:short/*filepath", admin.ServePluginFile)
	}
}
