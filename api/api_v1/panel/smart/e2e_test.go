package smart_test

// 端到端用例：照 π-Panel v3.3 的 e2e6.mjs（node:sqlite 模拟 D1 + 假模型）改写成 Go：
// 内存/临时 SQLite + httptest 假模型 + 替换出站 Transport（假 Google News / Bing）。

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"sun-panel/api/api_v1/panel/aichat"
	"sun-panel/api/api_v1/panel/smart"
	"sun-panel/models"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

type step struct {
	text string
	tool string
	args any
	// QA r2：模拟慢模型。sleep = 一个字都不出先等；stall = 输出 text 后停住不结束
	sleep time.Duration
	stall time.Duration
	// v3.4：非 0 时假模型直接回这个 HTTP 状态码（429/503 模拟“太忙”）
	status int
}

type env struct {
	t        *testing.T
	db       *gorm.DB
	r        *gin.Engine
	mu       sync.Mutex
	script   []step
	bodies   []map[string]any
	llmCalls int
	newsHits int
	sinaHits int
	aborted  int // v3.4：假模型观察到上游请求被取消的次数
	role     int // 0 = 管理员（1）；测试普通用户时设 2
	probes   map[string]int
	guest    bool
	ip       string
	status   map[string]int  // 探测返回的状态码（按 host）
	cfg      aichat.AIConfig // 假模型的 AI 配置（QA r3 用例借用）
}

