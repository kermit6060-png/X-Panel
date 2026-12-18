package smart_test

// QA 第三轮（2026-12-18）端到端用例：死链名单完整、模型报错不外泄 + 面板级 AI 配置、心跳、确认卡状态不回退、重复链接。

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"sun-panel/api/api_v1/panel/aichat"
	"sun-panel/models"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// 造 n 个“只失败过一次”的站（疑似），返回站名
func r3Suspects(t *testing.T, e *env, n int) []string {
	t.Helper()
	var names []string
	now := time.Now().UnixMilli()
	for i := 0; i < n; i++ {
		title := fmt.Sprintf("Probe%02d", i+1)
		u := fmt.Sprintf("https://probe%02d.example.net/", i+1)
		m := models.ItemIcon{Title: title, Url: u, ItemIconGroupId: 12, UserId: 1, Sort: 100 + i}
		m.ID = uint(100 + i)
		if err := e.db.Create(&m).Error; err != nil {
			t.Fatal(err)
		}
		e.db.Create(&models.ItemHealth{UserId: 1, ItemId: int(m.ID), Url: u, Status: 0, FailCount: 1, Error: "dial tcp: i/o timeout", CheckedAt: now})
		names = append(names, title)
	}
	return names
}

type r3Chat struct {
	Reply      string             `json:"reply"`
	LinkReport *aichat.LinkReport `json:"linkReport"`
}

// #1 “检测死链”服务端直出：疑似 17 个就列 17 个，结构化结果也是 17 条，0 次模型调用
func TestR3DeadLinkDirectFull(t *testing.T) {
	e := setup(t)
	names := r3Suspects(t, e, 17)
	_, a := e.chat("检测死链")
	if a.Code != 0 {
		t.Fatal(a.Raw)
	}
	var d r3Chat
	_ = json.Unmarshal(a.Data, &d)
	if e.llmCalls != 0 {
		t.Errorf("dead-link report must not call the model, calls=%d", e.llmCalls)
	}
	if !strings.Contains(d.Reply, "疑似 17 个") {
		t.Errorf("count: %s", d.Reply)
	}
	for _, n := range names {
		if !strings.Contains(d.Reply, "["+n+"]") {
			t.Errorf("reply must list %s", n)
		}
	}
	if strings.Contains(d.Reply, "等") {
		t.Errorf("no silent truncation: %s", d.Reply)
	}
	if d.LinkReport == nil || d.LinkReport.SuspectCount != 17 || len(d.LinkReport.Suspect) != 17 || d.LinkReport.Suspect[0].Reason != "连接超时" {
		t.Errorf("structured report: %+v", d.LinkReport)
	}
}

// #1 模型自己调 check_links、只写了几个名字加“等”：服务端补上完整名单
func TestR3DeadLinkModelPathAppends(t *testing.T) {
	e := setup(t)
	names := r3Suspects(t, e, 17)
	_, a := e.chat("链接都还好吗",
		step{tool: "check_links", args: map[string]any{}},
		step{text: "疑似 17 个，主要是 Probe01、Probe02、Probe03、Probe04 等。"})
	if a.Code != 0 {
		t.Fatal(a.Raw)
	}
	var d r3Chat
	_ = json.Unmarshal(a.Data, &d)
	for _, n := range names {
		if !strings.Contains(d.Reply, n) {
			t.Errorf("missing %s in reply: %s", n, d.Reply)
		}
	}
	if !strings.Contains(d.Reply, "完整检测结果") || d.LinkReport == nil || len(d.LinkReport.Suspect) != 17 {
		t.Errorf("full list must be appended: %s", d.Reply)
	}
	// 给模型的工具结果里也是全部 17 个名字（不再只给前 20 条详细记录让它挑）
	tm := toolMsgs(e.bodies[1])
	var res map[string]any
	_ = json.Unmarshal([]byte(fmt.Sprint(tm[len(tm)-1]["content"])), &res)
	if sus, _ := res["suspect"].([]any); len(sus) != 17 || int(res["suspectCount"].(float64)) != 17 {
		t.Errorf("tool result: %v", res)
	}
}

