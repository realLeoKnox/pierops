//go:build !pierops_oauth

package router

import "github.com/gin-gonic/gin"

func registerPublicOAuthRoutes(_ *gin.Engine) {}
