package aichat

// 提速版（local-speed）回归测试：全部用 httptest 假模型服务，不连外网。

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"sun-panel/models"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

// ---------------- 假模型服务 ----------------

type fakeLLM struct {
	mu    sync.Mutex
	reqs  []map[string]any
	paths []string
	// reply 第 n 次（从 0 开始）chat 请求的处理；model 是请求体里的 model
	reply func(n int, model string, body map[string]any, w http.ResponseWriter, r *http.Request)
	srv   *httptest.Server
}

func newFakeLLM(t *testing.T, reply func(n int, model string, body map[string]any, w http.ResponseWriter, r *http.Request)) *fakeLLM {
	f := &fakeLLM{reply: reply}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			w.WriteHeader(404) // 向量等其它接口：测试里不该出现
			return
		}
		f.mu.Lock()
		n := len(f.reqs)
		f.reqs = append(f.reqs, body)
		f.paths = append(f.paths, r.URL.Path)
		f.mu.Unlock()
		model, _ := body["model"].(string)
		f.reply(n, model, body, w, r)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeLLM) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.reqs)
}

func (f *fakeLLM) req(i int) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reqs[i]
}

// workersCfg 模拟管理员在 AI 设置里填的 Workers AI 地址（账号 id 是假的）
func (f *fakeLLM) workersCfg(model string) AIConfig {
	return AIConfig{Provider: "workers-ai", BaseURL: f.srv.URL + "/client/v4/accounts/acc123/ai/run/" + model, APIKey: "test-token"}
}

// gatewayCfg 家里网关（OpenAI 兼容）
func (f *fakeLLM) gatewayCfg(model string) AIConfig {
	return AIConfig{Provider: "openai", BaseURL: f.srv.URL + "/v1", Model: model, APIKey: "gw"}
}

func sseWrite(w http.ResponseWriter, chunks ...map[string]any) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(200)
	for _, c := range chunks {
		b, _ := json.Marshal(c)
		fmt.Fprintf(w, "data: %s\n\n", b)
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
	}
	fmt.Fprint(w, "data: [DONE]\n\n")
}

func deltaChunk(content string) map[string]any {
	return map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": content}}}}
}

func sseText(w http.ResponseWriter, text string) { sseWrite(w, deltaChunk(text)) }

// ---------------- 测试库 ----------------

type seedItem struct {
	title, url, desc string
	gid              int
}

func speedDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "speed.db")), &gorm.Config{NamingStrategy: schema.NamingStrategy{SingularTable: true}})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&models.User{}, &models.ItemIconGroup{}, &models.ItemIcon{}, &models.AiSession{}, &models.AiMessage{},
		&models.AiProposal{}, &models.AiPref{}, &models.AiTrace{}, &models.ItemEmbedding{}, &models.SmartTrash{}, &models.ItemHealth{},
		&models.ItemUsage{}, &models.RateBucket{}); err != nil {
		t.Fatal(err)
	}
	groups := []string{"常用", "开发工具", "AI 工具", "视频"}
	for i, g := range groups {
		db.Create(&models.ItemIconGroup{BaseModel: models.BaseModel{ID: uint(i + 1)}, Title: g, UserId: 1, Sort: i})
	}
	items := []seedItem{
		{"GitHub", "https://github.com", "代码托管", 2},
		{"GitLab", "https://gitlab.com", "代码托管和 CI", 2},
		{"Stack Overflow", "https://stackoverflow.com", "程序员问答", 2},
		{"知乎", "https://www.zhihu.com", "问答社区", 1},
		{"哔哩哔哩", "https://www.bilibili.com", "弹幕视频", 4},
		{"YouTube", "https://www.youtube.com", "视频网站", 4},
		{"ChatGPT", "https://chatgpt.com", "OpenAI 对话", 3},
		{"Claude", "https://claude.ai", "Anthropic 对话", 3},
		{"DeepSeek", "https://chat.deepseek.com", "深度求索对话", 3},
		{"Notion", "https://www.notion.so", "笔记", 1},
		{"百度翻译", "https://fanyi.baidu.com", "翻译", 1},
		{"谷歌翻译", "https://translate.google.com", "翻译", 1},
	}
	for i, it := range items {
		db.Create(&models.ItemIcon{BaseModel: models.BaseModel{ID: uint(i + 1)}, Title: it.title, Url: it.url, Description: it.desc, ItemIconGroupId: it.gid, UserId: 1, Sort: i})
	}
	return db
}

