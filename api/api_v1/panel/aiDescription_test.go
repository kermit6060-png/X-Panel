package panel

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// GLM 走 Workers AI 生成描述：请求必须关思考；模型只回思考内容时
// 必须报错，绝不能把思考当描述返回（2026-12-20 本地版漏“分析请求：”）。
func TestCallWorkersAIGLMDisablesThinkingAndDropsReasoning(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"result":{"choices":[{"message":{"content":"","reasoning_content":"1. **分析请求：**"}}]}}`))
	}))
	defer srv.Close()

	cfg := AIConfig{Provider: "workers-ai", BaseURL: srv.URL + "/ai/run/@cf/zai-org/glm-4.7-flash", Model: "@cf/zai-org/glm-4.7-flash"}
	text, err := callWorkersAI(cfg, "给 Waline 写一句描述", 120)
	if err == nil {
		t.Fatalf("reasoning-only response must error, got text=%q", text)
	}
	if strings.Contains(text, "分析请求") {
		t.Fatalf("reasoning leaked as description: %q", text)
	}
	kw, ok := gotBody["chat_template_kwargs"].(map[string]any)
	if !ok || kw["enable_thinking"] != false {
		t.Fatalf("GLM must send chat_template_kwargs.enable_thinking=false, got %v", gotBody["chat_template_kwargs"])
	}
}

func TestCallWorkersAIContentPassesThrough(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"result":{"choices":[{"message":{"content":"自托管评论系统，支持游客留言"}}]}}`))
	}))
	defer srv.Close()

	cfg := AIConfig{Provider: "workers-ai", BaseURL: srv.URL + "/ai/run/@cf/zai-org/glm-4.7-flash", Model: "@cf/zai-org/glm-4.7-flash"}
	text, err := callWorkersAI(cfg, "给 Waline 写一句描述", 120)
	if err != nil || text != "自托管评论系统，支持游客留言" {
		t.Fatalf("content must pass through, got text=%q err=%v", text, err)
	}
}