func setup(t *testing.T) *env {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "t.db")), &gorm.Config{NamingStrategy: schema.NamingStrategy{SingularTable: true}})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&models.User{}, &models.ItemIconGroup{}, &models.ItemIcon{}, &models.ModuleConfig{}); err != nil {
		t.Fatal(err)
	}
	if err := models.MigrateAIV3(db); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, db: db, probes: map[string]int{}, status: map[string]int{}, ip: "1.2.3.4"}
	// v3.5：确认后的标题/描述后台补抓默认关掉（异步写库会和断言抢时间）；需要的用例自己打开
	prevBackfill := aichat.AsyncBackfill
	aichat.AsyncBackfill = func(func()) {}
	t.Cleanup(func() { aichat.AsyncBackfill = prevBackfill })
	seed(t, db)

	// 假模型：chat/completions（按脚本）+ bge-m3 向量
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(b, &body)
		switch {
		case strings.HasSuffix(r.URL.Path, "/ai/v1/chat/completions"):
			e.mu.Lock()
			e.llmCalls++
			e.bodies = append(e.bodies, body)
			s := step{text: "网站简介测试"}
			if len(e.script) > 0 {
				s, e.script = e.script[0], e.script[1:]
			}
			e.mu.Unlock()
			if s.status != 0 {
				w.WriteHeader(s.status)
				_, _ = w.Write([]byte(`{"error":"busy"}`))
				return
			}
			if s.sleep > 0 {
				select {
				case <-time.After(s.sleep):
				case <-r.Context().Done():
					e.mu.Lock()
					e.aborted++
					e.mu.Unlock()
					return
				}
			}
			w.Header().Set("Content-Type", "text/event-stream")
			if s.text != "" {
				fmt.Fprintf(w, "data: %s\n\n", mustJSON(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": s.text}}}}))
			}
			if s.stall > 0 {
				w.(http.Flusher).Flush()
				select {
				case <-time.After(s.stall):
				case <-r.Context().Done():
					e.mu.Lock()
					e.aborted++
					e.mu.Unlock()
					return
				}
			}
			if s.tool != "" {
				args, _ := json.Marshal(s.args)
				fmt.Fprintf(w, "data: %s\n\n", mustJSON(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{
					map[string]any{"index": 0, "id": fmt.Sprintf("c%d", time.Now().UnixNano()), "function": map[string]any{"name": s.tool, "arguments": string(args)}}}}}}}))
			}
			fmt.Fprint(w, "data: [DONE]\n\n")
		case strings.HasSuffix(r.URL.Path, "/ai/run/@cf/baai/bge-m3"):
			texts, _ := body["text"].([]any)
			vecs := make([][]float64, len(texts))
			reImg := regexp.MustCompile(`(?i)图|pixlr|photo|修图`)
			reVid := regexp.MustCompile(`(?i)视频|youtube|video`)
			for i, x := range texts {
				s := fmt.Sprint(x)
				v := []float64{0.05, 0.05, 0.1}
				if reImg.MatchString(s) {
					v[0] = 1
				}
				if reVid.MatchString(s) {
					v[1] = 1
				}
				vecs[i] = v
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(mustJSON(map[string]any{"result": map[string]any{"data": vecs}}))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	cfg := aichat.AIConfig{Provider: "workers-ai", BaseURL: srv.URL + "/client/v4/accounts/x/ai/run/@cf/google/gemma"}
	e.cfg = cfg

	// 出站：假 Google News / Bing；其余按 status 表返回
	prev := aichat.OutboundTransport
	aichat.OutboundTransport = rtFunc(func(req *http.Request) (*http.Response, error) {
		host := req.URL.Hostname()
		e.mu.Lock()
		e.probes[host]++
		code := e.status[host]
		e.mu.Unlock()
		switch {
		case host == "news.google.com":
			e.mu.Lock()
			e.newsHits++
			e.mu.Unlock()
			now := time.Now().UTC().Format(time.RFC1123)
			return resp(200, "application/rss+xml", `<rss><channel><item><title>苹果发布新芯片 [M5] (Pro) - 新浪科技</title><link>https://news.google.com/rss/articles/abc?x=1&amp;y=(2)</link><pubDate>`+now+`</pubDate><source url="https://tech.sina.com.cn">新浪科技</source><description>desc</description></item><item><title>旧闻 - X</title><link>https://news.google.com/rss/articles/old</link><pubDate>Mon, 01 Jan 2024 00:00:00 GMT</pubDate></item></channel></rss>`), nil
		case host == "feed.mix.sina.com.cn":
			// v3.4：新浪滚动新闻 JSON（中文新闻第一个源）
			e.mu.Lock()
			e.sinaHits++
			e.mu.Unlock()
			now := fmt.Sprint(time.Now().Unix())
			return resp(200, "application/json", `{"result":{"data":[{"title":"苹果发布新芯片 [M5] (Pro)","url":"https://tech.sina.com.cn/a(1).shtml","media_name":"新浪科技","ctime":"`+now+`"},{"title":"旧闻","url":"https://tech.sina.com.cn/old.shtml","media_name":"新浪","ctime":"1704067200"}]}}`), nil
		case host == "www.bing.com" && strings.HasPrefix(req.URL.Path, "/search"):
			return resp(200, "application/rss+xml", `<rss><channel><item><title>Photopea 在线修图</title><link>https://www.photopea.com/</link><description>免费在线 PS</description></item></channel></rss>`), nil
		}
		if code == 0 {
			code = 200
		}
		return resp(code, "text/html", "<html><head><title>T</title><meta name=\"description\" content=\"一个测试站\"></head></html>"), nil
	})
	t.Cleanup(func() { aichat.OutboundTransport = prev })

	deps := aichat.Deps{
		DB: func() *gorm.DB { return db },
		Who: func(c *gin.Context) aichat.Identity {
			role := 1
			if e.role != 0 {
				role = e.role
			}
			return aichat.Identity{UserID: 1, Guest: e.guest, IP: e.ip, Role: role, Username: "admin"}
		},
		Config: func(int) (aichat.AIConfig, aichat.AIConfig) { return cfg, cfg },
	}
	ch := aichat.NewHandlers(deps)
	sm := smart.NewHandlers(deps)
	r := gin.New()
	r.POST("/panel/ai/chat", ch.Chat)
	r.GET("/panel/ai/brief", ch.Brief)
	r.GET("/panel/ai/session/:id", ch.Session)
	r.POST("/panel/ai/proposal/:id/claim", ch.Claim)
	r.POST("/panel/ai/proposal/:id/result", ch.Result)
	r.POST("/panel/ai/proposal/:id/undo", ch.Undo)
	r.GET("/panel/smart/index", sm.Index)
	r.GET("/panel/smart/semantic", sm.Semantic)
	r.POST("/panel/smart/inspect", sm.Inspect)
	r.GET("/panel/smart/suggest", sm.Suggest)
	r.POST("/panel/smart/click", sm.Click)
	r.GET("/panel/smart/inbox", sm.Inbox)
	r.POST("/panel/smart/inbox/apply", sm.InboxApply)
	r.POST("/panel/smart/inbox/dismiss", sm.InboxDismiss)
	r.POST("/panel/smart/housekeeper/run", sm.HousekeeperRun)
	r.GET("/panel/smart/trash", sm.TrashList)
	r.POST("/panel/smart/trash/restore", sm.TrashRestore)
	r.POST("/panel/smart/trash/purge", sm.TrashPurge)
	r.GET("/panel/ai/sessions", ch.Sessions)
	r.POST("/panel/ai/session/:id/delete", ch.SessionDelete)
	e.r = r
	return e
}

