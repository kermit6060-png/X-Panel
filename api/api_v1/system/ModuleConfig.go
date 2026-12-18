package system

import (
	"sun-panel/api/api_v1/common/apiReturn"
	"sun-panel/api/api_v1/common/base"
	"sun-panel/global"
	"sun-panel/models"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
)

type ModuleConfigApi struct{}

// aiConfig 是面板级 AI 设置（管理员那一份全站共用，含 API Key）：
// 只有登录状态的管理员能读能改。普通用户不能改，访客（公开模式，
// 哪怕公开账号本身是管理员）也不能借 getByName 把 Key 读走。
// 其他 module_config（如搜索框偏好）仍按用户各自存取，不受影响。
func aiConfigForbidden(c *gin.Context, name string) bool {
	if name != "aiConfig" {
		return false
	}
	userInfo, _ := base.GetCurrentUserInfo(c)
	return userInfo.Role != 1 || base.GetCurrentVisitMode(c) == base.VISIT_MODE_PUBLIC
}

func (a *ModuleConfigApi) GetByName(c *gin.Context) {
	req := models.ModuleConfig{}

	if err := c.ShouldBindWith(&req, binding.JSON); err != nil {
		apiReturn.ErrorParamFomat(c, err.Error())
		return
	}

	if aiConfigForbidden(c, req.Name) {
		apiReturn.ErrorCode(c, 1005, "无权操作", nil)
		return
	}

	userInfo, _ := base.GetCurrentUserInfo(c)

	mCfg := models.ModuleConfig{}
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
	if aiConfigForbidden(c, req.Name) {
		apiReturn.ErrorCode(c, 1005, "无权操作", nil)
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
