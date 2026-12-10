package panel

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sun-panel/api/api_v1/middleware"
	"sun-panel/global"
	"sun-panel/lib/cache"
	"sun-panel/lib/cmn"
	"sun-panel/lib/cmn/systemSetting"
	"sun-panel/models"
	"testing"
	"time"
)

func TestUsersCreateAndUpdateLengthValidation(t *testing.T) {
	db, _ := setupPanelTestEnv(t)

	prevModelsDB := models.Db
	prevUserToken := global.UserToken
	models.Db = db
	global.UserToken = cache.NewGoCache[models.User](time.Hour, time.Minute)
	t.Cleanup(func() {
		models.Db = prevModelsDB
		global.UserToken = prevUserToken
	})

	admin := models.User{
		Username: "admin",
		Password: cmn.PasswordEncryption("admin123"),
		Name:     "Admin",
		Status:   1,
		Role:     1,
	}
	if err := db.Create(&admin).Error; err != nil {
		t.Fatalf("create admin failed: %v", err)
	}

	r := newTestRouterWithUser(admin)
	api := UsersApi{}
	r.POST("/users/create", api.Create)
	r.POST("/users/update", api.Update)

	postJSON := func(path string, body map[string]any) (int, string) {
		raw, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		var resp struct {
			Code int    `json:"code"`
			Msg  string `json:"msg"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response from %s failed: %v (body=%s)", path, err, w.Body.String())
		}
		return resp.Code, resp.Msg
	}

	// 3 字符账号被拒绝
	if code, _ := postJSON("/users/create", map[string]any{
		"username": "abc",
		"password": "1234",
		"name":     "Short",
		"role":     2,
	}); code == 0 {
		t.Fatalf("expected 3-char username to be rejected")
	}

	// 3 位密码被拒绝
	if code, _ := postJSON("/users/create", map[string]any{
		"username": "abcd",
		"password": "123",
		"name":     "ShortPwd",
		"role":     2,
	}); code == 0 {
		t.Fatalf("expected 3-char password to be rejected")
	}

	// 4 字符账号 + 4 位密码创建成功
	if code, msg := postJSON("/users/create", map[string]any{
		"username": "abcd",
		"password": "1234",
		"name":     "Four",
		"role":     2,
	}); code != 0 {
		t.Fatalf("expected 4-char username and 4-char password to succeed, got code=%d msg=%s", code, msg)
	}

	var created models.User
	if err := db.Where("username = ?", "abcd").First(&created).Error; err != nil {
		t.Fatalf("query created user failed: %v", err)
	}
	if ok, _ := cmn.VerifyPassword(created.Password, "1234"); !ok {
		t.Fatalf("expected created password '1234' to verify")
	}

	// 编辑时 3 字符账号被拒绝
	if code, _ := postJSON("/users/update", map[string]any{
		"id":       created.ID,
		"username": "xyz",
		"name":     "Updated",
		"role":     2,
	}); code == 0 {
		t.Fatalf("expected 3-char username update to be rejected")
	}

	// 编辑时 3 位密码被拒绝
	if code, _ := postJSON("/users/update", map[string]any{
		"id":       created.ID,
		"username": "wxyz",
		"password": "999",
		"name":     "Updated",
		"role":     2,
	}); code == 0 {
		t.Fatalf("expected 3-char password update to be rejected")
	}

	// 编辑时 4 字符账号 + 4 位密码更新成功
	if code, msg := postJSON("/users/update", map[string]any{
		"id":       created.ID,
		"username": "wxyz",
		"password": "5678",
		"name":     "Updated",
		"role":     2,
	}); code != 0 {
		t.Fatalf("expected 4-char username and 4-char password update to succeed, got code=%d msg=%s", code, msg)
	}

	var updated models.User
	if err := db.Where("id = ?", created.ID).First(&updated).Error; err != nil {
		t.Fatalf("query updated user failed: %v", err)
	}
	if updated.Username != "wxyz" {
		t.Fatalf("expected updated username 'wxyz', got %q", updated.Username)
	}
	if ok, _ := cmn.VerifyPassword(updated.Password, "5678"); !ok {
		t.Fatalf("expected updated password '5678' to verify")
	}
}

func TestUsersDeleteAndRecreateSameUsername(t *testing.T) {
	db, _ := setupPanelTestEnv(t)
	if err := db.AutoMigrate(&models.ModuleConfig{}); err != nil {
		t.Fatalf("automigrate module_config failed: %v", err)
	}

	prevModelsDB := models.Db
	prevUserToken := global.UserToken
	models.Db = db
	global.UserToken = cache.NewGoCache[models.User](time.Hour, time.Minute)
	t.Cleanup(func() {
		models.Db = prevModelsDB
		global.UserToken = prevUserToken
	})

	admin := models.User{
		Username: "admin",
		Password: cmn.PasswordEncryption("admin123"),
		Name:     "Admin",
		Status:   1,
		Role:     1,
	}
	if err := db.Create(&admin).Error; err != nil {
		t.Fatalf("create admin failed: %v", err)
	}

	r := newTestRouterWithUser(admin)
	api := UsersApi{}
	r.POST("/users/create", api.Create)
	r.POST("/users/update", api.Update)
	r.POST("/users/deletes", api.Deletes)

	postJSON := func(path string, body map[string]any) (int, string) {
		raw, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		var resp struct {
			Code int    `json:"code"`
			Msg  string `json:"msg"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response from %s failed: %v (body=%s)", path, err, w.Body.String())
		}
		return resp.Code, resp.Msg
	}

	// 1. 创建 -> 删除 -> 立即重建同名账号
	if code, msg := postJSON("/users/create", map[string]any{
		"username": "lihong",
		"password": "password123",
		"name":     "lihong",
		"role":     2,
	}); code != 0 {
		t.Fatalf("initial create failed: code=%d msg=%s", code, msg)
	}

	var first models.User
	if err := db.Where("username = ?", "lihong").First(&first).Error; err != nil {
		t.Fatalf("query created lihong failed: %v", err)
	}

	if code, msg := postJSON("/users/deletes", map[string]any{
		"userIds": []uint{first.ID},
	}); code != 0 {
		t.Fatalf("delete lihong failed: code=%d msg=%s", code, msg)
	}

	// 确认已物理删除，不再残留软删除占位行
	var unscopedCount int64
	if err := db.Unscoped().Model(&models.User{}).Where("username = ?", "lihong").Count(&unscopedCount).Error; err != nil {
		t.Fatalf("unscoped count failed: %v", err)
	}
	if unscopedCount != 0 {
		t.Fatalf("expected user 'lihong' to be hard-deleted, got count=%d", unscopedCount)
	}

	if code, msg := postJSON("/users/create", map[string]any{
		"username": "lihong",
		"password": "password456",
		"name":     "lihong2",
		"role":     2,
	}); code != 0 {
		t.Fatalf("recreate lihong after delete failed: code=%d msg=%s", code, msg)
	}

	// 2. 模拟历史老库遗留的软删除记录，新建同名账号应自动清理并成功创建
	legacyUser := models.User{
		Username: "legacy_ghost",
		Password: cmn.PasswordEncryption("123456"),
		Name:     "Legacy",
		Status:   1,
		Role:     2,
	}
	if err := db.Create(&legacyUser).Error; err != nil {
		t.Fatalf("seed legacy user failed: %v", err)
	}
	if err := db.Delete(&legacyUser).Error; err != nil {
		t.Fatalf("soft-delete legacy user failed: %v", err)
	}

	if code, msg := postJSON("/users/create", map[string]any{
		"username": "legacy_ghost",
		"password": "newpassword",
		"name":     "LegacyReborn",
		"role":     2,
	}); code != 0 {
		t.Fatalf("create over legacy soft-deleted user failed: code=%d msg=%s", code, msg)
	}

	// 3. 模拟历史老库软删除记录，将现有用户改名为该账号也应自动清理并成功更新
	legacyRename := models.User{
		Username: "legacy_rename",
		Password: cmn.PasswordEncryption("123456"),
		Name:     "RenameGhost",
		Status:   1,
		Role:     2,
	}
	if err := db.Create(&legacyRename).Error; err != nil {
		t.Fatalf("seed legacy rename user failed: %v", err)
	}
	if err := db.Delete(&legacyRename).Error; err != nil {
		t.Fatalf("soft-delete legacy rename user failed: %v", err)
	}

	var recreated models.User
	if err := db.Where("username = ?", "lihong").First(&recreated).Error; err != nil {
		t.Fatalf("query recreated lihong failed: %v", err)
	}
	if code, msg := postJSON("/users/update", map[string]any{
		"id":       recreated.ID,
		"username": "legacy_rename",
		"name":     "Renamed",
		"role":     2,
	}); code != 0 {
		t.Fatalf("update username over legacy soft-deleted user failed: code=%d msg=%s", code, msg)
	}
}

