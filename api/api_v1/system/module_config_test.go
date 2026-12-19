package system

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sun-panel/api/api_v1/common/base"
	"sun-panel/global"
	"sun-panel/models"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

// AI 设置（aiConfig）是面板级全局配置：普通用户不能读不能改，
// 访客（公开模式，哪怕公开账号是管理员）不能借 getByName 读走 API Key；
// 管理员正常读写；其他 module_config 不受影响。
func TestModuleConfigAIConfigAdminOnly(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "mc.db")), &gorm.Config{
		NamingStrategy: schema.NamingStrategy{SingularTable: true},
	})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&models.ModuleConfig{}); err != nil {
		t.Fatalf("automigrate: %v", err)
	}
	prevDB := global.Db
	global.Db = db
	t.Cleanup(func() {
		global.Db = prevDB
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	admin := models.User{Username: "admin", Role: 1, Status: 1}
	admin.ID = 1
	regular := models.User{Username: "qa-user", Role: 2, Status: 1}
	regular.ID = 2

	// 管理员先存一份 aiConfig
	seed := models.ModuleConfig{UserId: 1, Name: "aiConfig", Value: map[string]interface{}{"apiKey": "sk-test-secret", "model": "m1"}}
	if err := seed.Save(db); err != nil {
		t.Fatalf("seed aiConfig: %v", err)
	}

	api := ModuleConfigApi{}
	call := func(user models.User, public bool, path string, body map[string]interface{}) (int, string) {
		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set("userInfo", user)
			if public {
				c.Set(base.GIN_GET_VISIT_MODE, base.VISIT_MODE_PUBLIC)
			}
			c.Next()
		})
		r.POST("/get", api.GetByName)
		r.POST("/save", api.Save)
		raw, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		var resp struct {
			Code int `json:"code"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &resp)
		return resp.Code, w.Body.String()
	}

	// 普通用户读 aiConfig：v3.6 起按 v3.5 口径只给只读摘要（readonly），响应里不能出现 Key
	if code, body := call(regular, false, "/get", map[string]interface{}{"name": "aiConfig"}); !(code == 1005 || (code == 0 && strings.Contains(body, "readonly"))) || strings.Contains(body, "sk-test-secret") {
		t.Fatalf("regular get aiConfig: code=%d body=%s", code, body)
	}
	// 普通用户改 aiConfig：拒绝，库里管理员那份不变、自己名下也不落行
	if code, _ := call(regular, false, "/save", map[string]interface{}{"name": "aiConfig", "value": map[string]interface{}{"apiKey": "sk-evil"}}); code != 1005 {
		t.Fatalf("regular save aiConfig: code=%d", code)
	}
	var rows []models.ModuleConfig
	db.Find(&rows)
	if len(rows) != 1 || rows[0].UserId != 1 || !strings.Contains(rows[0].ValueJson, "sk-test-secret") {
		t.Fatalf("aiConfig rows changed by regular user: %+v", rows)
	}
	// 访客（公开模式，公开账号是管理员）读 aiConfig：只读摘要或拒绝，不漏 Key
	if code, body := call(admin, true, "/get", map[string]interface{}{"name": "aiConfig"}); !(code == 1005 || (code == 0 && strings.Contains(body, "readonly"))) || strings.Contains(body, "sk-test-secret") {
		t.Fatalf("guest get aiConfig: code=%d body=%s", code, body)
	}
	// 管理员读/改 aiConfig：正常
	if code, body := call(admin, false, "/get", map[string]interface{}{"name": "aiConfig"}); code != 0 || !strings.Contains(body, "m1") {
		t.Fatalf("admin get aiConfig: code=%d body=%s", code, body)
	}
	if code, _ := call(admin, false, "/save", map[string]interface{}{"name": "aiConfig", "value": map[string]interface{}{"apiKey": "sk-test-secret", "model": "m2"}}); code != 0 {
		t.Fatalf("admin save aiConfig: code=%d", code)
	}
	// 普通用户自己的其他 module_config 不受影响
	if code, _ := call(regular, false, "/save", map[string]interface{}{"name": "deskModuleSearchBox", "value": map[string]interface{}{"engine": "bing"}}); code != 0 {
		t.Fatalf("regular save own config: code=%d", code)
	}
	if code, body := call(regular, false, "/get", map[string]interface{}{"name": "deskModuleSearchBox"}); code != 0 || !strings.Contains(body, "bing") {
		t.Fatalf("regular get own config: code=%d body=%s", code, body)
	}
}