func runTurn(t *testing.T, db *gorm.DB, cfg AIConfig, sid, msg string, guest bool) (*TurnResult, []string) {
	t.Helper()
	var mu sync.Mutex
	var events []string
	who := Identity{UserID: 1, Role: 1, Username: "admin"}
	if guest {
		who = Identity{UserID: 1, Guest: true, IP: "1.2.3.4"}
	}
	res, err := (&Service{DB: db}).Turn(context.Background(), TurnInput{Who: who, Message: msg, SessionID: sid, Chat: cfg}, func(ev string, data any) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	})
	if err != nil {
		t.Fatalf("turn %q: %v", msg, err)
	}
	return res, events
}

func userMsgOf(body map[string]any) string {
	msgs, _ := body["messages"].([]any)
	last := ""
	for _, m := range msgs {
		mm, _ := m.(map[string]any)
		if mm["role"] == "user" {
			last, _ = mm["content"].(string)
		}
	}
	return last
}

// ---------------- 1. GLM 请求体 ----------------

func TestSpeedGLMRequestBody(t *testing.T) {
	f := newFakeLLM(t, func(n int, model string, body map[string]any, w http.ResponseWriter, r *http.Request) {
		// GLM 先吐思考过程，再吐正文：思考过程必须被丢掉
		sseWrite(w,
			map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"reasoning_content": "让我想想……"}}}},
			deltaChunk("你好"), deltaChunk("！"))
	})
	var got strings.Builder
	res, err := Chat(context.Background(), f.workersCfg("@cf/zai-org/glm-4.7-flash"), ChatRequest{Messages: []ChatMsg{{Role: "user", Content: "hi"}}}, func(s string) { got.WriteString(s) })
	if err != nil {
		t.Fatal(err)
	}
	if res.Content != "你好！" || got.String() != "你好！" {
		t.Fatalf("reasoning_content must be dropped, got content=%q streamed=%q", res.Content, got.String())
	}
	if !strings.HasSuffix(f.paths[0], "/client/v4/accounts/acc123/ai/v1/chat/completions") {
		t.Fatalf("workers-ai /ai/run/{model} must map to /ai/v1/chat/completions, got %s", f.paths[0])
	}
	b := f.req(0)
	if b["model"] != "@cf/zai-org/glm-4.7-flash" {
		t.Fatalf("model = %v", b["model"])
	}
	kw, _ := b["chat_template_kwargs"].(map[string]any)
	if v, ok := kw["enable_thinking"]; !ok || v != false {
		t.Fatalf("GLM must send chat_template_kwargs.enable_thinking=false, got %v", b["chat_template_kwargs"])
	}
	for _, k := range []string{"top_k", "repetition_penalty"} {
		if _, has := b[k]; has {
			t.Fatalf("GLM request must not carry %s", k)
		}
	}
	if b["stream"] != true {
		t.Fatal("must stream")
	}
	// 非 GLM 模型不带 chat_template_kwargs
	if _, err := Chat(context.Background(), f.workersCfg("@cf/google/gemma-4-26b-a4b-it"), ChatRequest{Messages: []ChatMsg{{Role: "user", Content: "hi"}}}, nil); err != nil {
		t.Fatal(err)
	}
	if _, has := f.req(1)["chat_template_kwargs"]; has {
		t.Fatal("gemma must not get chat_template_kwargs")
	}
	if !IsGLMModel("@cf/zai-org/glm-4.7-flash") || IsGLMModel("@cf/google/gemma-4-26b-a4b-it") {
		t.Fatal("IsGLMModel")
	}
}

