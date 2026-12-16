package panel

import (
	"sun-panel/api/api_v1"
	"sun-panel/api/api_v1/middleware"

	"github.com/gin-gonic/gin"
)

func InitApiKeys(router *gin.RouterGroup) {
	apiKeys := api_v1.ApiGroupApp.ApiPanel.ApiKeys
	r := router.Group("", middleware.LoginInterceptor)
	{
		r.POST("/panel/apiKeys/list", apiKeys.List)
		r.POST("/panel/apiKeys/create", apiKeys.Create)
		r.POST("/panel/apiKeys/delete", apiKeys.Delete)
		r.GET("/open/manifest", apiKeys.Manifest)
	}
}