// #2 模型服务 401：普通用户、管理员看到的都是中文说明，不含原始报错；SSE 与 JSON 都一样
func TestR3ProviderErrorNotLeaked(t *testing.T) {
	e := setup(t)
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"authentication_error","message":"Invalid API key"}}`))
	}))
	defer bad.Close()
	cfg := aichat.AIConfig{Provider: "openai", BaseURL: bad.URL + "/v1", APIKey: "sk-should-never-show"}
	ch := aichat.NewHandlers(aichat.Deps{DB: func() *gorm.DB { return e.db }, Who: func(c *gin.Context) aichat.Identity {
		return aichat.Identity{UserID: 1, Role: 2, Username: "qa-user", IP: "5.5.5.5"}
	}, Config: func(int) (aichat.AIConfig, aichat.AIConfig) { return cfg, cfg }})
	r := gin.New()
	r.POST("/chat", ch.Chat)
	for _, accept := range []string{"application/json", "text/event-stream"} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/chat", strings.NewReader(`{"message":"你好呀"}`))
		req.Header.Set("Accept", accept)
		r.ServeHTTP(w, req)
		body := w.Body.String()
		for _, leak := range []string{"Invalid API key", "authentication_error", "401", "sk-should-never-show"} {
			if strings.Contains(body, leak) {
				t.Errorf("%s: leaks %q: %s", accept, leak, body)
			}
		}
		if !strings.Contains(body, "模型配置有误") || !strings.Contains(body, "联系管理员") {
			t.Errorf("%s: want friendly message: %s", accept, body)
		}
	}
}

// #2 普通用户 / 访客 一律用管理员的 AI 配置
func TestR3PanelConfigForEveryone(t *testing.T) {
	e := setup(t)
	admin := models.User{Username: "admin", Role: 1}
	admin.ID = 1
	qa := models.User{Username: "qa-user", Role: 2}
	qa.ID = 2
	e.db.Create(&admin)
	e.db.Create(&qa)
	var asked []int
	good := e.chatCfg(t)
	who := aichat.Identity{UserID: 2, Role: 2, Username: "qa-user", IP: "6.6.6.6"}
	ch := aichat.NewHandlers(aichat.Deps{DB: func() *gorm.DB { return e.db }, Who: func(c *gin.Context) aichat.Identity { return who },
		Config: func(uid int) (aichat.AIConfig, aichat.AIConfig) {
			asked = append(asked, uid)
			if uid != 1 {
				return aichat.AIConfig{Provider: "openai", BaseURL: "http://127.0.0.1:1/v1", APIKey: "wrong"}, aichat.AIConfig{}
			}
			return good, good
		}})
	r := gin.New()
	r.POST("/chat", ch.Chat)
	for _, guest := range []bool{false, true} {
		who.Guest = guest
		e.script = []step{{text: "你好，我在。"}}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("POST", "/chat", strings.NewReader(`{"message":"你好"}`)))
		if !strings.Contains(w.Body.String(), "你好，我在。") {
			t.Errorf("guest=%v: chat must use the admin's config: %s", guest, w.Body.String())
		}
	}
	for _, uid := range asked {
		if uid != 1 {
			t.Errorf("config read for user %d; must always be the admin (1): %v", uid, asked)
		}
	}
}

// chatCfg setup 里假模型的配置
func (e *env) chatCfg(t *testing.T) aichat.AIConfig {
	t.Helper()
	return e.cfg
}

// #3 心跳：首个心跳在配置的间隔内到达（这里设 3 秒，模型 4 秒才出字）
func TestR3HeartbeatEarly(t *testing.T) {
	t.Setenv("XPANEL_SSE_HEARTBEAT", "3s")
	e := setup(t)
	e.script = []step{{sleep: 4 * time.Second, text: "慢慢来"}}
	start := time.Now()
	w, _ := e.do("POST", "/panel/ai/chat", map[string]any{"message": "你好"}, map[string]string{"Accept": "text/event-stream"})
	body := w.Body.String()
	if !strings.Contains(body, `"heartbeat":true`) {
		t.Errorf("heartbeat missing after %v: %s", time.Since(start), body)
	}
	if !strings.Contains(body, "event: done") {
		t.Errorf("turn must finish: %s", body)
	}
}

func (e *env) proposal(t *testing.T, msg string, changes []any) string {
	t.Helper()
	d, a := e.chat(msg, step{tool: "propose_changes", args: map[string]any{"summary": msg, "changes": changes}}, step{text: "好的。"})
	if d.Proposal == nil {
		t.Fatalf("no card: %s", a.Raw)
	}
	return d.Proposal.ID
}

func (e *env) cardStatus(t *testing.T, pid string) (string, bool) {
	t.Helper()
	var sid string
	e.db.Model(&models.AiProposal{}).Where("id = ?", pid).Pluck("session_id", &sid)
	_, a := e.do("GET", "/panel/ai/session/"+sid, nil, nil)
	var s struct {
		Messages []struct {
			Meta map[string]any `json:"meta"`
		} `json:"messages"`
	}
	_ = json.Unmarshal(a.Data, &s)
	for _, m := range s.Messages {
		if m.Meta["proposalId"] == pid {
			retry, _ := m.Meta["proposalRetry"].(bool)
			return fmt.Sprint(m.Meta["proposalStatus"]), retry
		}
	}
	t.Fatalf("card not in session: %s", a.Raw)
	return "", false
}

func (e *env) age(pid string) {
	e.db.Model(&models.AiProposal{}).Where("id = ?", pid).Update("updated_at", time.Now().UnixMilli()-int64(aichat.ReclaimAfterMs)-1000)
}

// #4 D-3：确认删除后前端没回报结果（刷新/回调失败）。卡永远不回到 pending；服务端按数据库核对记 done；
// 20 秒后重新确认会重新校验，已删的站被拒。
func TestR3ConfirmNeverRevertsToPending(t *testing.T) {
	e := setup(t)
	// 1) 删除已执行、/result 没到 → 会话里直接是 done，回收站有记录
	pid := e.proposal(t, "删除 Pixlr", []any{map[string]any{"op": "delete", "item_id": 7}})
	if _, a := e.do("POST", "/panel/ai/proposal/"+pid+"/claim", map[string]any{}, nil); a.Code != 0 {
		t.Fatal(a.Raw)
	}
	e.db.Where("id = 7 AND user_id = 1").Delete(&models.ItemIcon{}) // 前端执行了 itemIcon/deletes（软删）
	if st, _ := e.cardStatus(t, pid); st != "done" {
		t.Errorf("executed delete without /result must reconcile to done, got %s", st)
	}
	var n int64
	e.db.Model(&models.SmartTrash{}).Where("user_id = 1 AND item_id = 7").Count(&n)
	if n != 1 {
		t.Errorf("reconciled delete must be recorded in trash")
	}
	// 迟到的取消不能把 done 改掉
	e.do("POST", "/panel/ai/proposal/"+pid+"/result", map[string]any{"cancelled": true}, nil)
	if st, _ := e.cardStatus(t, pid); st != "done" {
		t.Errorf("late cancel must not override done, got %s", st)
	}
	if _, a := e.do("POST", "/panel/ai/proposal/"+pid+"/claim", map[string]any{}, nil); a.Code == 0 || !strings.Contains(a.Msg, "已执行完成") {
		t.Errorf("claim on done card must be refused: %s", a.Raw)
	}

	// 2) 删除两个站：确认后只删掉了一个（刷新打断），卡显示执行中（不是 pending）；20 秒后可重新确认，已删的被拒
	pid2 := e.proposal(t, "删除 Netflix 和抖音", []any{map[string]any{"op": "delete", "item_id": 3}, map[string]any{"op": "delete", "item_id": 4}})
	if _, a := e.do("POST", "/panel/ai/proposal/"+pid2+"/claim", map[string]any{}, nil); a.Code != 0 {
		t.Fatal(a.Raw)
	}
	e.db.Where("id = 3 AND user_id = 1").Delete(&models.ItemIcon{})
	if st, retry := e.cardStatus(t, pid2); st != "executing" || retry {
		t.Errorf("within 20s: want executing/no-retry, got %s/%v", st, retry)
	}
	if _, a := e.do("POST", "/panel/ai/proposal/"+pid2+"/claim", map[string]any{}, nil); a.Code == 0 {
		t.Errorf("reclaim within 20s must be refused")
	}
	e.age(pid2)
	if st, retry := e.cardStatus(t, pid2); st != "executing" || !retry {
		t.Errorf("after 20s: want executing + retry, got %s/%v", st, retry)
	}
	_, a := e.do("POST", "/panel/ai/proposal/"+pid2+"/claim", map[string]any{}, nil)
	var cr aichat.ClaimResult
	_ = json.Unmarshal(a.Data, &cr)
	if a.Code != 0 || len(cr.Changes) != 1 || cr.Changes[0].ItemID != 4 || len(cr.Rejected) != 1 || !strings.Contains(cr.Rejected[0].Reason, "已经删除过了") {
		t.Errorf("reclaim must re-validate (Netflix already deleted → rejected, 抖音 still allowed): %s", a.Raw)
	}
	e.db.Where("id = 4 AND user_id = 1").Delete(&models.ItemIcon{})
	e.do("POST", "/panel/ai/proposal/"+pid2+"/result", map[string]any{"results": []any{map[string]any{"index": 1, "ok": true}}}, nil)
	if st, _ := e.cardStatus(t, pid2); st != "done" {
		t.Errorf("want done, got %s", st)
	}

	// 3) 全部已生效后才重新确认（20 秒后）：服务端直接收尾 done，不再出可执行条目
	pid3 := e.proposal(t, "删除今日头条", []any{map[string]any{"op": "delete", "item_id": 5}})
	e.do("POST", "/panel/ai/proposal/"+pid3+"/claim", map[string]any{}, nil)
	e.db.Where("id = 5 AND user_id = 1").Delete(&models.ItemIcon{})
	e.age(pid3)
	if _, a := e.do("POST", "/panel/ai/proposal/"+pid3+"/claim", map[string]any{}, nil); a.Code == 0 || !strings.Contains(a.Msg, "已执行完成") {
		t.Errorf("reclaim of an already-applied card must be refused as done: %s", a.Raw)
	}

	// 4) 前端报“删除成功”但站其实还在（没撤销）→ 以数据库为准记失败
	pid4 := e.proposal(t, "删除 HBO Max", []any{map[string]any{"op": "delete", "item_id": 6}})
	e.do("POST", "/panel/ai/proposal/"+pid4+"/claim", map[string]any{}, nil)
	e.do("POST", "/panel/ai/proposal/"+pid4+"/result", map[string]any{"results": []any{map[string]any{"index": 0, "ok": true}}}, nil)
	if st, _ := e.cardStatus(t, pid4); st != "failed" {
		t.Errorf("unverified delete must be failed, got %s", st)
	}

	// 任何时候都不会出现 pending
	var pend int64
	e.db.Model(&models.AiProposal{}).Where("id IN ? AND status = ?", []string{pid, pid2, pid3, pid4}, "pending").Count(&pend)
	if pend != 0 {
		t.Errorf("a confirmed card returned to pending")
	}
}

// #5 模型回答里同一个站写了两行：只留一行
func TestR3DuplicateLinkRow(t *testing.T) {
	e := setup(t)
	d, a := e.chat("推荐个修图的", step{text: "可以用：\n- [Pixlr](https://pixlr.com) 在线修图\n- [Pixlr](https://pixlr.com/) 在线修图\n- [Muse](https://muse.example.com) 设计"})
	if a.Code != 0 {
		t.Fatal(a.Raw)
	}
	if strings.Count(d.Reply, "[Pixlr]") != 1 || !strings.Contains(d.Reply, "[Muse]") {
		t.Errorf("duplicate link row: %s", d.Reply)
	}
}