func TestSpeedFallbackConfig(t *testing.T) {
	fb, ok := FallbackConfig(AIConfig{Provider: "workers-ai", BaseURL: "https://api.cloudflare.com/client/v4/accounts/A/ai/run/@cf/zai-org/glm-4.7-flash", APIKey: "k"})
	if !ok || fb.BaseURL != "https://api.cloudflare.com/client/v4/accounts/A/ai/run/"+FallbackWorkersModel || fb.APIKey != "k" {
		t.Fatalf("fallback cfg = %+v ok=%v", fb, ok)
	}
	if _, ok := FallbackConfig(AIConfig{Provider: "workers-ai", BaseURL: "https://api.cloudflare.com/client/v4/accounts/A/ai/run/" + FallbackWorkersModel}); ok {
		t.Fatal("primary already gemma: no fallback")
	}
	if _, ok := FallbackConfig(AIConfig{Provider: "workers-ai", BaseURL: "https://api.cloudflare.com/client/v4/accounts/A/ai/run/@cf/google/gemma-3-12b-it"}); ok {
		t.Fatal("any gemma primary: no fallback")
	}
	if _, ok := FallbackConfig(AIConfig{Provider: "openai", BaseURL: "http://192.168.1.2:3000/v1", Model: "glm-4.7-flash"}); ok {
		t.Fatal("home gateway keeps its own config: no gemma fallback")
	}
	// workers-ai 但填的是 /v1 网关：只换 model 字段
	fb, ok = FallbackConfig(AIConfig{Provider: "workers-ai", BaseURL: "https://gw.example/v1", Model: "@cf/zai-org/glm-4.7-flash"})
	if !ok || fb.Model != FallbackWorkersModel || fb.BaseURL != "https://gw.example/v1" {
		t.Fatalf("gateway-style workers fallback = %+v", fb)
	}
}

// ---------------- 2. 空回重试 / Gemma 兜底 ----------------

const ordinaryQ = "GitHub 和 GitLab 哪个适合放个人项目？"

func TestSpeedEmptyContentRetry(t *testing.T) {
	db := speedDB(t)
	f := newFakeLLM(t, func(n int, model string, body map[string]any, w http.ResponseWriter, r *http.Request) {
		if n == 0 {
			sseWrite(w) // 空回：没文字也没工具调用
			return
		}
		sseText(w, "个人项目用 [GitHub](https://github.com) 就行。")
	})
	res, _ := runTurn(t, db, f.gatewayCfg("glm-4.7-flash"), "", ordinaryQ, false)
	if f.count() != 2 {
		t.Fatalf("empty reply must be retried once on the same model: %d requests", f.count())
	}
	if f.req(0)["model"] != f.req(1)["model"] {
		t.Fatal("empty retry stays on the same model")
	}
	if !strings.Contains(res.Reply, "GitHub") {
		t.Fatalf("reply = %q", res.Reply)
	}
}

func TestSpeedGemmaFallback(t *testing.T) {
	cases := []struct {
		name    string
		primary func(w http.ResponseWriter)
		wantN   int
	}{
		{"429", func(w http.ResponseWriter) {
			w.WriteHeader(429)
			io.WriteString(w, `{"errors":[{"message":"rate limited"}]}`)
		}, 2},
		{"503", func(w http.ResponseWriter) { w.WriteHeader(503) }, 2},
		{"empty-twice", func(w http.ResponseWriter) { sseWrite(w) }, 3},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			db := speedDB(t)
			f := newFakeLLM(t, func(n int, model string, body map[string]any, w http.ResponseWriter, r *http.Request) {
				if IsGLMModel(model) {
					c.primary(w)
					return
				}
				sseText(w, "备用模型的回答：[GitHub](https://github.com)。")
			})
			res, _ := runTurn(t, db, f.workersCfg("@cf/zai-org/glm-4.7-flash"), "", ordinaryQ, false)
			if f.count() != c.wantN {
				t.Fatalf("requests = %d, want %d", f.count(), c.wantN)
			}
			last := f.req(f.count() - 1)
			if last["model"] != FallbackWorkersModel {
				t.Fatalf("last request should be gemma, got %v", last["model"])
			}
			if !strings.HasSuffix(f.paths[f.count()-1], "/accounts/acc123/ai/v1/chat/completions") {
				t.Fatalf("fallback must use the same account base, got %s", f.paths[f.count()-1])
			}
			if !strings.Contains(res.Reply, "备用模型的回答") {
				t.Fatalf("reply = %q", res.Reply)
			}
		})
	}
	// 家里网关（provider=openai）：429 不换 Gemma，按原逻辑同模型忙时重试
	t.Run("home-gateway-no-gemma", func(t *testing.T) {
		db := speedDB(t)
		f := newFakeLLM(t, func(n int, model string, body map[string]any, w http.ResponseWriter, r *http.Request) {
			if n == 0 {
				w.WriteHeader(429)
				return
			}
			sseText(w, "网关第二次好了。")
		})
		res, _ := runTurn(t, db, f.gatewayCfg("gemma-free"), "", ordinaryQ, false)
		if f.count() != 2 || f.req(1)["model"] != "gemma-free" {
			t.Fatalf("gateway busy retry: n=%d model=%v", f.count(), f.req(f.count() - 1)["model"])
		}
		if !strings.Contains(res.Reply, "网关第二次好了") {
			t.Fatalf("reply = %q", res.Reply)
		}
	})
}