func seed(t *testing.T, db *gorm.DB) {
	groups := []struct {
		id      uint
		title   string
		typ     string
		private bool
	}{{10, "谷歌", "website", false}, {11, "视频资讯", "website", false}, {12, "图片工具", "website", false}, {13, "科技", "webpage", false}, {14, "私密", "website", true}}
	for i, g := range groups {
		m := models.ItemIconGroup{Title: g.title, GroupType: g.typ, IsPrivate: g.private, UserId: 1, Sort: i}
		m.ID = g.id
		if err := db.Create(&m).Error; err != nil {
			t.Fatal(err)
		}
	}
	items := []struct {
		id         uint
		title, url string
		desc       string
		gid        int
	}{
		{1, "Youtube", "https://www.youtube.com", "传说的油管", 10},
		{2, "Gmail", "https://mail.google.com", "谷歌邮箱", 10},
		{3, "Netflix", "https://www.netflix.com", "流媒体巨头", 11},
		{4, "抖音", "https://www.douyin.com", "发现精彩内容的社交平台", 11},
		{5, "今日头条", "https://www.toutiao.com", "新闻资讯聚合", 11},
		{6, "HBO Max", "https://www.max.com/", "HBO 剧集", 11},
		{7, "Pixlr", "https://pixlr.com", "在线图片编辑", 12},
		{8, "纽约时报文章", "https://cn.nytimes.com/a", "伊朗", 13},
		{9, "私密新闻站", "https://secret-news.example.com", "内部新闻", 14},
		{10, "Muse", "https://muse.example.com", "智能创意设计工具", 12},
	}
	for i, it := range items {
		m := models.ItemIcon{Title: it.title, Url: it.url, Description: it.desc, ItemIconGroupId: it.gid, UserId: 1, Sort: i}
		m.ID = it.id
		if err := db.Create(&m).Error; err != nil {
			t.Fatal(err)
		}
	}
}

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func resp(code int, ct, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {ct}}, Body: io.NopCloser(strings.NewReader(body))}
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

type apiResp struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
	Raw  string          `json:"-"`
}

func (e *env) do(method, path string, body any, hdr map[string]string) (*httptest.ResponseRecorder, apiResp) {
	var rd io.Reader
	if body != nil {
		rd = strings.NewReader(string(mustJSON(body)))
	}
	req := httptest.NewRequest(method, path, rd)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	e.r.ServeHTTP(w, req)
	var a apiResp
	_ = json.Unmarshal(w.Body.Bytes(), &a)
	a.Raw = w.Body.String()
	return w, a
}

type chatData struct {
	SessionID string           `json:"sessionId"`
	Reply     string           `json:"reply"`
	Sites     []aichat.SiteRef `json:"sites"`
	Proposal  *struct {
		ID      string `json:"id"`
		Status  string `json:"status"`
		Changes []struct {
			Index int    `json:"index"`
			Op    string `json:"op"`
			Text  string `json:"text"`
		} `json:"changes"`
	} `json:"proposal"`
	Debug *struct {
		Tools []aichat.TraceEntry `json:"tools"`
	} `json:"debug"`
}

func (e *env) chat(msg string, script ...step) (chatData, apiResp) {
	e.mu.Lock()
	e.script = script
	e.bodies = nil
	e.llmCalls = 0
	e.mu.Unlock()
	_, a := e.do("POST", "/panel/ai/chat", map[string]any{"message": msg, "debug": true}, nil)
	var d chatData
	if a.Code == 0 {
		_ = json.Unmarshal(a.Data, &d)
	}
	return d, a
}

func toolMsgs(body map[string]any) []map[string]any {
	var out []map[string]any
	msgs, _ := body["messages"].([]any)
	for _, m := range msgs {
		mm, _ := m.(map[string]any)
		if mm["role"] == "tool" {
			out = append(out, mm)
		}
	}
	return out
}

func toolNames(body map[string]any) map[string]bool {
	out := map[string]bool{}
	ts, _ := body["tools"].([]any)
	for _, t := range ts {
		f := t.(map[string]any)["function"].(map[string]any)
		out[f["name"].(string)] = true
	}
	return out
}

// ---------------------------------------------------------------------------

func TestListDirectRender(t *testing.T) {
	e := setup(t)
	d, a := e.chat("列出所有视频类网站")
	if a.Code != 0 {
		t.Fatalf("chat failed: %s", a.Raw)
	}
	t.Log(d.Reply)
	if e.llmCalls != 0 {
		t.Errorf("list direct: want 0 LLM calls, got %d", e.llmCalls)
	}
	for _, x := range []string{"Youtube", "抖音", "Netflix", "HBO Max", "（谷歌）"} {
		if !strings.Contains(d.Reply, x) {
			t.Errorf("reply missing %q", x)
		}
	}
	for _, x := range []string{"今日头条", "Gmail"} {
		if strings.Contains(d.Reply, x) {
			t.Errorf("reply must not contain %q", x)
		}
	}
	if len(d.Sites) != 0 {
		t.Errorf("linked sites should not produce cards, got %+v", d.Sites)
	}
	if !strings.Contains(d.Reply, "[Youtube](https://www.youtube.com)") {
		t.Errorf("want well-formed Youtube link")
	}
}

