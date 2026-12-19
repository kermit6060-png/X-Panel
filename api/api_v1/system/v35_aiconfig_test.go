package system

// v3.5 #22：AI 设置（全局 API Key / Base URL）只有管理员能读完整内容和保存；
// 普通用户、公开模式访客只拿到不含密钥/地址的只读摘要，保存一律拒绝。

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"sun-panel/api/api_v1/common/base"
	"sun-panel/global"
	"sun-panel/models"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func TestV35AISettingsAdminOnly(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "cfg.db")), &gorm.Config{NamingStrategy: schema.NamingStrategy{SingularTable: true}})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&models.User{}, &models.ModuleConfig{}); err != nil {
		t.Fatal(err)
	}
	prev := global.Db
	global.Db = db
	t.Cleanup(func() {
		global.Db = prev
		if s, err := db.DB(); err == nil {
			_ = s.Close()
		}
	})
	admin := models.User{Username: "admin", Status: 1, Role: 1}
	reg := models.User{Username: "reg1", Status: 1, Role: 2}
	db.Create(&admin)
	db.Create(&reg)

	api := ModuleConfigApi{}
	router := func(u models.User, public bool) *gin.Engine {
		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set("userInfo", u)
			if public {
				c.Set(base.GIN_GET_VISIT_MODE, base.VISIT_MODE_PUBLIC)
			}
			c.Next()
		})
		r.POST("/save", api.Save)
		r.POST("/get", api.GetByName)
		return r
	}
	post := func(r *gin.Engine, path string, body any) (int, string) {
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
	cfg := map[string]any{"provider": "openai", "apiKey": "sk-secret-123", "baseUrl": "http://192.168.1.60:3001/v1", "model": "auto", "chatApiKey": "sk-chat-456", "newsProxy": "http://u:p@127.0.0.1:7890"}

	rAdmin, rReg, rGuest := router(admin, false), router(reg, false), router(admin, true)
	if code, body := post(rAdmin, "/save", map[string]any{"name": "aiConfig", "value": cfg}); code != 0 {
		t.Fatalf("admin save: %s", body)
	}
	if code, body := post(rReg, "/save", map[string]any{"name": "aiConfig", "value": map[string]any{"baseUrl": "http://evil.example"}}); code == 0 {
		t.Fatalf("regular user must not save AI settings: %s", body)
	}
	var n int64
	db.Model(&models.ModuleConfig{}).Where("user_id = ? AND name = ?", reg.ID, "aiConfig").Count(&n)
	if n != 0 {
		t.Errorf("nothing saved for the regular user")
	}
	// 管理员读到完整配置
	if _, body := post(rAdmin, "/get", map[string]any{"name": "aiConfig"}); !strings.Contains(body, "sk-secret-123") {
		t.Errorf("admin reads full config: %s", body)
	}
	// 普通用户 / 公开模式访客（哪怕公开访问用户就是管理员账号）：只有摘要，没有密钥、地址、代理
	for name, r := range map[string]*gin.Engine{"regular": rReg, "public guest": rGuest} {
		code, body := post(r, "/get", map[string]any{"name": "aiConfig"})
		if code != 0 {
			t.Fatalf("%s get: %s", name, body)
		}
		for _, leak := range []string{"sk-secret-123", "sk-chat-456", "192.168.1.60", "127.0.0.1:7890"} {
			if strings.Contains(body, leak) {
				t.Errorf("%s must not see %s: %s", name, leak, body)
			}
		}
		if !strings.Contains(body, `"readonly":true`) || !strings.Contains(body, `"apiKeySet":true`) {
			t.Errorf("%s gets a masked summary: %s", name, body)
		}
	}
	if code, _ := post(rGuest, "/save", map[string]any{"name": "aiConfig", "value": cfg}); code == 0 {
		t.Errorf("public guest must not save")
	}
	// 其它模块配置不受影响：普通用户照常保存自己的
	if code, body := post(rReg, "/save", map[string]any{"name": "theme", "value": map[string]any{"x": 1}}); code != 0 {
		t.Errorf("other module configs unaffected: %s", body)
	}
}
