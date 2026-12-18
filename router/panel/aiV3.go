package panel

import (
	"sun-panel/api/api_v1/middleware"
	panelApi "sun-panel/api/api_v1/panel"

	"github.com/gin-gonic/gin"
)

// InitAIV3 v3.3 面板 AI（会话、确认卡）+ smart（命令面板、待整理、回收站）。
// 全部走公开模式：访客能用的只读接口在 handler 里按身份过滤，写操作 / 体检一律主人专用。
func InitAIV3(router *gin.RouterGroup) {
	chat, sm := panelApi.AIV3Handlers()
	r := router.Group("", middleware.PublicModeInterceptor)
	{
		r.POST("/panel/ai/chat", chat.Chat)
		r.GET("/panel/ai/brief", chat.Brief)
		r.GET("/panel/ai/session/:id", chat.Session)
		r.POST("/panel/ai/proposal/:id/claim", chat.Claim)
		r.POST("/panel/ai/proposal/:id/result", chat.Result)
		r.POST("/panel/ai/proposal/:id/undo", chat.Undo)
		// v3.4：对话历史列表 / 删除会话
		r.GET("/panel/ai/sessions", chat.Sessions)
		r.POST("/panel/ai/session/:id/delete", chat.SessionDelete)

		r.GET("/panel/smart/index", sm.Index)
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
		// v3.4：回收站彻底删除（仅管理员，需 confirm:true）
		r.POST("/panel/smart/trash/purge", sm.TrashPurge)
	}
}