func TestUsersMultiAccountSwitchGetAndSet(t *testing.T) {
	db, _ := setupPanelTestEnv(t)
	if err := db.AutoMigrate(&models.SystemSetting{}, &models.ModuleConfig{}); err != nil {
		t.Fatalf("automigrate system_setting/module_config failed: %v", err)
	}

	prevModelsDB := models.Db
	prevSetting := global.SystemSetting
	prevUserToken := global.UserToken
	models.Db = db
	global.SystemSetting = &systemSetting.SystemSettingCache{
		Cache: cache.NewGoCache[interface{}](time.Hour, time.Minute),
	}
	global.UserToken = cache.NewGoCache[models.User](time.Hour, time.Minute)
	t.Cleanup(func() {
		models.Db = prevModelsDB
		global.SystemSetting = prevSetting
		global.UserToken = prevUserToken
	})

	admin := models.User{
		Username: "admin_multi",
		Password: cmn.PasswordEncryption("123456"),
		Name:     "Admin",
		Status:   1,
		Role:     1,
	}
	if err := db.Create(&admin).Error; err != nil {
		t.Fatalf("create admin failed: %v", err)
	}

	r := newTestRouterWithUser(admin)
	api := UsersApi{}
	r.POST("/users/getMultiAccountSwitch", middleware.AdminInterceptor, api.GetMultiAccountSwitch)
	r.POST("/users/setMultiAccountSwitch", middleware.AdminInterceptor, api.SetMultiAccountSwitch)
	r.POST("/users/deletes", middleware.AdminInterceptor, api.Deletes)

	readFlag := func() (bool, int64) {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/users/getMultiAccountSwitch", bytes.NewReader([]byte(`{}`)))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		var resp struct {
			Code int `json:"code"`
			Data struct {
				Enabled        bool  `json:"enabled"`
				TotalUserCount int64 `json:"totalUserCount"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || resp.Code != 0 {
			t.Fatalf("unexpected getMultiAccountSwitch response: %s", w.Body.String())
		}
		return resp.Data.Enabled, resp.Data.TotalUserCount
	}

	writeFlagRaw := func(enabled bool) (int, bool) {
		raw, _ := json.Marshal(map[string]any{"enabled": enabled})
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/users/setMultiAccountSwitch", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		var resp struct {
			Code int `json:"code"`
			Data struct {
				Enabled bool `json:"enabled"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode setMultiAccountSwitch(%v) failed: %v (body=%s)", enabled, err, w.Body.String())
		}
		return resp.Code, resp.Data.Enabled
	}

	writeFlag := func(enabled bool) {
		code, gotEnabled := writeFlagRaw(enabled)
		if code != 0 || gotEnabled != enabled {
			t.Fatalf("unexpected setMultiAccountSwitch(%v): code=%d enabled=%v", enabled, code, gotEnabled)
		}
	}

	// 1. 默认关闭，且仅 1 个账号时拒绝开启
	if enabled, total := readFlag(); enabled || total != 1 {
		t.Fatalf("expected default enabled=false total=1, got enabled=%v total=%d", enabled, total)
	}
	if code, _ := writeFlagRaw(true); code == 0 {
		t.Fatalf("expected enabling multiAccountSwitch to be rejected when only 1 account exists")
	}
	if enabled, _ := readFlag(); enabled {
		t.Fatalf("expected multiAccountSwitch to remain false after single-account rejection")
	}

	// 2. 新增第 2 个普通账号后，允许开启并持久化读回
	regular := models.User{
		Username: "regular_multi",
		Password: cmn.PasswordEncryption("123456"),
		Name:     "Regular",
		Status:   1,
		Role:     2,
	}
	if err := db.Create(&regular).Error; err != nil {
		t.Fatalf("create regular user failed: %v", err)
	}

	writeFlag(true)
	if enabled, total := readFlag(); !enabled || total != 2 {
		t.Fatalf("expected enabled=true total=2 after enabling, got enabled=%v total=%d", enabled, total)
	}

	// 3. 缺少 enabled 字段必须拒绝，不得静默关闭已开启的开关
	wMissing := httptest.NewRecorder()
	reqMissing := httptest.NewRequest(http.MethodPost, "/users/setMultiAccountSwitch", bytes.NewReader([]byte(`{}`)))
	reqMissing.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(wMissing, reqMissing)
	var missingResp struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(wMissing.Body.Bytes(), &missingResp); err != nil || missingResp.Code == 0 {
		t.Fatalf("expected missing enabled payload to be rejected, got: %s", wMissing.Body.String())
	}
	if enabled, _ := readFlag(); !enabled {
		t.Fatalf("expected multiAccountSwitch to remain true after rejected missing-field request")
	}

	// 4. 非管理员访问必须被 AdminInterceptor 拦截返回 1005
	rReg := newTestRouterWithUser(regular)
	rReg.POST("/users/getMultiAccountSwitch", middleware.AdminInterceptor, api.GetMultiAccountSwitch)
	rReg.POST("/users/setMultiAccountSwitch", middleware.AdminInterceptor, api.SetMultiAccountSwitch)
	for _, endpoint := range []string{"/users/getMultiAccountSwitch", "/users/setMultiAccountSwitch"} {
		wReg := httptest.NewRecorder()
		reqReg := httptest.NewRequest(http.MethodPost, endpoint, bytes.NewReader([]byte(`{"enabled":false}`)))
		reqReg.Header.Set("Content-Type", "application/json")
		rReg.ServeHTTP(wReg, reqReg)
		var regResp struct {
			Code int `json:"code"`
		}
		if err := json.Unmarshal(wReg.Body.Bytes(), &regResp); err != nil || regResp.Code != 1005 {
			t.Fatalf("expected 1005 for regular user on %s, got: %s", endpoint, wReg.Body.String())
		}
	}

	// 5. 删除第 2 个账号仅剩 1 个账号时：自动持久化关闭多账号切换，且不可再开启
	delPayload, _ := json.Marshal(map[string]any{"userIds": []uint{regular.ID}})
	wDel := httptest.NewRecorder()
	reqDel := httptest.NewRequest(http.MethodPost, "/users/deletes", bytes.NewReader(delPayload))
	reqDel.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(wDel, reqDel)
	var delResp struct {
		Code int `json:"code"`
		Data struct {
			RemainingUserCount int64 `json:"remainingUserCount"`
			MultiAccountSwitch bool  `json:"multiAccountSwitch"`
		} `json:"data"`
	}
	if err := json.Unmarshal(wDel.Body.Bytes(), &delResp); err != nil || delResp.Code != 0 {
		t.Fatalf("delete second user failed: %s", wDel.Body.String())
	}
	if delResp.Data.RemainingUserCount != 1 || delResp.Data.MultiAccountSwitch {
		t.Fatalf("expected remainingUserCount=1 multiAccountSwitch=false after delete, got %+v", delResp.Data)
	}
	if systemSetting.GetMultiAccountSwitchEnabled(global.SystemSetting) {
		t.Fatalf("expected persisted PANEL_MULTI_ACCOUNT_SWITCH to be auto-disabled when only 1 user remains")
	}
	if enabled, total := readFlag(); enabled || total != 1 {
		t.Fatalf("expected enabled=false total=1 after deleting down to 1 user, got enabled=%v total=%d", enabled, total)
	}
	if code, _ := writeFlagRaw(true); code == 0 {
		t.Fatalf("expected re-enabling to be rejected when only 1 account remains")
	}
}