// ---------------- 3. 预选候选站 ----------------

func TestSpeedPreselectIncludesListedAndCaps(t *testing.T) {
	d := &PanelData{GroupNames: map[int]string{1: "开发", 2: "其它"}, ItemByID: map[int]Item{}, WebpageGroupIDs: map[int]bool{}}
	d.Groups = []Group{{ID: 1, Title: "开发"}, {ID: 2, Title: "其它"}}
	for i := 1; i <= 30; i++ {
		it := Item{ID: i, Title: fmt.Sprintf("Dev Tool %d", i), URL: fmt.Sprintf("https://dev%d.example.com", i), Description: "开发工具", GID: 1}
		d.Items = append(d.Items, it)
		d.ItemByID[i] = it
	}
	for i := 31; i <= 33; i++ {
		it := Item{ID: i, Title: fmt.Sprintf("菜谱 %d", i), URL: fmt.Sprintf("https://food%d.example.com", i), Description: "做饭", GID: 2}
		d.Items = append(d.Items, it)
		d.ItemByID[i] = it
	}
	tc := &ToolCtx{Data: d, Search: NewSiteSearch(context.Background(), nil, 1, AIConfig{}, d)}
	listed := []MetaSite{{ID: 32, Title: "菜谱 32"}, {ID: 31, Title: "菜谱 31"}}
	recent := []MetaSite{{ID: 33, Title: "菜谱 33"}, {ID: 31, Title: "菜谱 31"}}
	p := PreselectSites(tc, "有哪些开发工具", listed, recent)
	if len(p.Hits) != PreselectCap {
		t.Fatalf("hits must be capped at %d, got %d", PreselectCap, len(p.Hits))
	}
	if len(p.Prev) != 3 || p.Prev[0].ID != 32 || p.Prev[1].ID != 31 || p.Prev[2].ID != 33 {
		t.Fatalf("previous-turn listed sites must always be included in order, got %+v", p.Prev)
	}
	if n := len(p.All()); n != PreselectCap+3 {
		t.Fatalf("total = %d, want 12 + listed", n)
	}
	block := CandidateBlock(p, d, len(d.Items))
	if !strings.Contains(block, "#32") || !strings.Contains(block, "上一轮列出的站") || !strings.Contains(block, "全部 33 个收藏") {
		t.Fatalf("candidate block: %s", block)
	}
	// 错别字 / 拼音名字也能进候选
	p2 := PreselectSites(tc, "Dev Tol 7 怎么样", nil)
	found := false
	for _, s := range p2.Hits {
		if s.ID == 7 {
			found = true
		}
	}
	if !found {
		t.Fatalf("typo name should be preselected: %+v", p2.Hits)
	}
}

// ---------------- 4. 普通问题只调一次模型 + 上一轮列出的站带进下一轮 ----------------