func TestPrefetchAndTidyReply(t *testing.T) {
	e := setup(t)
	d, a := e.chat("有什么好用的视频网站", step{text: "推荐 [Netflix]( https://www.netflix.com ) 和 [HBO Max]（https://www.max.com/）\n---\n**重点"})
	if a.Code != 0 {
		t.Fatal(a.Raw)
	}
	if e.llmCalls != 1 {
		t.Errorf("want exactly 1 LLM call, got %d", e.llmCalls)
	}
	tm := toolMsgs(e.bodies[0])
	if len(tm) == 0 || tm[0]["name"] != "list_by_topic" || !strings.Contains(fmt.Sprint(tm[0]["content"]), "Youtube") {
		t.Errorf("prefetched list_by_topic (with Youtube) must be injected before the first model call: %+v", tm)
	}
	if strings.Contains(fmt.Sprint(tm[0]["content"]), `\u0026`) {
		t.Errorf("tool JSON must not HTML-escape")
	}
	t.Log(d.Reply)
	if !strings.Contains(d.Reply, "[Netflix](https://www.netflix.com)") || !strings.Contains(d.Reply, "[HBO Max](https://www.max.com/)") {
		t.Errorf("tidyReply should fix links: %q", d.Reply)
	}
	if strings.Contains(d.Reply, "---") || strings.Contains(d.Reply, "**") {
		t.Errorf("tidyReply should drop --- and stray **: %q", d.Reply)
	}
	for _, s := range d.Sites {
		if s.Title == "Netflix" || s.Title == "HBO Max" {
			t.Errorf("linked site %s should not get a card", s.Title)
		}
	}
}

func TestNewsDirect(t *testing.T) {
	e := setup(t)
	d, a := e.chat("今天有什么科技新闻？", step{text: "1. 苹果发布新芯片（新浪科技）"})
	if a.Code != 0 {
		t.Fatal(a.Raw)
	}
	t.Log(d.Reply)
	if e.llmCalls != 0 {
		t.Errorf("news direct: want 0 LLM calls, got %d", e.llmCalls)
	}
	// v3.4：中文新闻先走新浪滚动新闻（国内直连可用），拿到结果就不再请求 Google
	if e.sinaHits != 1 || e.newsHits != 0 || !strings.Contains(d.Reply, "新浪科技") {
		t.Errorf("news via sina roll with source: sina=%d google=%d", e.sinaHits, e.newsHits)
	}
	if strings.Contains(d.Reply, "旧闻") {
		t.Errorf("old news must be filtered")
	}
	if !regexp.MustCompile(`(?m)^1\. \[[^\]]+\]\(https?://[^\s()]+\)`).MatchString(d.Reply) {
		t.Errorf("news links must be well-formed: %q", d.Reply)
	}
	if !strings.Contains(d.Reply, "【M5】") || !strings.Contains(d.Reply, "%28") {
		t.Errorf("mdLink must escape brackets/parens: %q", d.Reply)
	}
	if !strings.HasPrefix(d.Reply, "「科技」相关最近 3 天的新闻") {
		t.Errorf("news head: %q", d.Reply)
	}
}

func TestWebSearchCappedAt2(t *testing.T) {
	legacyMultiStep(t) // 提速版：这里测的是旧的多轮工具模式（XPANEL_AI_SINGLE_CALL=0）下的每轮上限
	e := setup(t)
	d, a := e.chat("帮我查查 photopea 是什么",
		step{tool: "web_search", args: map[string]any{"query": "a"}},
		step{tool: "web_search", args: map[string]any{"query": "b"}},
		step{tool: "web_search", args: map[string]any{"query": "c"}},
		step{text: "好了"})
	if a.Code != 0 {
		t.Fatal(a.Raw)
	}
	var ws []aichat.TraceEntry
	for _, x := range d.Debug.Tools {
		if x.Name == "web_search" {
			ws = append(ws, x)
		}
	}
	if len(ws) != 3 || !ws[0].OK || !ws[1].OK || ws[2].OK {
		t.Fatalf("want ok,ok,rejected; got %+v", ws)
	}
	last := e.bodies[len(e.bodies)-1]
	tm := toolMsgs(last)
	if !strings.Contains(fmt.Sprint(tm[len(tm)-1]["content"]), "本轮已经搜过两次了") {
		t.Errorf("3rd search must be refused with a wrap-up hint")
	}
	if d.Reply != "好了" {
		t.Errorf("reply %q", d.Reply)
	}
}

func TestRetouchTopic(t *testing.T) {
	e := setup(t)
	_, a := e.chat("有什么好用的修图网站", step{text: "没有"})
	if a.Code != 0 {
		t.Fatal(a.Raw)
	}
	tm := toolMsgs(e.bodies[0])
	c := fmt.Sprint(tm[0]["content"])
	var parsed struct {
		Sites []struct{ Title string } `json:"sites"`
	}
	_ = json.Unmarshal([]byte(c), &parsed)
	got := map[string]bool{}
	for _, s := range parsed.Sites {
		got[s.Title] = true
	}
	if !got["Pixlr"] {
		t.Errorf("修图 must find Pixlr: %s", c)
	}
	if got["Muse"] {
		t.Errorf("Muse (设计工具) must not be a sure 修图 site")
	}
}

