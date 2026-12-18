package aichat

// QA 第三轮（2026-12-18）修复的单元用例。端到端用例见 smart/qa_fix_r3_e2e_test.go。

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sun-panel/models"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func r3Entries(n int, prefix string) []LinkEntry {
	out := make([]LinkEntry, n)
	for i := range out {
		out[i] = LinkEntry{ID: i + 1, Title: fmt.Sprintf("%s%02d", prefix, i+1), URL: fmt.Sprintf("https://%s%d.example.com/", strings.ToLower(prefix), i+1), Group: "工具", Status: 0, Reason: "连接超时"}
	}
	return out
}

// #1 数量 = 列出 + “另 M 个”；17 个疑似全部列出
func TestR3LinkReportCounts(t *testing.T) {
	r := &LinkReport{Total: 120, Checked: 110, NotChecked: 10, Suspect: r3Entries(17, "Sus"), Dead: r3Entries(2, "Dead")}
	BuildLinkReport(r, LinkListCap)
	if r.SuspectCount != 17 || r.DeadCount != 2 || !strings.Contains(r.Summary, "疑似 17 个") || !strings.Contains(r.Summary, "死链 2 个") {
		t.Fatalf("summary: %s", r.Summary)
	}
	for _, e := range append(append([]LinkEntry{}, r.Dead...), r.Suspect...) {
		if !strings.Contains(r.Text, e.Title) || !strings.Contains(r.Text, e.URL) {
			t.Errorf("report must list %s: %s", e.Title, r.Text)
		}
	}
	if strings.Contains(r.Text, "等") || strings.Contains(r.Text, "另 ") {
		t.Errorf("nothing should be elided for 17 items: %s", r.Text)
	}
	if !strings.Contains(r.Text, "连接超时") || !strings.Contains(r.Text, "还有 10 个站没检测过") {
		t.Errorf("reasons / not-checked note missing: %s", r.Text)
	}
	// 超过上限：前 30 个 + “另 15 个”
	big := &LinkReport{Total: 200, Checked: 200, Suspect: r3Entries(45, "Big")}
	BuildLinkReport(big, LinkListCap)
	listed := 0
	for _, e := range big.Suspect {
		if strings.Contains(big.Text, "["+e.Title+"]") {
			listed++
		}
	}
	if listed != 30 || !strings.Contains(big.Text, "另 15 个") || !strings.Contains(big.Summary, "疑似 45 个") {
		t.Errorf("want 30 listed + 另 15 个, got listed=%d: %s", listed, big.Text)
	}
	if len(big.Suspect) != 45 {
		t.Errorf("structured result must keep all items")
	}
	// 模型回答漏写名单
	miss := r.MissingNames("疑似 17 个，比如 Sus01、Sus02 等", LinkListCap)
	if len(miss) != 17 {
		t.Errorf("want 17 missing (15 suspects + 2 dead), got %d %v", len(miss), miss)
	}
	if m := r.MissingNames(r.Text, LinkListCap); len(m) != 0 {
		t.Errorf("full report misses nothing: %v", m)
	}
}

func TestR3LinkIntent(t *testing.T) {
	yes := []string{"检测死链", "有死链吗", "帮我检查一下链接", "哪些网站打不开了", "有没有失效的链接", "查一下死链", "broken links"}
	no := []string{"删除死链", "帮我清理死链", "链接都还好吗", "打开 GitHub", "列出所有视频类网站", "帮我整理"}
	for _, s := range yes {
		if !IsLinkCheckIntent(s) {
			t.Errorf("should be link-check intent: %s", s)
		}
	}
	for _, s := range no {
		if IsLinkCheckIntent(s) {
			t.Errorf("should NOT be link-check intent: %s", s)
		}
	}
}

// #5 回答里重复的链接行只留一行
func TestR3DedupeLinkLines(t *testing.T) {
	in := "推荐：\n- [GitHub](https://github.com/) 代码托管\n- [Gitee](https://gitee.com) 国内\n- [GitHub](https://www.github.com) 代码托管平台\n1. [Gitee](https://gitee.com/)\n正文里再提 [GitHub](https://github.com) 不算列表行"
	out := DedupeLinkLines(in)
	if strings.Count(out, "[GitHub]") != 2 || strings.Count(out, "[Gitee]") != 1 {
		t.Errorf("dedupe: %s", out)
	}
	if !strings.Contains(out, "正文里再提") {
		t.Errorf("non-list lines must stay: %s", out)
	}
}

