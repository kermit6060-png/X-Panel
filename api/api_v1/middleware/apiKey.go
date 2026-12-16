package middleware

import (
	"strings"
	"sun-panel/api/api_v1/common/apiReturn"
	"sun-panel/global"
	"sun-panel/models"
	"time"

	"github.com/gin-gonic/gin"
)

// 个人 API Key 鉴权：外部智能体/脚本用 X-Api-Key 或 Authorization: Bearer xpk_... 调用。
// 权限模型是白名单：只放行书签与分组的读写接口，账号、系统设置、备份、文件等一律不给，
// 钥匙本身也不能管理钥匙。read 档只能走读接口，write 档读写都行。

var apiKeyReadPaths = map[string]bool{
	"/api/panel/itemIcon/getListWithGroups":    true,
	"/api/panel/itemIcon/getListByGroupId":     true,
	"/api/panel/itemIconGroup/getList":         true,
	"/api/panel/item/countMissingDescriptions": true,
	"/api/open/manifest":                       true,
}

var apiKeyWritePaths = map[string]bool{
	"/api/panel/itemIcon/edit":            true,
	"/api/panel/itemIcon/deletes":         true,
	"/api/panel/itemIcon/moveBatch":       true,
	"/api/panel/itemIcon/batchScale":      true,
	"/api/panel/itemIcon/addMultiple":     true,
	"/api/panel/itemIcon/saveSort":        true,
	"/api/panel/itemIcon/saveSortBatch":   true,
	"/api/panel/itemIconGroup/edit":       true,
	"/api/panel/itemIconGroup/deletes":    true,
	"/api/panel/itemIconGroup/saveSort":   true,
	"/api/panel/item/generateDescription": true,
	"/api/panel/item/classify":            true,
}

func extractApiKey(c *gin.Context) string {
	if v := strings.TrimSpace(c.GetHeader("X-Api-Key")); v != "" {
		return v
	}
	auth := strings.TrimSpace(c.GetHeader("Authorization"))
	if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		v := strings.TrimSpace(auth[7:])
		if models.IsApiKeyFormat(v) {
			return v
		}
	}
	return ""
}

// tryApiKeyAuth 处理带 API Key 的请求。
// 返回 handled=false 表示请求没带钥匙，交回原登录流程；
// handled=true 表示已处理完毕（通过时 userInfo 已设置，拒绝时已 Abort）。
func tryApiKeyAuth(c *gin.Context) (handled bool) {
	plain := extractApiKey(c)
	if plain == "" {
		return false
	}
	if !models.IsApiKeyFormat(plain) || global.Db == nil {
		apiReturn.ErrorCode(c, 1001, "invalid api key", nil)
		c.Abort()
		return true
	}

	var key models.ApiKey
	if err := global.Db.Where("key_hash = ?", models.HashApiKey(plain)).First(&key).Error; err != nil || !key.MatchesPlain(plain) {
		apiReturn.ErrorCode(c, 1001, "invalid api key", nil)
		c.Abort()
		return true
	}

	path := c.Request.URL.Path
	isRead := apiKeyReadPaths[path]
	isWrite := apiKeyWritePaths[path]
	if !isRead && !isWrite {
		apiReturn.ErrorCode(c, 1005, "api key not allowed for this endpoint", nil)
		c.Abort()
		return true
	}
	if isWrite && key.Scope != models.ApiKeyScopeWrite {
		apiReturn.ErrorCode(c, 1005, "api key scope is read-only", nil)
		c.Abort()
		return true
	}

	var user models.User
	if err := global.Db.First(&user, "id = ? AND status = 1", key.UserId).Error; err != nil {
		apiReturn.ErrorCode(c, 1004, "api key owner disabled", nil)
		c.Abort()
		return true
	}
	user.Password = ""
	user.Token = ""
	c.Set("userInfo", user)
	c.Set("apiKeyId", key.ID)
	c.Set("apiKeyScope", key.Scope)

	// 记录最近使用时间，节流到分钟级，避免每次调用都写库
	now := time.Now()
	if key.LastUsedAt == nil || now.Sub(*key.LastUsedAt) > time.Minute {
		_ = global.Db.Model(&models.ApiKey{}).Where("id = ?", key.ID).Update("last_used_at", now).Error
	}
	return true
}
