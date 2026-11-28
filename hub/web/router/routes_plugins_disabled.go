//go:build !pierops_plugins

package router

import "github.com/gin-gonic/gin"

func registerPublicPluginRoutes(_ *gin.Engine) {}

func registerAdminPluginRoutes(_ *gin.RouterGroup) {}
