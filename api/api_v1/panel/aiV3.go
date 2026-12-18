package panel

// v3.3 面板 AI + smart 的接线：把 global.Db、当前用户、面板 AI 设置交给 aichat / smart 包。
// 业务逻辑都在 aichat、smart 子包里（不依赖全局状态，可单测）。

import (
	"context"
	"log"
	"sync"
	"time"

	"sun-panel/api/api_v1/common/base"
	"sun-panel/api/api_v1/panel/aichat"
	"sun-panel/api/api_v1/panel/smart"
	"sun-panel/global"
	"sun-panel/models"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

var (
	aiV3Once    sync.Once
	aiV3Chat    *aichat.Handlers
	aiV3Smart   *smart.Handlers
	aiV3Migrate sync.Once
)

// aiV3DB 首次使用时兜底 AutoMigrate 一次（正常情况下 initialize/database 已经建好表）。
func aiV3DB() *gorm.DB {
	db := global.Db
	if db == nil {
		return nil
	}
	aiV3Migrate.Do(func() {
		if err := models.MigrateAIV3(db); err != nil {
			log.Printf("[ai-v3] automigrate: %v", err)
		}
	})
	return db
}

func aiV3Who(c *gin.Context) aichat.Identity {
	u, _ := base.GetCurrentUserInfo(c)
	return aichat.Identity{
		UserID:   int(u.ID),
		Guest:    base.GetCurrentVisitMode(c) == base.VISIT_MODE_PUBLIC,
		IP:       c.ClientIP(),
		Role:     u.Role,
		Username: u.Username,
	}
}

func toAichatConfig(c AIConfig) aichat.AIConfig {
	return aichat.AIConfig{Provider: c.Provider, APIKey: c.APIKey, BaseURL: c.BaseURL, Model: c.Model, NewsProxy: c.NewsProxy}
}

// aiV3Config 复用 getAIConfig（读 module_config 里的 aiConfig）；对话用 Chat* 覆盖后的那套，向量用主配置。
//
// QA r3 #2：AI 设置是面板级的，一律读管理员那一份（aichat.PanelConfigOwner），不读当前登录用户自己的
// module_config —— 普通用户没有/残留了错误的 aiConfig 时会拿着无效密钥调模型（401 Invalid API key）。
// 传进来的 userID 只在库里找不到任何用户时兜底。配置只在服务端使用，不返回给任何接口。
func aiV3Config(userID int) (aichat.AIConfig, aichat.AIConfig) {
	if owner := aichat.PanelConfigOwner(aiV3DB()); owner > 0 {
		userID = owner
	}
	c := &gin.Context{}
	u := models.User{}
	u.ID = uint(userID)
	u.Role = aichat.RoleAdmin
	c.Set("userInfo", u)
	cfg := getAIConfig(c)
	return toAichatConfig(cfg.chatConfig()), toAichatConfig(cfg)
}

// AIV3Handlers 路由注册时调用；同时启动后台管家（每 30 分钟一片）。
func AIV3Handlers() (*aichat.Handlers, *smart.Handlers) {
	aiV3Once.Do(func() {
		deps := aichat.Deps{DB: aiV3DB, Who: aiV3Who, Config: aiV3Config}
		aiV3Chat = aichat.NewHandlers(deps)
		aiV3Smart = smart.NewHandlers(deps)
		smart.StartScheduler(context.Background(), aiV3DB, func(uid int) aichat.AIConfig {
			chat, _ := aiV3Config(uid)
			return chat
		}, 30*time.Minute)
	})
	return aiV3Chat, aiV3Smart
}