func TestGuestIsolation(t *testing.T) {
	e := setup(t)
	e.guest = true
	d, a := e.chat("列出所有新闻网站")
	if a.Code != 0 {
		t.Fatal(a.Raw)
	}
	t.Log(d.Reply)
	if strings.Contains(a.Raw, "纽约时报文章") || strings.Contains(a.Raw, "私密新闻站") {
		t.Errorf("guest must never see bookmarks/private groups: %s", a.Raw)
	}
	if !strings.Contains(d.Reply, "今日头条") {
		t.Errorf("guest should still see public news site")
	}
	if d.Debug != nil {
		t.Errorf("guest must not get debug")
	}

	// 访客走模型：工具表里没有任何写工具；模型硬调 propose_changes 也会被拒
	_, a = e.chat("Pixlr 不想要了，你看着处理", step{tool: "propose_changes", args: map[string]any{"summary": "x", "changes": []any{map[string]any{"op": "delete", "item_id": 7}}}}, step{text: "访客不能删"})
	if a.Code != 0 {
		t.Fatal(a.Raw)
	}
	names := toolNames(e.bodies[0])
	for n := range aichat.GuestBlockedTools {
		if names[n] {
			t.Errorf("guest got blocked tool %s", n)
		}
	}
	if !names["search_sites"] || !names["web_search"] {
		t.Errorf("guest should still have read tools: %v", names)
	}
	tm := toolMsgs(e.bodies[1])
	if !strings.Contains(fmt.Sprint(tm[len(tm)-1]["content"]), "访客不能使用这个功能") {
		t.Errorf("guest propose_changes must be refused")
	}
	sys := fmt.Sprint(e.bodies[0]["messages"].([]any)[0].(map[string]any)["content"])
	if strings.Contains(sys, "propose_changes") || !strings.Contains(sys, "访客") || strings.Contains(sys, "私密") || strings.Contains(sys, "科技(") {
		t.Errorf("guest system prompt leaks: %s", sys)
	}
	var n int64
	e.db.Model(&models.AiProposal{}).Count(&n)
	if n != 0 {
		t.Errorf("guest created a proposal")
	}

	// 访客：brief 无体检数，smart 索引不含收藏/私密，管家/待整理/回收站/claim 一律拒绝
	_, a = e.do("GET", "/panel/ai/brief", nil, nil)
	var b aichat.BriefResult
	_ = json.Unmarshal(a.Data, &b)
	if !b.Guest || b.Duplicates != 0 || b.NoDescription != 0 || b.NoIcon != 0 || b.Username != "" || b.Total != 8 || b.Bookmarks != 0 || b.Groups != 3 || b.PrivateGroups != 0 {
		t.Errorf("guest brief wrong: %+v", b)
	}
	_, a = e.do("GET", "/panel/smart/index", nil, nil)
	if strings.Contains(a.Raw, "纽约时报文章") || strings.Contains(a.Raw, "私密") || a.Code != 0 {
		t.Errorf("guest index leaks: %s", a.Raw)
	}
	for _, p := range []string{"/panel/smart/housekeeper/run", "/panel/smart/inbox/apply", "/panel/smart/trash/restore", "/panel/smart/inspect", "/panel/ai/proposal/p_x/claim", "/panel/ai/proposal/p_x/result"} {
		_, a = e.do("POST", p, map[string]any{}, nil)
		if a.Code == 0 {
			t.Errorf("guest POST %s must be rejected: %s", p, a.Raw)
		}
	}
	for _, p := range []string{"/panel/smart/inbox", "/panel/smart/trash"} {
		_, a = e.do("GET", p, nil, nil)
		if a.Code == 0 {
			t.Errorf("guest GET %s must be rejected", p)
		}
	}
	if e.probes["pixlr.com"] != 0 {
		t.Errorf("guest triggered link probes")
	}
}