// #2 模型服务报错不外泄：401/403/429/5xx/连不上 都翻成中文，原文只在日志里
func TestR3ProviderErrorFriendly(t *testing.T) {
	cases := []struct {
		code int
		body string
		want string
	}{
		{401, `{"type":"error","error":{"type":"authentication_error","message":"Invalid API key"}}`, MsgModelConfig},
		{403, `{"error":"forbidden"}`, MsgModelConfig},
		{429, `{"error":"rate limited"}`, "太忙"},
		{429, `{"errors":[{"message":"you have used up your daily free allocation of 10,000 neurons"}]}`, "额度"},
		{502, `bad gateway`, "暂时出错"},
		{400, `{"error":"bad request sk-abcdefghijkl"}`, "联系管理员"},
	}
	for _, c := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(c.code)
			_, _ = w.Write([]byte(c.body))
		}))
		_, err := Chat(context.Background(), AIConfig{Provider: "openai", BaseURL: srv.URL + "/v1", APIKey: "sk-test-not-real"}, ChatRequest{Messages: []ChatMsg{{Role: "user", Content: "hi"}}, Timeout: 5 * time.Second}, nil)
		srv.Close()
		msg := FriendlyErr(err)
		if !strings.Contains(msg, c.want) {
			t.Errorf("%d: want %q in %q", c.code, c.want, msg)
		}
		for _, leak := range []string{"Invalid", "authentication", "401", "403", "sk-", "neurons", "gateway", "127.0.0.1"} {
			if strings.Contains(msg, leak) {
				t.Errorf("%d: user-facing message leaks %q: %q", c.code, leak, msg)
			}
		}
	}
	// 连不上
	_, err := Chat(context.Background(), AIConfig{Provider: "openai", BaseURL: "http://127.0.0.1:1/v1"}, ChatRequest{Messages: []ChatMsg{{Role: "user", Content: "hi"}}, Timeout: 3 * time.Second}, nil)
	if m := FriendlyErr(err); !strings.Contains(m, "连不上 AI 服务") || strings.Contains(m, "127.0.0.1") {
		t.Errorf("connect error: %q", m)
	}
	// 旧格式字符串兜底
	if FriendlyError(`模型接口 401：{"message":"Invalid API key"}`) != MsgModelConfig {
		t.Errorf("legacy 401 string must map to config message")
	}
	if logSafe(`{"key":"sk-abcdef123456"} Bearer abcdefghijk`) == "" || strings.Contains(logSafe(`Bearer abcdefghijk`), "abcdefghijk") {
		t.Errorf("logSafe must mask bearer tokens: %s", logSafe(`Bearer abcdefghijk`))
	}
}

func r3DB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "r3.db")), &gorm.Config{NamingStrategy: schema.NamingStrategy{SingularTable: true}})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&models.User{}); err != nil {
		t.Fatal(err)
	}
	return db
}

// #2 根因：AI 配置按“当前用户”读。现在所有人用管理员那一份
func TestR3PanelConfigOwner(t *testing.T) {
	db := r3DB(t)
	if PanelConfigOwner(db) != 0 {
		t.Fatal("empty db → 0")
	}
	u1 := models.User{Username: "qa-user", Role: 2}
	u1.ID = 1
	u2 := models.User{Username: "admin", Role: RoleAdmin}
	u2.ID = 2
	u3 := models.User{Username: "admin2", Role: RoleAdmin}
	u3.ID = 3
	for _, u := range []*models.User{&u1, &u2, &u3} {
		if err := db.Create(u).Error; err != nil {
			t.Fatal(err)
		}
	}
	if got := PanelConfigOwner(db); got != 2 {
		t.Errorf("owner = earliest admin, got %d", got)
	}
	var asked []int
	deps := Deps{DB: func() *gorm.DB { return db }, Config: func(uid int) (AIConfig, AIConfig) {
		asked = append(asked, uid)
		return AIConfig{BaseURL: fmt.Sprintf("u%d", uid)}, AIConfig{}
	}}
	for _, who := range []int{1, 2, 0} { // 普通用户 / 管理员 / 访客
		c, _ := deps.PanelConfig(who)
		if c.BaseURL != "u2" {
			t.Errorf("user %d got config of %s", who, c.BaseURL)
		}
	}
	// 没有管理员 → 最早的用户
	db.Where("role = ?", RoleAdmin).Delete(&models.User{})
	if got := PanelConfigOwner(db); got != 1 {
		t.Errorf("no admin → earliest user, got %d", got)
	}
}

