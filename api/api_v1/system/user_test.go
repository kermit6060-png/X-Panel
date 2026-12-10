package system

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sun-panel/api/api_v1/common/base"
	"sun-panel/global"
	"sun-panel/lib/cache"
	"sun-panel/lib/cmn"
	"sun-panel/lib/cmn/systemSetting"
	"sun-panel/models"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func TestUpdatePasswordMinLengthFour(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tmpDir := t.TempDir()
	db, err := gorm.Open(sqlite.Open(filepath.Join(tmpDir, "user.db")), &gorm.Config{
		NamingStrategy: schema.NamingStrategy{SingularTable: true},
	})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&models.User{}); err != nil {
		t.Fatalf("automigrate: %v", err)
	}

	prevDB := global.Db
	prevModelsDB := models.Db
	prevUserToken := global.UserToken
	prevCUserToken := global.CUserToken
	global.Db = db
	models.Db = db
	global.UserToken = cache.NewGoCache[models.User](time.Hour, time.Minute)
	global.CUserToken = cache.NewGoCache[string](time.Hour, time.Minute)
	t.Cleanup(func() {
		global.Db = prevDB
		models.Db = prevModelsDB
		global.UserToken = prevUserToken
		global.CUserToken = prevCUserToken
		pwdFailMu.Lock()
		pwdFailMap = make(map[uint]loginAttemptRecord)
		pwdFailMu.Unlock()
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	hashedOld, err := cmn.HashPassword("1234")
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	u := models.User{
		Username: "u123",
		Password: hashedOld,
		Name:     "User",
		Status:   1,
		Role:     2,
	}
	if err := db.Create(&u).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("userInfo", u)
		c.Next()
	})
	api := UserApi{}
	r.POST("/user/updatePassword", api.UpdatePasssword)

	postUpdate := func(oldPwd, newPwd string) (int, string) {
		raw, _ := json.Marshal(map[string]string{
			"oldPassword": oldPwd,
			"newPassword": newPwd,
		})
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/user/updatePassword", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		var resp struct {
			Code int    `json:"code"`
			Msg  string `json:"msg"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response failed: %v", err)
		}
		return resp.Code, resp.Msg
	}

	// 3 位新密码被拒绝
	if code, _ := postUpdate("1234", "999"); code == 0 {
		t.Fatalf("expected 3-char new password to be rejected")
	}

	// 4 位新密码修改成功
	if code, msg := postUpdate("1234", "5678"); code != 0 {
		t.Fatalf("expected 4-char new password to succeed, got code=%d msg=%s", code, msg)
	}

	var refreshed models.User
	if err := db.Where("id = ?", u.ID).First(&refreshed).Error; err != nil {
		t.Fatalf("reload user: %v", err)
	}
	if ok, _ := cmn.VerifyPassword(refreshed.Password, "5678"); !ok {
		t.Fatalf("expected updated password '5678' to verify")
	}
}

func TestGetAuthInfoExposesMultiAccountAndPublicFlags(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tmpDir := t.TempDir()
	db, err := gorm.Open(sqlite.Open(filepath.Join(tmpDir, "auth_info.db")), &gorm.Config{
		NamingStrategy: schema.NamingStrategy{SingularTable: true},
	})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&models.User{}, &models.SystemSetting{}); err != nil {
		t.Fatalf("automigrate: %v", err)
	}

	prevDB := global.Db
	prevModelsDB := models.Db
	prevSetting := global.SystemSetting
	global.Db = db
	models.Db = db
	global.SystemSetting = &systemSetting.SystemSettingCache{
		Cache: cache.NewGoCache[interface{}](time.Hour, time.Minute),
	}
	t.Cleanup(func() {
		global.Db = prevDB
		models.Db = prevModelsDB
		global.SystemSetting = prevSetting
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	admin := models.User{Username: "admin", Name: "管理员", Status: 1, Role: 1}
	disabledPublic := models.User{Username: "disabled_pub", Name: "已停用", Status: 2, Role: 2}
	if err := db.Create(&admin).Error; err != nil {
		t.Fatalf("create admin: %v", err)
	}
	if err := db.Create(&disabledPublic).Error; err != nil {
		t.Fatalf("create disabled user: %v", err)
	}

	callAuthInfo := func(visitMode int) (int, models.User, bool, bool) {
		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set("userInfo", admin)
			if visitMode == base.VISIT_MODE_PUBLIC {
				c.Set(base.GIN_GET_VISIT_MODE, base.VISIT_MODE_PUBLIC)
			}
			c.Next()
		})
		api := UserApi{}
		r.POST("/user/getAuthInfo", api.GetAuthInfo)

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/user/getAuthInfo", bytes.NewReader([]byte(`{}`)))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)

		var resp struct {
			Code int `json:"code"`
			Data struct {
				User               models.User `json:"user"`
				VisitMode          int         `json:"visitMode"`
				MultiAccountSwitch bool        `json:"multiAccountSwitch"`
				PublicVisitEnabled bool        `json:"publicVisitEnabled"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || resp.Code != 0 {
			t.Fatalf("unexpected getAuthInfo response: %s", w.Body.String())
		}
		return resp.Data.VisitMode, resp.Data.User, resp.Data.MultiAccountSwitch, resp.Data.PublicVisitEnabled
	}

	// 1. 默认未配置时：双开关均为 false
	_, _, defaultMulti, defaultPub := callAuthInfo(base.VISIT_MODE_LOGIN)
	if defaultMulti || defaultPub {
		t.Fatalf("expected default multi=false pub=false, got multi=%v pub=%v", defaultMulti, defaultPub)
	}

	// 2. 公开账号处于停用状态时：publicVisitEnabled 必须为 false
	if err := global.SystemSetting.Set(systemSetting.PANEL_PUBLIC_USER_ID, disabledPublic.ID); err != nil {
		t.Fatalf("set disabled public user: %v", err)
	}
	_, _, _, disabledPubFlag := callAuthInfo(base.VISIT_MODE_LOGIN)
	if disabledPubFlag {
		t.Fatalf("expected publicVisitEnabled=false for disabled public user")
	}

	// 3. 开启多账号切换与启用态公开账号
	if err := global.SystemSetting.Set(systemSetting.PANEL_MULTI_ACCOUNT_SWITCH, true); err != nil {
		t.Fatalf("set multiAccountSwitch: %v", err)
	}
	if err := global.SystemSetting.Set(systemSetting.PANEL_PUBLIC_USER_ID, admin.ID); err != nil {
		t.Fatalf("set public user: %v", err)
	}

	// 登录态：返回完整身份与双布尔开关
	modeLogin, userLogin, multiLogin, pubLogin := callAuthInfo(base.VISIT_MODE_LOGIN)
	if modeLogin != base.VISIT_MODE_LOGIN || userLogin.Username != "admin" || !multiLogin || !pubLogin {
		t.Fatalf("unexpected login authInfo: mode=%d user=%+v multi=%v pub=%v", modeLogin, userLogin, multiLogin, pubLogin)
	}

	// 公开态：隐藏登录名/ID/角色，但仍正常返回双布尔开关
	modePub, userPub, multiPub, pubPub := callAuthInfo(base.VISIT_MODE_PUBLIC)
	if modePub != base.VISIT_MODE_PUBLIC || userPub.Username != "" || userPub.ID != 0 || userPub.Role != 0 || !multiPub || !pubPub {
		t.Fatalf("unexpected public authInfo: mode=%d user=%+v multi=%v pub=%v", modePub, userPub, multiPub, pubPub)
	}

	// 仅剩 1 个账号时：即使持久化值为 true，getAuthInfo 也必须返回 multiAccountSwitch=false
	if err := db.Unscoped().Delete(&disabledPublic).Error; err != nil {
		t.Fatalf("delete second user: %v", err)
	}
	_, _, multiSingle, _ := callAuthInfo(base.VISIT_MODE_LOGIN)
	if multiSingle {
		t.Fatalf("expected multiAccountSwitch=false when only 1 account remains")
	}
}