func TestProposalClaimRevalidatesAndTrash(t *testing.T) {
	e := setup(t)
	d, a := e.chat("把 Pixlr 删了，Gmail 挪到图片工具",
		step{tool: "propose_changes", args: map[string]any{"summary": "整理", "changes": []any{
			map[string]any{"op": "delete", "item_id": 7},
			map[string]any{"op": "move", "item_id": 2, "group_id": 12},
			map[string]any{"op": "add", "url": "http://192.168.1.1/admin", "group_id": 12},
		}}},
		step{text: "确认卡已生成"})
	if a.Code != 0 || d.Proposal == nil {
		t.Fatalf("no proposal: %s", a.Raw)
	}
	if len(d.Proposal.Changes) != 2 || d.Proposal.Changes[0].Op != "delete" || d.Proposal.Changes[1].Op != "move" {
		t.Fatalf("proposal changes: %+v (LAN add must be rejected)", d.Proposal.Changes)
	}
	pid := d.Proposal.ID

	// 出卡后 Gmail 被删了：claim 时这条应被拒，delete 照常放行
	e.db.Delete(&models.ItemIcon{}, 2)
	_, a = e.do("POST", "/panel/ai/proposal/"+pid+"/claim", map[string]any{"indexes": []int{0, 1}}, nil)
	var cl struct {
		Changes []struct {
			Index int    `json:"index"`
			Op    string `json:"op"`
		} `json:"changes"`
		Rejected []aichat.Rejected `json:"rejected"`
	}
	_ = json.Unmarshal(a.Data, &cl)
	if a.Code != 0 || len(cl.Changes) != 1 || cl.Changes[0].Index != 0 || len(cl.Rejected) != 1 || cl.Rejected[0].Index != 1 {
		t.Fatalf("claim must re-validate: %s", a.Raw)
	}
	_, a = e.do("POST", "/panel/ai/proposal/"+pid+"/claim", map[string]any{}, nil)
	if a.Code == 0 || !strings.Contains(a.Msg, "处理过") {
		t.Errorf("second claim must fail: %s", a.Raw)
	}

	// 前端用 itemIcon/deletes 软删后回报：记进回收站
	e.db.Delete(&models.ItemIcon{}, 7)
	_, a = e.do("POST", "/panel/ai/proposal/"+pid+"/result", map[string]any{"results": []any{map[string]any{"index": 0, "ok": true}}}, nil)
	if a.Code != 0 {
		t.Fatal(a.Raw)
	}
	var p models.AiProposal
	e.db.First(&p, "id = ?", pid)
	if p.Status != "done" {
		t.Errorf("status %s", p.Status)
	}
	_, a = e.do("GET", "/panel/smart/trash", nil, nil)
	var tr []smart.TrashEntry
	_ = json.Unmarshal(a.Data, &tr)
	if len(tr) != 1 || tr[0].ItemID != 7 || tr[0].URL != "https://pixlr.com" {
		t.Fatalf("trash: %s", a.Raw)
	}
	_, a = e.do("POST", "/panel/smart/trash/restore", map[string]any{"ids": []int{7}}, nil)
	if !strings.Contains(a.Raw, `"restored":1`) {
		t.Fatalf("restore: %s", a.Raw)
	}
	var it models.ItemIcon
	if err := e.db.First(&it, 7).Error; err != nil {
		t.Errorf("Pixlr should be back: %v", err)
	}
	_, a = e.do("GET", "/panel/smart/trash", nil, nil)
	if strings.Contains(a.Raw, "Pixlr") {
		t.Errorf("trash should be empty after restore")
	}

	// 下一轮历史里带〔备注〕：提议状态
	e.mu.Lock()
	e.script = []step{{text: "好"}}
	e.bodies = nil
	e.mu.Unlock()
	_, a = e.do("POST", "/panel/ai/chat", map[string]any{"message": "刚才那个做完了吗", "sessionId": d.SessionID}, nil)
	msgs := fmt.Sprint(e.bodies[0]["messages"])
	if !strings.Contains(msgs, "〔备注：") || !strings.Contains(msgs, "已执行") {
		t.Errorf("history must carry proposal note: %s", msgs)
	}

	// 读过外部内容后删除被拒（防注入）
	_, a2 := e.chat("搜一下然后删掉 Muse", step{tool: "web_search", args: map[string]any{"query": "muse"}},
		step{tool: "propose_changes", args: map[string]any{"summary": "删", "changes": []any{map[string]any{"op": "delete", "item_id": 10}}}}, step{text: "x"})
	if strings.Contains(a2.Raw, `"proposal":{`) {
		t.Errorf("tainted turn must not produce a delete proposal: %s", a2.Raw)
	}
}

func TestBriefCounts(t *testing.T) {
	e := setup(t)
	dup := models.ItemIcon{Title: "Youtube 备份", Url: "https://youtube.com/", ItemIconGroupId: 12, UserId: 1}
	e.db.Create(&dup)
	_, a := e.do("GET", "/panel/ai/brief", nil, nil)
	var b aichat.BriefResult
	_ = json.Unmarshal(a.Data, &b)
	// 网站导航：组 10/11/12/14 共 10 个站（含私密组），网页收藏 1 条
	if b.Total != 10 || b.Bookmarks != 1 || b.Groups != 4 || b.PrivateGroups != 1 || b.Duplicates != 1 || b.NoIcon != 10 || b.NoDescription != 1 || b.Username != "admin" || b.Guest {
		t.Errorf("owner brief wrong: %+v", b)
	}
}