// #3 心跳间隔：默认 8 秒，夹在 3~15 秒
func TestR3HeartbeatInterval(t *testing.T) {
	cases := map[string]time.Duration{"": 8 * time.Second, "8s": 8 * time.Second, "55s": 15 * time.Second, "55": 15 * time.Second,
		"1": 3 * time.Second, "5": 5 * time.Second, "4500ms": 4500 * time.Millisecond, "abc": 8 * time.Second, "-3s": 3 * time.Second}
	for in, want := range cases {
		if got := parseHeartbeat(in); got != want {
			t.Errorf("parseHeartbeat(%q)=%v want %v", in, got, want)
		}
	}
	t.Setenv("XPANEL_SSE_HEARTBEAT", "12s")
	if HeartbeatInterval() != 12*time.Second {
		t.Errorf("env not honored")
	}
}

// #5 “本地新闻”：默认中文地区，Bing 带市场参数，“本地”换成城市或“国内”
func TestR3NewsRegion(t *testing.T) {
	t.Setenv("XPANEL_NEWS_REGION", "")
	t.Setenv("XPANEL_NEWS_CITY", "")
	if q := localizeNewsQuery("本地 新闻"); q != "国内 新闻" {
		t.Errorf("localize: %q", q)
	}
	r := NewsRegionFor("国内 新闻")
	if r.Code != "zh-CN" || !strings.Contains(r.Bing, "setlang=zh-hans") || !strings.Contains(r.Google, "gl=CN") {
		t.Errorf("zh query → zh-CN: %+v", r)
	}
	if NewsRegionFor("apple").Code != "en-US" {
		t.Errorf("english query without config → en-US")
	}
	t.Setenv("XPANEL_NEWS_CITY", "上海")
	if q := localizeNewsQuery("本地 新闻"); q != "上海 新闻" {
		t.Errorf("city: %q", q)
	}
	t.Setenv("XPANEL_NEWS_REGION", "zh-TW")
	if NewsRegionFor("新闻").Code != "zh-TW" || NewsRegionFor("apple").Code != "zh-TW" {
		t.Errorf("configured region must be used")
	}
	t.Setenv("XPANEL_NEWS_REGION", "en-US")
	if NewsRegionFor("新闻").Code != "zh-CN" {
		t.Errorf("chinese query with non-chinese region falls back to zh-CN")
	}
}

// #4 状态永远不能写回 pending
func TestR3NoRevertToPending(t *testing.T) {
	db := r3DB(t)
	if err := db.AutoMigrate(&models.AiProposal{}); err != nil {
		t.Fatal(err)
	}
	p, err := CreateProposal(db, "s_x", 1, "删除", []Change{{Op: "delete", ItemID: 9}})
	if err != nil {
		t.Fatal(err)
	}
	if err := ClaimProposal(db, p.ID, 1, ReclaimAfterMs); err != nil {
		t.Fatal(err)
	}
	if SetProposalStatus(db, p.ID, "pending", nil) == nil {
		t.Errorf("SetProposalStatus must refuse pending")
	}
	if ok, _ := SetProposalStatusGuarded(db, p.ID, 1, "pending", nil); ok {
		t.Errorf("guarded set must refuse pending")
	}
	if GetProposal(db, p.ID, 1).Status != "executing" {
		t.Errorf("status changed")
	}
}

// 测试中发现：“删除今日头条”被当成新闻意图
func TestR3NewsIntentNotForWrites(t *testing.T) {
	for _, s := range []string{"删除今日头条", "把头条移到视频资讯", "添加头条到资讯"} {
		if in := DetectIntent(s); in != nil && in.Kind == "news" {
			t.Errorf("%s must not be a news intent", s)
		}
	}
	if in := DetectIntent("今天有什么新闻"); in == nil || in.Kind != "news" {
		t.Errorf("plain news ask must still be news")
	}
}
