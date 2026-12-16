package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sun-panel/global"
	"sun-panel/models"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func setupApiKeyTest(t *testing.T) (readPlain, writePlain string) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		NamingStrategy: schema.NamingStrategy{SingularTable: true},
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := db.AutoMigrate(&models.User{}, &models.ApiKey{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	global.Db = db
	user := models.User{Username: "jin", Password: "x", Status: 1, Role: 1}
	if err := db.Create(&user).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}
	mk := func(scope string) string {
		plain, err := models.GenerateApiKey()
		if err != nil {
			t.Fatalf("gen key: %v", err)
		}
		k := models.ApiKey{UserId: user.ID, Name: scope, KeyHash: models.HashApiKey(plain), KeyPrefix: models.ApiKeyDisplayPrefix(plain), Scope: scope}
		if err := db.Create(&k).Error; err != nil {
			t.Fatalf("create key: %v", err)
		}
		return plain
	}
	return mk(models.ApiKeyScopeRead), mk(models.ApiKeyScopeWrite)
}

func runInterceptor(path, key string, bearer bool) (aborted bool, body string) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader("{}"))
	if key != "" {
		if bearer {
			c.Request.Header.Set("Authorization", "Bearer "+key)
		} else {
			c.Request.Header.Set("X-Api-Key", key)
		}
	}
	LoginInterceptor(c)
	return c.IsAborted(), w.Body.String()
}

func TestApiKeyAuth(t *testing.T) {
	readPlain, writePlain := setupApiKeyTest(t)

	// write 钥匙走写接口通过，read 钥匙走读接口通过
	if aborted, _ := runInterceptor("/api/panel/itemIcon/edit", writePlain, false); aborted {
		t.Fatal("write key should pass write endpoint")
	}
	if aborted, _ := runInterceptor("/api/panel/itemIcon/getListWithGroups", readPlain, true); aborted {
		t.Fatal("read key via Bearer should pass read endpoint")
	}
	// read 钥匙走写接口拒绝
	if aborted, _ := runInterceptor("/api/panel/itemIcon/edit", readPlain, false); !aborted {
		t.Fatal("read key must not pass write endpoint")
	}
	// 白名单外接口拒绝（账号、钥匙管理、备份）
	for _, p := range []string{"/api/panel/apiKeys/create", "/api/system/user/list", "/api/panel/backup/import"} {
		if aborted, _ := runInterceptor(p, writePlain, false); !aborted {
			t.Fatalf("write key must not pass %s", p)
		}
	}
	// 假钥匙拒绝
	fake, _ := models.GenerateApiKey()
	if aborted, _ := runInterceptor("/api/panel/itemIcon/getListWithGroups", fake, false); !aborted {
		t.Fatal("unknown key must be rejected")
	}
	// 没带钥匙交回登录流程（无 token 时同样拒绝，但不误伤）
	if aborted, _ := runInterceptor("/api/panel/itemIcon/edit", "", false); !aborted {
		t.Fatal("no credentials must be rejected by login flow")
	}
}