func TestSSEEvents(t *testing.T) {
	e := setup(t)
	e.script = []step{{text: "你好，"}, {text: "unused"}}
	w, _ := e.do("POST", "/panel/ai/chat", map[string]any{"message": "你好"}, map[string]string{"Accept": "text/event-stream"})
	if !strings.HasPrefix(w.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("content-type %s", w.Header().Get("Content-Type"))
	}
	var events []string
	sc := bufio.NewScanner(strings.NewReader(w.Body.String()))
	var done map[string]any
	for sc.Scan() {
		l := sc.Text()
		if strings.HasPrefix(l, "event: ") {
			events = append(events, l[7:])
		}
		if strings.HasPrefix(l, "data: ") && len(events) > 0 && events[len(events)-1] == "done" {
			_ = json.Unmarshal([]byte(l[6:]), &done)
		}
	}
	got := strings.Join(events, ",")
	if !strings.HasPrefix(got, "progress,session,") || !strings.Contains(got, "delta") || !strings.HasSuffix(got, "done") {
		t.Errorf("events: %s", got)
	}
	if done["reply"] != "你好，" || done["sessionId"] == "" {
		t.Errorf("done: %+v", done)
	}
	// 会话：主人能读，访客读不到
	_, a := e.do("GET", "/panel/ai/session/"+fmt.Sprint(done["sessionId"]), nil, nil)
	if a.Code != 0 || !strings.Contains(a.Raw, "你好，") {
		t.Errorf("session: %s", a.Raw)
	}
	e.guest = true
	_, a = e.do("GET", "/panel/ai/session/"+fmt.Sprint(done["sessionId"]), nil, nil)
	if a.Code == 0 {
		t.Errorf("guest must not read owner session")
	}
}

func TestSSEError(t *testing.T) {
	e := setup(t)
	w, _ := e.do("POST", "/panel/ai/chat", map[string]any{"message": "  "}, map[string]string{"Accept": "text/event-stream"})
	if !strings.Contains(w.Body.String(), "event: error") || !strings.Contains(w.Body.String(), "消息为空") {
		t.Errorf("want error event: %s", w.Body.String())
	}
}

func TestRateLimitGuest(t *testing.T) {
	e := setup(t)
	e.guest = true
	for i := 0; i < 8; i++ {
		if _, a := e.chat("你好"); a.Code != 0 {
			t.Fatalf("call %d failed: %s", i, a.Raw)
		}
	}
	if _, a := e.chat("你好"); a.Code == 0 || !strings.Contains(a.Msg, "太快") {
		t.Errorf("9th guest call must be limited: %s", a.Raw)
	}
	// 另一个访客 IP 不受影响
	e.ip = "5.6.7.8"
	if _, a := e.chat("你好"); a.Code != 0 {
		t.Errorf("other guest should pass: %s", a.Raw)
	}
}

func TestSmartInboxApplyTrashRestore(t *testing.T) {
	e := setup(t)
	dup := models.ItemIcon{Title: "Youtube 备份", Url: "https://youtube.com/", ItemIconGroupId: 12, UserId: 1}
	e.db.Create(&dup)
	_, a := e.do("GET", "/panel/smart/inbox", nil, nil)
	var ib smart.Inbox
	_ = json.Unmarshal(a.Data, &ib)
	var dupEntry *smart.InboxEntry
	for i := range ib.Entries {
		if ib.Entries[i].Kind == "dup" {
			dupEntry = &ib.Entries[i]
		}
	}
	if dupEntry == nil || dupEntry.ItemID != int(dup.ID) || dupEntry.KeepID != 1 {
		t.Fatalf("inbox dup: %s", a.Raw)
	}
	_, a = e.do("POST", "/panel/smart/inbox/apply", map[string]any{"actions": []any{map[string]any{"kind": "dup", "itemId": dup.ID}}}, nil)
	if a.Code != 0 || !strings.Contains(a.Raw, `"ok":true`) {
		t.Fatal(a.Raw)
	}
	var n int64
	e.db.Model(&models.ItemIcon{}).Where("id = ?", dup.ID).Count(&n)
	if n != 0 {
		t.Errorf("dup should be soft-deleted")
	}
	e.db.Unscoped().Model(&models.ItemIcon{}).Where("id = ?", dup.ID).Count(&n)
	if n != 1 {
		t.Errorf("soft delete must keep the row")
	}
	_, a = e.do("GET", "/panel/smart/trash", nil, nil)
	if !strings.Contains(a.Raw, "重复") {
		t.Errorf("trash reason: %s", a.Raw)
	}
	_, a = e.do("POST", "/panel/smart/trash/restore", map[string]any{"ids": []uint{dup.ID}}, nil)
	e.db.Model(&models.ItemIcon{}).Where("id = ?", dup.ID).Count(&n)
	if n != 1 || !strings.Contains(a.Raw, `"restored":1`) {
		t.Errorf("restore failed: %s", a.Raw)
	}
	// 忽略后不再出现
	e.do("POST", "/panel/smart/inbox/dismiss", map[string]any{"items": []any{map[string]any{"kind": "dup", "itemId": dup.ID}}}, nil)
	_, a = e.do("GET", "/panel/smart/inbox", nil, nil)
	if strings.Contains(a.Raw, `"kind":"dup"`) {
		t.Errorf("dismissed dup reappeared")
	}
	// 30 天前的回收站记录会被清理
	aichat.RecordTrash(e.db, 1, aichat.TrashItem{ID: 3, Title: "Netflix"}, "旧")
	e.db.Model(&models.SmartTrash{}).Where("item_id = 3").Update("deleted_at", time.Now().Add(-31*24*time.Hour).UnixMilli())
	aichat.PurgeTrash(e.db)
	e.db.Model(&models.SmartTrash{}).Count(&n)
	if n != 0 {
		t.Errorf("old trash should be purged")
	}
}

