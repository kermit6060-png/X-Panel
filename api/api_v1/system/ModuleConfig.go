package system

import (
	"sun-panel/api/api_v1/common/apiReturn"
	"sun-panel/api/api_v1/common/base"
	"sun-panel/api/api_v1/panel/aichat"
	"sun-panel/global"
	"sun-panel/models"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
)

type ModuleConfigApi struct{}

// AIConfigName AI 设置在 module_config 里的名字。它是面板级的全局配置（所有人的对话都用管理员那一份），
// v3.5 #22：只有管理员能读完整配置和保存；普通用户、公开模式访客只能拿到去掉密钥/地址的只读摘要。
const AIConfigName = "aiConfig"

// isPanelAdmin 已登录（非公开模式访客）且是管理员
func isPanelAdmin(c *gin.Context) bool {
	if base.GetCurrentVisitMode(c) == base.VISIT_MODE_PUBLIC {
		return false
	}
	u, ok := base.GetCurrentUserInfo(c)
	return ok && u.ID != 0 && u.Role == aichat.RoleAdmin
}

// maskedAIConfig 给非管理员看的 AI 设置摘要：不含任何密钥、Base URL、代理地址
func maskedAIConfig(cfg map[string]interface{}) map[string]interface{} {
	out := map[string]interface{}{"readonly": true}
	for _, k := range []string{"provider", "model", "chatProvider", "chatModel"} {
		if v, ok := cfg[k]; ok {
			out[k] = v
		}
	}
	for _, k := range []string{"apiKey", "chatApiKey"} {
		if s, _ := cfg[k].(string); s != "" {
			out[k+"Set"] = true
		}
	}
	return out
}

func (a *ModuleConfigApi) GetByName(c *gin.Context) {
	req := models.ModuleConfig{}

	if err := c.ShouldBindWith(&req, binding.JSON); err != nil {
		apiReturn.ErrorParamFomat(c, err.Error())
		return
	}

	userInfo, _ := base.GetCurrentUserInfo(c)

	mCfg := models.ModuleConfig{}
	if req.Name == AIConfigName && !isPanelAdmin(c) {
		// 面板级配置：读管理员那一份，只给摘要
		owner := aichat.PanelConfigOwner(global.Db)
		if owner <= 0 {
			apiReturn.SuccessData(c, map[string]interface{}{"readonly": true})
			return
		}
		cfg, err := mCfg.GetConfigByUserIdAndName(global.Db, uint(owner), AIConfigName)
		if err != nil {
			apiReturn.ErrorDatabase(c, err.Error())
			return
		}
		if cfg == nil {
			cfg = map[string]interface{}{}
		}
		apiReturn.SuccessData(c, maskedAIConfig(cfg))
		return
	}
	if cfg, err := mCfg.GetConfigByUserIdAndName(global.Db, userInfo.ID, req.Name); err != nil {
		apiReturn.ErrorDatabase(c, err.Error())
		return
	} else {
		apiReturn.SuccessData(c, cfg)
		return
	}

}

func (a *ModuleConfigApi) Save(c *gin.Context) {
	req := models.ModuleConfig{}
	if err := c.ShouldBindWith(&req, binding.JSON); err != nil {
		apiReturn.ErrorParamFomat(c, err.Error())
		return
	}
	// v3.5 #22：AI 设置（全局 API Key / Base URL）只有管理员能保存
	if req.Name == AIConfigName && !isPanelAdmin(c) {
		apiReturn.ErrorNoAccess(c)
		return
	}
	userInfo, _ := base.GetCurrentUserInfo(c)
	mCfg := models.ModuleConfig{}
	mCfg.UserId = userInfo.ID
	mCfg.Value = req.Value
	mCfg.Name = req.Name

	if err := mCfg.Save(global.Db); err != nil {
		apiReturn.ErrorDatabase(c, err.Error())
		return
	}
	apiReturn.Success(c)
}
