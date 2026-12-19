package panel

// v3.5 权限 / 后台接口用例：
//   #23 普通用户的覆盖导入只影响自己的数据（管理员的分组和站原样保留）
//   #26 普通用户改不了别人的分组（分组管理只作用于本人）
//   #27 账号管理列表接口能列出全部账号（含管理员自己）
//   #28 同名分组重复保存（慢请求/连点/超时重试）不再建出重复分组

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"sun-panel/models"
)

func v35Post(t *testing.T, r http.Handler, path string, body any) (int, string) {
	t.Helper()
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

func TestV35RegularImportOverwriteOnlyOwnData(t *testing.T) {
	db, _ := setupPanelTestEnv(t)
	admin := models.User{Username: "v35admin", Name: "Admin", Status: 1, Role: 1}
	reg := models.User{Username: "v35user", Name: "Reg", Status: 1, Role: 2}
	db.Create(&admin)
	db.Create(&reg)
	ag := models.ItemIconGroup{Title: "AdminGroup", UserId: admin.ID, GroupType: "website", Sort: 1}
	rg := models.ItemIconGroup{Title: "RegGroup", UserId: reg.ID, GroupType: "website", Sort: 1}
	db.Create(&ag)
	db.Create(&rg)
	db.Create(&models.ItemIcon{Title: "AdminSite", Url: "https://admin.example", UserId: admin.ID, ItemIconGroupId: int(ag.ID)})
	db.Create(&models.ItemIcon{Title: "RegSite", Url: "https://reg.example", UserId: reg.ID, ItemIconGroupId: int(rg.ID)})

	api := ItemIcon{}
	r := newTestRouterWithUser(reg)
	r.POST("/importOverwrite", api.ImportOverwrite)
	code, body := v35Post(t, r, "/importOverwrite", map[string]any{"groups": []map[string]any{{
		"title": "RegImported", "groupType": "website", "sort": 1,
		"items": []map[string]any{{"title": "New", "url": "https://new.example", "openMethod": 2}},
	}}})
	if code != 0 {
		t.Fatalf("regular user may overwrite own data: %s", body)
	}
	var adminGroups, adminItems int64
	db.Model(&models.ItemIconGroup{}).Where("user_id = ? AND title = ?", admin.ID, "AdminGroup").Count(&adminGroups)
	db.Model(&models.ItemIcon{}).Where("user_id = ? AND title = ?", admin.ID, "AdminSite").Count(&adminItems)
	if adminGroups != 1 || adminItems != 1 {
		t.Fatalf("admin data must be untouched by a regular user's overwrite import: groups=%d items=%d", adminGroups, adminItems)
	}
	var regGroups []models.ItemIconGroup
	db.Where("user_id = ?", reg.ID).Find(&regGroups)
	if len(regGroups) != 1 || regGroups[0].Title != "RegImported" {
		t.Errorf("regular user's own data replaced: %+v", regGroups)
	}
}

func TestV35GroupManageOwnOnlyAndDedupe(t *testing.T) {
	db, _ := setupPanelTestEnv(t)
	admin := models.User{Username: "v35admin2", Name: "Admin", Status: 1, Role: 1}
	reg := models.User{Username: "v35user2", Name: "Reg", Status: 1, Role: 2}
	db.Create(&admin)
	db.Create(&reg)
	ag := models.ItemIconGroup{Title: "AdminOnly", UserId: admin.ID, GroupType: "website", Sort: 1}
	db.Create(&ag)

	api := ItemIconGroup{}
	rReg := newTestRouterWithUser(reg)
	rReg.POST("/edit", api.Edit)
	rReg.POST("/deletes", api.Deletes)
	if code, body := v35Post(t, rReg, "/edit", map[string]any{"id": ag.ID, "title": "Hacked"}); code == 0 {
		t.Fatalf("regular user must not edit admin's group: %s", body)
	}
	v35Post(t, rReg, "/deletes", map[string]any{"ids": []uint{ag.ID}})
	var still models.ItemIconGroup
	db.Where("id = ?", ag.ID).First(&still)
	if still.Title != "AdminOnly" {
		t.Fatalf("admin group changed by regular user: %+v", still)
	}

	// 同名分组连点三次：只建一个（QA：PERM-公开 x3）
	rAdmin := newTestRouterWithUser(admin)
	rAdmin.POST("/edit", api.Edit)
	for i := 0; i < 3; i++ {
		if code, body := v35Post(t, rAdmin, "/edit", map[string]any{"title": "PERM-公开", "groupType": "website"}); code != 0 {
			t.Fatalf("create: %s", body)
		}
	}
	var n int64
	db.Model(&models.ItemIconGroup{}).Where("user_id = ? AND title = ?", admin.ID, "PERM-公开").Count(&n)
	if n != 1 {
		t.Errorf("duplicate group names must collapse to one, got %d", n)
	}
	// 不同类型（网页收藏）同名可以各有一个
	v35Post(t, rAdmin, "/edit", map[string]any{"title": "PERM-公开", "groupType": "webpage"})
	db.Model(&models.ItemIconGroup{}).Where("user_id = ? AND title = ?", admin.ID, "PERM-公开").Count(&n)
	if n != 2 {
		t.Errorf("webpage group with same title is a different group, got %d", n)
	}
}

func TestV35UsersListShowsAll(t *testing.T) {
	db, _ := setupPanelTestEnv(t)
	admin := models.User{Username: "v35admin3", Name: "Admin", Status: 1, Role: 1}
	db.Create(&admin)
	db.Create(&models.User{Username: "qauser1", Name: "Q1", Status: 1, Role: 2})
	db.Create(&models.User{Username: "qauser2", Name: "Q2", Status: 1, Role: 2})
	api := UsersApi{}
	r := newTestRouterWithUser(admin)
	r.POST("/getList", api.GetList)
	raw, _ := json.Marshal(map[string]any{"page": 1, "limit": 10})
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/getList", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	var resp struct {
		Code int `json:"code"`
		Data struct {
			List  []models.User `json:"list"`
			Count int           `json:"count"`
		} `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if resp.Code != 0 || resp.Data.Count != 3 || len(resp.Data.List) != 3 {
		t.Fatalf("user list must include every account: %s", w.Body.String())
	}
	for _, u := range resp.Data.List {
		if u.Password != "" || u.Token != "" {
			t.Errorf("password/token must never be listed: %+v", u)
		}
	}
}