func TestHousekeeperDeadLinks(t *testing.T) {
	e := setup(t)
	e.status["pixlr.com"] = 404
	e.status["www.netflix.com"] = 403 // 拦截探测不算失败
	e.db.Create(&models.ItemIcon{Title: "NoDesc", Url: "https://nodesc.example.com", ItemIconGroupId: 12, UserId: 1})
	for i := 0; i < 2; i++ {
		_, a := e.do("POST", "/panel/smart/housekeeper/run", nil, nil)
		if a.Code != 0 {
			t.Fatal(a.Raw)
		}
		e.db.Model(&models.HkState{}).Where("user_id = 1").Update("link_cursor", 0)
	}
	_, a := e.do("GET", "/panel/smart/inbox", nil, nil)
	if !strings.Contains(a.Raw, `"kind":"dead","itemId":7`) {
		t.Errorf("pixlr should be dead after 2 fails: %s", a.Raw)
	}
	if strings.Contains(a.Raw, `"kind":"dead","itemId":3`) {
		t.Errorf("403 must not count as dead")
	}
	if !strings.Contains(a.Raw, `"kind":"desc"`) {
		t.Errorf("housekeeper should suggest descriptions: %s", a.Raw)
	}
}

func TestCheckLinksTool(t *testing.T) {
	legacyMultiStep(t) // 提速版：这里测的是旧的多轮工具模式（XPANEL_AI_SINGLE_CALL=0）下的每轮上限
	e := setup(t)
	e.status["pixlr.com"] = 500
	d, a := e.chat("链接都还好吗", step{tool: "check_links", args: map[string]any{}}, step{tool: "check_links", args: map[string]any{}}, step{text: "查完了"})
	if a.Code != 0 {
		t.Fatal(a.Raw)
	}
	tm := toolMsgs(e.bodies[2])
	first, second := fmt.Sprint(tm[0]["content"]), fmt.Sprint(tm[1]["content"])
	if !strings.Contains(first, `"probedThisTurn":8`) || !strings.Contains(second, `"probedThisTurn":0`) {
		t.Errorf("check_links probes once per turn (max 8): %s | %s", first, second)
	}
	_ = d
}

func TestSmartIndexSuggestClick(t *testing.T) {
	e := setup(t)
	w, a := e.do("GET", "/panel/smart/index", nil, nil)
	tag := w.Header().Get("ETag")
	if a.Code != 0 || tag == "" || !strings.HasPrefix(tag, `"o`) || !strings.Contains(a.Raw, "纽约时报文章") {
		t.Fatalf("owner index: %s", a.Raw)
	}
	w, _ = e.do("GET", "/panel/smart/index", nil, map[string]string{"If-None-Match": tag})
	if w.Code != 304 {
		t.Errorf("want 304, got %d", w.Code)
	}
	for i := 0; i < 3; i++ {
		e.do("POST", "/panel/smart/click", map[string]any{"itemId": 7, "hour": 9, "weekend": false}, nil)
	}
	e.do("POST", "/panel/smart/click", map[string]any{"itemId": 3, "hour": 22, "weekend": false}, nil)
	_, a = e.do("GET", "/panel/smart/suggest?hour=9&weekend=0", nil, nil)
	var rows []smart.SuggestRow
	_ = json.Unmarshal(a.Data, &rows)
	if len(rows) < 2 || rows[0].ID != 7 {
		t.Errorf("suggest: %s", a.Raw)
	}
	_, a = e.do("GET", "/panel/smart/semantic?q=修图", nil, nil)
	if a.Code != 0 || !strings.Contains(a.Raw, `"id":7`) {
		t.Errorf("semantic: %s", a.Raw)
	}
	_, a = e.do("POST", "/panel/smart/inspect", map[string]any{"url": "https://www.youtube.com/"}, nil)
	if a.Code != 0 || !strings.Contains(a.Raw, `"duplicate":{"id":1`) {
		t.Errorf("inspect dup: %s", a.Raw)
	}
	_, a = e.do("POST", "/panel/smart/inspect", map[string]any{"url": "http://127.0.0.1:8080/"}, nil)
	if a.Code == 0 {
		t.Errorf("inspect must refuse private address")
	}
}

// legacyMultiStep 提速版默认单次调用（工具最多一轮）；测旧多轮模式的用例临时切回旧模式
func legacyMultiStep(t *testing.T) {
	old := aichat.SingleCallEnabled
	aichat.SingleCallEnabled = false
	t.Cleanup(func() { aichat.SingleCallEnabled = old })
}
