package apiReturn

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sun-panel/global"
	"testing"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

func TestErrorDatabaseLogsRealErrorAndMasksResponse(t *testing.T) {
	gin.SetMode(gin.TestMode)

	core, logs := observer.New(zapcore.ErrorLevel)
	prevLogger := global.Logger
	global.Logger = zap.New(core).Sugar()
	t.Cleanup(func() {
		global.Logger = prevLogger
	})

	r := gin.New()
	r.POST("/api/panel/itemIcon/importAppend", func(c *gin.Context) {
		ErrorDatabase(c, "Error 1366 (HY000): Incorrect string value for column 'title'")
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/panel/itemIcon/importAppend", nil)
	r.ServeHTTP(w, req)

	var resp struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response failed: %v", err)
	}
	if resp.Code != 1200 || resp.Msg != "Server error[Database error]" {
		t.Fatalf("unexpected masked response: %+v", resp)
	}

	entries := logs.All()
	if len(entries) != 1 {
		t.Fatalf("expected 1 logged error entry, got %d", len(entries))
	}
	msg := entries[0].Message
	if !strings.Contains(msg, "/api/panel/itemIcon/importAppend") || !strings.Contains(msg, "Error 1366") {
		t.Fatalf("expected logged message to contain request path and real DB error, got %q", msg)
	}

	// 验证 global.Logger 为 nil 时不会 panic
	global.Logger = nil
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/api/panel/itemIcon/importAppend", nil)
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200 status with nil logger, got %d", w2.Code)
	}
}