func TestSpeedSingleModelCall(t *testing.T) {
	db := speedDB(t)
	f := newFakeLLM(t, func(n int, model string, body map[string]any, w http.ResponseWriter, r *http.Request) {
		if n == 0 {
			sseText(w, "两个都行：\n- [GitHub](https://github.com) 生态最大\n- [GitLab](https://gitlab.com) 自带 CI")
			return
		}
		sseText(w, "GitLab 的 CI 更省事。")
	})
	cfg := f.workersCfg("@cf/zai-org/glm-4.7-flash")
	res, _ := runTurn(t, db, cfg, "", ordinaryQ, false)
	if f.count() != 1 {
		t.Fatalf("an ordinary question must take exactly 1 model request, got %d", f.count())
	}
	b := f.req(0)
	um := userMsgOf(b)
	if !strings.Contains(um, "〔系统已查〕") || !strings.Contains(um, "#1 [GitHub]") || !strings.Contains(um, "#2 [GitLab]") {
		t.Fatalf("candidates must be in the prompt: %s", um)
	}
	if strings.Contains(um, "哔哩哔哩") {
		t.Fatalf("unrelated sites must not be dumped into the prompt: %s", um)
	}
	tools, _ := b["tools"].([]any)
	if len(tools) == 0 || len(tools) > 5 {
		t.Fatalf("single-call tools should be the slim set, got %d", len(tools))
	}
	// 第二轮「它们哪个 CI 好用」：上一轮列出的 GitHub、GitLab 必须带进候选
	_, _ = runTurn(t, db, cfg, res.SessionID, "这两个里面 CI 哪个省事", false)
	if f.count() != 2 {
		t.Fatalf("follow-up must also be 1 request, total %d", f.count())
	}
	um2 := userMsgOf(f.req(1))
	if !strings.Contains(um2, "上一轮列出的站") || !strings.Contains(um2, "#1 [GitHub]") || !strings.Contains(um2, "#2 [GitLab]") {
		t.Fatalf("previous-turn listed sites must be in the candidates: %s", um2)
	}
}

// 模型调了一次工具：最多 2 次请求（一轮工具 + 收尾），收尾轮不再给工具
func TestSpeedToolRoundCap(t *testing.T) {
	db := speedDB(t)
	f := newFakeLLM(t, func(n int, model string, body map[string]any, w http.ResponseWriter, r *http.Request) {
		if _, has := body["tools"]; has {
			sseWrite(w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{
				map[string]any{"index": 0, "id": fmt.Sprintf("c%d", n), "function": map[string]any{"name": "search_sites", "arguments": `{"query":"代码"}`}}}}}}})
			return
		}
		sseText(w, "查到了 [GitHub](https://github.com)。")
	})
	res, _ := runTurn(t, db, f.workersCfg("@cf/zai-org/glm-4.7-flash"), "", "帮我想想写代码的时候常用哪个", false)
	if f.count() != 2 {
		t.Fatalf("tool rounds must be capped: 1 tool round + final = 2 requests, got %d", f.count())
	}
	if _, has := f.req(1)["tools"]; has {
		t.Fatal("final round must not offer tools")
	}
	if !strings.Contains(res.Reply, "GitHub") {
		t.Fatalf("reply = %q", res.Reply)
	}
}

// ---------------- 5. 服务端直出（不调模型） ----------------

func TestSpeedDirectIntentsNoModel(t *testing.T) {
	db := speedDB(t)
	f := newFakeLLM(t, func(n int, model string, body map[string]any, w http.ResponseWriter, r *http.Request) {
		sseText(w, "模型不该被调用")
	})
	cfg := f.workersCfg("@cf/zai-org/glm-4.7-flash")
	cases := []struct {
		msg, want string
		card      bool
	}{
		{"开发工具分组有几个站", "「开发工具」分组有 3 个站", false},
		{"開發工具組有多少個網站", "「开发工具」分组有 3 个站", false},
		{"视频分组里有哪些站", "「视频」分组共 2 个站", false},
		{"列出常用分组", "「常用」分组共 4 个站", false},
		{"开法工具分组有哪些", "最接近的「开发工具」", false},
		{"打开 github", "[GitHub](https://github.com)", false},
		{"嗶哩嗶哩在哪个分组", "「视频」分组", false},
		{"知乎的网址", "[知乎](https://www.zhihu.com)", false},
		{"查一下 stackoverflow 的网址", "收藏里有", false},
		{"有没有 Notin", "[Notion](https://www.notion.so)", false},
		{"我的面板有幾個站", "共 12 个网站", false},
		{"删除 GitLab", "确认卡在下面", true},
		{"把知乎移到开发工具", "确认卡在下面", true},
		{"把 Git 移到常用", "像是", false}, // GitHub / GitLab 都像：问
		{"把 Foobar 移到常用", "收藏里没有", false},
	}
	for _, c := range cases {
		res, _ := runTurn(t, db, cfg, "", c.msg, false)
		if c.want != "" && !strings.Contains(res.Reply, c.want) {
			t.Errorf("%q → %q, want contains %q", c.msg, res.Reply, c.want)
		}
		if (res.Proposal != nil) != c.card {
			t.Errorf("%q card=%v want %v", c.msg, res.Proposal != nil, c.card)
		}
	}
	if f.count() != 0 {
		t.Fatalf("explicit intents must not call the model, got %d requests", f.count())
	}
}

