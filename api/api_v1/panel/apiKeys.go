package panel

import (
	"strings"
	"sun-panel/api/api_v1/common/apiReturn"
	"sun-panel/api/api_v1/common/base"
	"sun-panel/global"
	"sun-panel/models"

	"github.com/gin-gonic/gin"
)

// 个人 API Key 管理（仅登录会话可调，API Key 本身不在白名单内，不能管理钥匙）。
type ApiKeys struct{}

const maxApiKeysPerUser = 20

func (a ApiKeys) List(c *gin.Context) {
	userInfo, _ := base.GetCurrentUserInfo(c)
	var list []models.ApiKey
	if err := global.Db.Where("user_id = ?", userInfo.ID).Order("id desc").Find(&list).Error; err != nil {
		apiReturn.ErrorDatabase(c, err.Error())
		return
	}
	apiReturn.SuccessListData(c, list, int64(len(list)))
}

func (a ApiKeys) Create(c *gin.Context) {
	userInfo, _ := base.GetCurrentUserInfo(c)
	var req struct {
		Name  string `json:"name"`
		Scope string `json:"scope"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		apiReturn.ErrorParamFomat(c, err.Error())
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len([]rune(req.Name)) > 64 {
		apiReturn.Error(c, "名称必填且不超过 64 字")
		return
	}
	if req.Scope != models.ApiKeyScopeRead && req.Scope != models.ApiKeyScopeWrite {
		apiReturn.Error(c, "scope 只能是 read 或 write")
		return
	}
	var count int64
	if err := global.Db.Model(&models.ApiKey{}).Where("user_id = ?", userInfo.ID).Count(&count).Error; err != nil {
		apiReturn.ErrorDatabase(c, err.Error())
		return
	}
	if count >= maxApiKeysPerUser {
		apiReturn.Error(c, "API Key 数量已达上限，请先吊销不用的")
		return
	}
	plain, err := models.GenerateApiKey()
	if err != nil {
		apiReturn.ErrorDatabase(c, err.Error())
		return
	}
	key := models.ApiKey{
		UserId:    userInfo.ID,
		Name:      req.Name,
		KeyHash:   models.HashApiKey(plain),
		KeyPrefix: models.ApiKeyDisplayPrefix(plain),
		Scope:     req.Scope,
	}
	if err := global.Db.Create(&key).Error; err != nil {
		apiReturn.ErrorDatabase(c, err.Error())
		return
	}
	// 明文只在本次响应出现一次，库里只有哈希
	apiReturn.SuccessData(c, gin.H{
		"id":        key.ID,
		"name":      key.Name,
		"scope":     key.Scope,
		"keyPrefix": key.KeyPrefix,
		"apiKey":    plain,
	})
}

func (a ApiKeys) Delete(c *gin.Context) {
	userInfo, _ := base.GetCurrentUserInfo(c)
	var req struct {
		Id uint `json:"id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.Id == 0 {
		apiReturn.ErrorParamFomat(c, "id required")
		return
	}
	res := global.Db.Where("id = ? AND user_id = ?", req.Id, userInfo.ID).Delete(&models.ApiKey{})
	if res.Error != nil {
		apiReturn.ErrorDatabase(c, res.Error.Error())
		return
	}
	if res.RowsAffected == 0 {
		apiReturn.ErrorDataNotFound(c)
		return
	}
	apiReturn.Success(c)
}

// Manifest 供外部智能体自发现能力：有哪些接口、什么权限、怎么带钥匙。
func (a ApiKeys) Manifest(c *gin.Context) {
	apiReturn.SuccessData(c, gin.H{
		"name":    "X-Panel Open API",
		"version": 1,
		"auth": gin.H{
			"header":      "X-Api-Key: xpk_...",
			"alternative": "Authorization: Bearer xpk_...",
			"scopes":      []string{models.ApiKeyScopeRead, models.ApiKeyScopeWrite},
		},
		"endpoints": []gin.H{
			{"method": "POST", "path": "/api/panel/itemIconGroup/getList", "scope": "read", "desc": "分组列表"},
			{"method": "POST", "path": "/api/panel/itemIcon/getListWithGroups", "scope": "read", "desc": "全部分组与站点"},
			{"method": "POST", "path": "/api/panel/itemIcon/getListByGroupId", "scope": "read", "desc": "按分组查站点"},
			{"method": "POST", "path": "/api/panel/itemIcon/edit", "scope": "write", "desc": "新增/修改站点（id 为 0 新增）"},
			{"method": "POST", "path": "/api/panel/itemIcon/deletes", "scope": "write", "desc": "批量删除站点"},
			{"method": "POST", "path": "/api/panel/itemIcon/addMultiple", "scope": "write", "desc": "批量新增站点"},
			{"method": "POST", "path": "/api/panel/itemIconGroup/edit", "scope": "write", "desc": "新增/修改分组"},
			{"method": "POST", "path": "/api/panel/itemIconGroup/deletes", "scope": "write", "desc": "删除分组"},
			{"method": "POST", "path": "/api/panel/item/classify", "scope": "write", "desc": "AI 归类：网址 -> 分组/站名/描述"},
			{"method": "POST", "path": "/api/panel/item/generateDescription", "scope": "write", "desc": "AI 生成站点描述"},
		},
	})
}