func TestUsersSloganAdminOnlyAndSanitization(t *testing.T) {
	db, _ := setupPanelTestEnv(t)
	if err := db.AutoMigrate(&models.SystemSetting{}); err != nil {
		t.Fatalf("automigrate system_setting failed: %v", err)
	}
	prevModelsDB := models.Db
	prevSetting := global.SystemSetting
	models.Db = db
	global.SystemSetting = &systemSetting.SystemSettingCache{}
	t.Cleanup(func() {
		models.Db = prevModelsDB
		global.SystemSetting = prevSetting
	})

	admin := models.User{
		Username: "admin_slogan",
		Password: cmn.PasswordEncryption("123456"),
		Name:     "Admin",
		Status:   1,
		Role:     1,
	}
	regular := models.User{
		Username: "regular_slogan",
		Password: cmn.PasswordEncryption("123456"),
		Name:     "Regular",
		Status:   1,
		Role:     2,
	}
	db.Create(&admin)
	db.Create(&regular)

	api := UsersApi{}
	rAdmin := newTestRouterWithUser(admin)
	rAdmin.POST("/users/getSlogan", middleware.AdminInterceptor, api.GetSlogan)
	rAdmin.POST("/users/setSlogan", middleware.AdminInterceptor, api.SetSlogan)

	readSlogans := func() systemSetting.SloganConfig {
		w := httptest.NewRecorder()
		rAdmin.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/users/getSlogan", nil))
		var resp struct {
			Code int                        `json:"code"`
			Data systemSetting.SloganConfig `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || resp.Code != 0 {
			t.Fatalf("getSlogan failed: %s", w.Body.String())
		}
		return resp.Data
	}

	// 1. 默认均为空字符串（由前端按语言回退默认文案）
	if def := readSlogans(); def.PanelSlogan != "" || def.ExtensionSlogan != "" {
		t.Fatalf("expected empty default slogans, got %+v", def)
	}

	// 2. 空载荷应拒绝
	wEmpty := httptest.NewRecorder()
	reqEmpty := httptest.NewRequest(http.MethodPost, "/users/setSlogan", bytes.NewReader([]byte(`{}`)))
	reqEmpty.Header.Set("Content-Type", "application/json")
	rAdmin.ServeHTTP(wEmpty, reqEmpty)
	var emptyResp struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(wEmpty.Body.Bytes(), &emptyResp); err != nil || emptyResp.Code == 0 {
		t.Fatalf("expected empty setSlogan payload rejected, got %s", wEmpty.Body.String())
	}

	// 3. 写入含换行、控制字符与超长文案，验证清洗与 80/40 rune 截断
	longPanel := "主站\n\x00" + strings.Repeat("颜", 95)
	longExt := "\t插件\r\n" + strings.Repeat("书", 50)
	payload, _ := json.Marshal(map[string]string{
		"panelSlogan":     longPanel,
		"extensionSlogan": longExt,
	})
	wSet := httptest.NewRecorder()
	reqSet := httptest.NewRequest(http.MethodPost, "/users/setSlogan", bytes.NewReader(payload))
	reqSet.Header.Set("Content-Type", "application/json")
	rAdmin.ServeHTTP(wSet, reqSet)
	var setResp struct {
		Code int                        `json:"code"`
		Data systemSetting.SloganConfig `json:"data"`
	}
	if err := json.Unmarshal(wSet.Body.Bytes(), &setResp); err != nil || setResp.Code != 0 {
		t.Fatalf("setSlogan failed: %s", wSet.Body.String())
	}
	if len([]rune(setResp.Data.PanelSlogan)) != systemSetting.PanelSloganMaxRunes || strings.ContainsAny(setResp.Data.PanelSlogan, "\r\n\x00") {
		t.Fatalf("unexpected sanitized panelSlogan: %q (%d)", setResp.Data.PanelSlogan, len([]rune(setResp.Data.PanelSlogan)))
	}
	if len([]rune(setResp.Data.ExtensionSlogan)) != systemSetting.ExtensionSloganMaxRunes || strings.ContainsAny(setResp.Data.ExtensionSlogan, "\r\n\t") {
		t.Fatalf("unexpected sanitized extensionSlogan: %q (%d)", setResp.Data.ExtensionSlogan, len([]rune(setResp.Data.ExtensionSlogan)))
	}

	// 4. 仅更新单字段不覆盖另一字段
	partialPayload, _ := json.Marshal(map[string]string{"extensionSlogan": "极简书签助手"})
	wPartial := httptest.NewRecorder()
	reqPartial := httptest.NewRequest(http.MethodPost, "/users/setSlogan", bytes.NewReader(partialPayload))
	reqPartial.Header.Set("Content-Type", "application/json")
	rAdmin.ServeHTTP(wPartial, reqPartial)
	afterPartial := readSlogans()
	if afterPartial.ExtensionSlogan != "极简书签助手" || afterPartial.PanelSlogan != setResp.Data.PanelSlogan {
		t.Fatalf("expected partial update preserve panelSlogan, got %+v", afterPartial)
	}

	// 5. 普通用户调用必须返回 1005 无权限
	rReg := newTestRouterWithUser(regular)
	rReg.POST("/users/getSlogan", middleware.AdminInterceptor, api.GetSlogan)
	rReg.POST("/users/setSlogan", middleware.AdminInterceptor, api.SetSlogan)
	for _, ep := range []string{"/users/getSlogan", "/users/setSlogan"} {
		wReg := httptest.NewRecorder()
		reqReg := httptest.NewRequest(http.MethodPost, ep, bytes.NewReader([]byte(`{"panelSlogan":"hack"}`)))
		reqReg.Header.Set("Content-Type", "application/json")
		rReg.ServeHTTP(wReg, reqReg)
		var regResp struct {
			Code int `json:"code"`
		}
		if err := json.Unmarshal(wReg.Body.Bytes(), &regResp); err != nil || regResp.Code != 1005 {
			t.Fatalf("expected 1005 for regular user on %s, got %s", ep, wReg.Body.String())
		}
	}

	// 6. 恢复默认（置空保存）
	resetPayload, _ := json.Marshal(map[string]string{"panelSlogan": "   ", "extensionSlogan": ""})
	wReset := httptest.NewRecorder()
	reqReset := httptest.NewRequest(http.MethodPost, "/users/setSlogan", bytes.NewReader(resetPayload))
	reqReset.Header.Set("Content-Type", "application/json")
	rAdmin.ServeHTTP(wReset, reqReset)
	if afterReset := readSlogans(); afterReset.PanelSlogan != "" || afterReset.ExtensionSlogan != "" {
		t.Fatalf("expected empty slogans after reset, got %+v", afterReset)
	}
}