func TestSpeedDirectAmbiguityAsks(t *testing.T) {
	d := testPanel() // 分组：经济 / QA-Sec / 谷歌 / 视频 / 阅读(网页)
	d.Groups = append(d.Groups, Group{ID: 6, Title: "视频剪辑"}, Group{ID: 7, Title: "视频素材"})
	d.GroupNames[6], d.GroupNames[7] = "视频剪辑", "视频素材"
	// 「视频」是原名 → 直接列
	if r, ok := DirectGroupList(d, "视频分组有哪些站"); !ok || !strings.Contains(r, "「视频」分组") {
		t.Fatalf("exact group: %v %q", ok, r)
	}
	// 「视频剪」部分匹配两个以上接近的分组 → 问
	if r, ok := DirectGroupList(d, "视频剪组里有什么"); !ok || !strings.Contains(r, "哪一个") {
		t.Fatalf("ambiguous group should ask: %v %q", ok, r)
	}
	// 站名多个同样像 → 问
	d.Items = append(d.Items, Item{ID: 8, Title: "Google 翻译", URL: "https://translate.google.com", GID: 3}, Item{ID: 9, Title: "Google 地图", URL: "https://maps.google.com", GID: 3})
	d.ItemByID[8], d.ItemByID[9] = d.Items[len(d.Items)-2], d.Items[len(d.Items)-1]
	if r, ok := DirectFindSite(d, "打开 google"); !ok || !strings.Contains(r, "哪一个") || !strings.Contains(r, "Google 翻译") || !strings.Contains(r, "Google 地图") {
		t.Fatalf("ambiguous site should ask with candidates: %v %q", ok, r)
	}
	// 指代、写操作、一类站、推荐：都不归按名字找
	for _, s := range []string{"找一下翻译", "打开第二个", "打开它", "删除 Youtube", "有没有好用的视频网站", "找一下视频网站", "有没有推荐的翻译站"} {
		if r, ok := DirectFindSite(d, s); ok {
			t.Errorf("%q must not be a direct find: %q", s, r)
		}
	}
}

// 访客：能直出读，但永远不出卡
func TestSpeedGuestNeverWrites(t *testing.T) {
	db := speedDB(t)
	f := newFakeLLM(t, func(n int, model string, body map[string]any, w http.ResponseWriter, r *http.Request) {
		if tools, ok := body["tools"].([]any); ok {
			for _, x := range tools {
				if strings.Contains(fmt.Sprint(x), "propose_changes") {
					t.Errorf("guest must never be offered propose_changes")
				}
			}
		}
		sseText(w, "访客不能修改面板。")
	})
	cfg := f.workersCfg("@cf/zai-org/glm-4.7-flash")
	for _, msg := range []string{"删除 GitLab", "把知乎移到开发工具", "把 Git 移到常用", "帮我把 GitHub 删了"} {
		res, _ := runTurn(t, db, cfg, "", msg, true)
		if res.Proposal != nil {
			t.Fatalf("guest got a card for %q", msg)
		}
	}
	res, _ := runTurn(t, db, cfg, "", "视频分组里有哪些站", true)
	if !strings.Contains(res.Reply, "哔哩哔哩") {
		t.Fatalf("guest read-only list: %q", res.Reply)
	}
}

// ---------------- 6. 硬时限 + keepalive ----------------

