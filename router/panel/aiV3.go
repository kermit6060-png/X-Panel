package panel

import (
	"sun-panel/api/api_v1/middleware"
	panelApi "sun-panel/api/api_v1/panel"
	"sun-panel/api/api_v1/panel/aichat"
	"sun-panel/api/api_v1/panel/smart"

	"github.com/gin-gonic/gin"
)

// InitAIV3 v3.3 面板 AI（会话、确认卡）+ smart（命令面板、待整理、回收站）。
// 全部走公开模式：访客能用的只读接口在 handler 里按身份过滤，写操作 / 体检一律主人专用。
func InitAIV3(router *gin.RouterGroup) {
	chat, sm := panelApi.AIV3Handlers()

	// 首页附属的只读接口：公开模式拦截器拒绝（未登录且没开公开模式 / 过期 token）时不回 1001，
	// 改回成功 + 空数据，避免 SPA 把访客当成登录过期跳登录页（QA r2 #5）。放行时与原来完全一样（访客只拿公开数据）。
	router.GET("/panel/ai/brief", aichat.GuestTolerant(middleware.PublicModeInterceptor, chat.Brief, aichat.BriefAnonymous))
	router.GET("/panel/smart/index", aichat.GuestTolerant(middleware.PublicModeInterceptor, sm.Index, smart.IndexAnonymous))

	r := router.Group("", middleware.PublicModeInterceptor)
	{
		r.POST("/panel/ai/chat", chat.Chat)
		r.GET("/panel/ai/session/:id", chat.Session)
		r.POST("/panel/ai/proposal/:id/claim", chat.Claim)
		r.POST("/panel/ai/proposal/:id/result", chat.Result)
		r.POST("/panel/ai/proposal/:id/undo", chat.Undo)

		r.GET("/panel/smart/semantic", sm.Semantic)
		r.POST("/panel/smart/inspect", sm.Inspect)
		r.GET("/panel/smart/suggest", sm.Suggest)
		r.POST("/panel/smart/click", sm.Click)
		r.GET("/panel/smart/inbox", sm.Inbox)
		r.POST("/panel/smart/inbox/apply", sm.InboxApply)
		r.POST("/panel/smart/inbox/dismiss", sm.InboxDismiss)
		r.POST("/panel/smart/housekeeper/run", sm.HousekeeperRun)
		r.GET("/panel/smart/trash", sm.TrashList)
		r.POST("/panel/smart/trash/restore", sm.TrashRestore)
	}
}