func TestSpeedHungModelReturnsWithinBudgetWithKeepalive(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldHard := HardTurnBudget
	HardTurnBudget = 7 * time.Second
	t.Cleanup(func() { HardTurnBudget = oldHard })
	t.Setenv("XPANEL_SSE_HEARTBEAT", "3s")

	db := speedDB(t)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	f := newFakeLLM(t, func(n int, model string, body map[string]any, w http.ResponseWriter, r *http.Request) {
		// 挂住：不回一个字，直到客户端放弃
		select {
		case <-r.Context().Done():
		case <-release:
		}
	})
	cfg := f.workersCfg("@cf/zai-org/glm-4.7-flash")
	h := NewHandlers(Deps{
		DB:     func() *gorm.DB { return db },
		Who:    func(c *gin.Context) Identity { return Identity{UserID: 1, Role: 1, Username: "admin"} },
		Config: func(int) (AIConfig, AIConfig) { return cfg, AIConfig{} },
	})
	r := gin.New()
	r.POST("/chat", h.Chat)
	srv := httptest.NewServer(r)
	defer srv.Close()

	req, _ := http.NewRequest("POST", srv.URL+"/chat", strings.NewReader(`{"message":"`+ordinaryQ+`"}`))
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Content-Type", "application/json")
	start := time.Now()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	type ev struct {
		name, data string
		at         time.Duration
	}
	var evs []ev
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	cur := ev{}
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			cur.name = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			cur.data = strings.TrimPrefix(line, "data: ")
		case line == "":
			if cur.name != "" {
				cur.at = time.Since(start)
				evs = append(evs, cur)
			}
			cur = ev{}
		}
	}
	elapsed := time.Since(start)
	if elapsed > HardTurnBudget+3*time.Second {
		t.Fatalf("user-visible wait %v exceeds budget %v", elapsed, HardTurnBudget)
	}
	beats := 0
	var done string
	for _, e := range evs {
		if e.name == "progress" && strings.Contains(e.data, `"heartbeat":true`) {
			beats++
			if e.at > HardTurnBudget+time.Second {
				t.Errorf("heartbeat after budget at %v", e.at)
			}
		}
		if e.name == "done" {
			done = e.data
		}
	}
	if beats < 1 {
		t.Fatalf("keepalive heartbeats must be emitted while the model hangs; events=%+v", evs)
	}
	if done == "" {
		t.Fatalf("must end with a done event (friendly fallback), events=%+v", evs)
	}
	var tr TurnResult
	_ = json.Unmarshal([]byte(done), &tr)
	if !strings.Contains(tr.Reply, "响应不过来") {
		t.Fatalf("friendly fallback expected, got %q", tr.Reply)
	}
	if strings.Contains(tr.Reply, "context deadline") || strings.Contains(tr.Reply, "Timeout") {
		t.Fatalf("raw error leaked: %q", tr.Reply)
	}
	// 主模型挂到时限：剩余时间不够，不再换 Gemma 白等
	if f.count() != 1 {
		t.Fatalf("hung primary must not trigger extra calls past budget, got %d", f.count())
	}
	t.Logf("elapsed=%v heartbeats=%d", elapsed, beats)
}

// 看门狗：Turn 因意外卡住（这里模拟推送事件时卡死），入口仍在 硬上限+WatchdogSlack 内给兜底回答
func TestSpeedWatchdogBoundsStuckTurn(t *testing.T) {
	oldHard, oldSlack := HardTurnBudget, WatchdogSlack
	HardTurnBudget, WatchdogSlack = 2*time.Second, 500*time.Millisecond
	t.Cleanup(func() { HardTurnBudget, WatchdogSlack = oldHard, oldSlack })
	db := speedDB(t)
	block := make(chan struct{})
	defer close(block)
	start := time.Now()
	res, err := (&Service{DB: db}).TurnWithWatchdog(context.Background(), TurnInput{Who: Identity{UserID: 1, Role: 1}, Message: "开发工具分组有几个站"},
		func(ev string, data any) {
			if ev == "delta" {
				<-block // 模拟写 SSE 卡死
			}
		})
	if err != nil {
		t.Fatal(err)
	}
	if el := time.Since(start); el > HardTurnBudget+WatchdogSlack+time.Second {
		t.Fatalf("watchdog too late: %v", el)
	}
	if !strings.Contains(res.Reply, "太久") || res.SessionID == "" {
		t.Fatalf("watchdog reply = %+v", res)
	}
}
