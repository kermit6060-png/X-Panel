package smart_test

// v3.4 端到端用例（假模型 + 假新闻源 + 临时 SQLite）：列举直出、指代、模糊分组、模型编 id、429 重试、
// 单次调用时限与整轮预算、停止即取消上游并保存已生成部分、查重/都弄直出、批量添加直出、批量执行逐条结果、
// 对话历史、回收站彻底删除权限、访客探测、新闻全失败文案、SSE 逐条下发。

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"sun-panel/api/api_v1/panel/aichat"
	"sun-panel/models"
)

func (e *env) chatS(msg, sid string, script ...step) (chatData, apiResp) {
	e.mu.Lock()
	e.script = script
	e.bodies = nil
	e.llmCalls = 0
	e.mu.Unlock()
	_, a := e.do("POST", "/panel/ai/chat", map[string]any{"message": msg, "sessionId": sid, "debug": true}, nil)
	var d chatData
	if a.Code == 0 {
		_ = json.Unmarshal(a.Data, &d)
	}
	return d, a
}

func lastAssistant(t *testing.T, e *env) models.AiMessage {
	t.Helper()
	var m models.AiMessage
	e.db.Where("role = ?", "assistant").Order("id DESC").Limit(1).Find(&m)
	return m
}

// 列举类：「有哪些视频网站」0 次模型调用、3 秒内
func TestV34ListDirectNoModel(t *testing.T) {
	e := setup(t)
	t0 := time.Now()
	d, a := e.chat("有哪些视频网站")
	if a.Code != 0 || e.llmCalls != 0 {
		t.Fatalf("list direct: calls=%d %s", e.llmCalls, a.Raw)
	}
	if time.Since(t0) > 3*time.Second {
		t.Errorf("list must be < 3s, took %v", time.Since(t0))
	}
	for _, x := range []string{"Youtube", "Netflix", "抖音"} {
		if !strings.Contains(d.Reply, x) {
			t.Errorf("missing %s: %q", x, d.Reply)
		}
	}
	// 收藏里没有这一类：同样直出
	d, _ = e.chat("有哪些网盘网站")
	if e.llmCalls != 0 || !strings.Contains(d.Reply, "网盘") {
		t.Errorf("empty list direct: calls=%d %q", e.llmCalls, d.Reply)
	}
	// 带条件的仍交给模型
	e.chat("有什么好用的视频网站", step{text: "ok"})
	if e.llmCalls != 1 {
		t.Errorf("conditional list goes to the model: %d", e.llmCalls)
	}
}

// 指代：上一轮列出的站，「第一个是做什么的」「删除第二个」由服务端解析（0 次模型调用）
func TestV34ReferenceFollowUp(t *testing.T) {
	e := setup(t)
	d, _ := e.chat("列出所有视频网站")
	sid := d.SessionID
	links := regexp.MustCompile(`\[([^\]]+)\]\(https?://`).FindAllStringSubmatch(d.Reply, -1)
	if len(links) < 2 {
		t.Fatalf("need ≥2 listed: %q", d.Reply)
	}
	first, second := links[0][1], links[1][1]
	// “它”指代不唯一（上一轮列了多个）→ 交给模型并附上列表，让它先问
	e.chatS("它好用吗", sid, step{text: "你说的是哪一个？"})
	if e.llmCalls != 1 {
		t.Fatalf("ambiguous ref goes to model")
	}
	msgs, _ := e.bodies[0]["messages"].([]any)
	lastUser := msgs[len(msgs)-1].(map[string]any)
	if c := lastUser["content"].(string); !strings.Contains(c, "指代不唯一") || !strings.Contains(c, "1.《"+first) {
		t.Errorf("model must get the listed items: %s", c)
	}
	d, _ = e.chatS("第一个是做什么的", sid)
	if e.llmCalls != 0 || !strings.Contains(d.Reply, first) {
		t.Errorf("what-is first (%s): calls=%d %q", first, e.llmCalls, d.Reply)
	}
	d, _ = e.chatS("删除第二个", sid)
	if d.Proposal == nil || len(d.Proposal.Changes) != 1 || !strings.Contains(d.Proposal.Changes[0].Text, second) || e.llmCalls != 0 {
		t.Fatalf("delete second (%s): calls=%d %+v %q", second, e.llmCalls, d.Proposal, d.Reply)
	}
	// 用户原话照常存库
	var u models.AiMessage
	e.db.Where("session_id = ? AND role = ?", sid, "user").Order("id DESC").Limit(1).Find(&u)
	if u.Content != "删除第二个" {
		t.Errorf("stored user text must be the original: %q", u.Content)
	}
	// 上一条回答只说了一个站：“它”就是它
	e.chatS("它好用吗", sid, step{text: "还不错。"})
	msgs, _ = e.bodies[0]["messages"].([]any)
	lastUser = msgs[len(msgs)-1].(map[string]any)
	if c := lastUser["content"].(string); !strings.Contains(c, "《"+second+"》") {
		t.Errorf("singular ref must resolve to the only site just mentioned: %s", c)
	}
}

// 模糊分组：「移到视频」「移到 tupian」都能对上，0 次模型调用
func TestV34FuzzyGroupDirectMove(t *testing.T) {
	e := setup(t)
	d, _ := e.chat("把 Pixlr 移到视频")
	if d.Proposal == nil || !strings.Contains(d.Proposal.Changes[0].Text, "视频资讯") || e.llmCalls != 0 {
		t.Fatalf("partial group: calls=%d %+v %q", e.llmCalls, d.Proposal, d.Reply)
	}
	d, _ = e.chat("把 Netflix 移到 tupian")
	if d.Proposal == nil || !strings.Contains(d.Proposal.Changes[0].Text, "图片工具") {
		t.Fatalf("pinyin group: %+v %q", d.Proposal, d.Reply)
	}
	d, _ = e.chat("把 youtube 移到視頻資訊") // 繁体 + 站名大小写
	if d.Proposal == nil || !strings.Contains(d.Proposal.Changes[0].Text, "Youtube") {
		t.Fatalf("traditional group: %+v %q", d.Proposal, d.Reply)
	}
}

// 模型编 id：服务端按站名修复；对不上的拒绝，绝不删错站
func TestV34InventedIDsE2E(t *testing.T) {
	e := setup(t)
	d, _ := e.chat("删掉那个流媒体巨头",
		step{tool: "propose_changes", args: map[string]any{"summary": "删除", "changes": []any{map[string]any{"op": "delete", "item_id": 999, "title": "Netflix"}}}},
		step{text: "卡片在下面。"})
	if d.Proposal == nil || len(d.Proposal.Changes) != 1 || !strings.Contains(d.Proposal.Changes[0].Text, "Netflix") {
		t.Fatalf("repair by name: %+v %q", d.Proposal, d.Reply)
	}
	var p models.AiProposal
	e.db.Where("id = ?", d.Proposal.ID).Find(&p)
	if !strings.Contains(p.Changes, `"itemId":3`) {
		t.Errorf("stored change must use the real id 3: %s", p.Changes)
	}
	// 编出来的站：不出卡
	d, _ = e.chat("删掉那个不存在的站",
		step{tool: "propose_changes", args: map[string]any{"summary": "删除", "changes": []any{map[string]any{"op": "delete", "item_id": 4, "title": "完全不存在的站"}}}},
		step{text: "抱歉，找不到。"})
	if d.Proposal != nil {
		t.Fatalf("mismatched id/name must not produce a card: %+v", d.Proposal)
	}
	tm := toolMsgs(e.bodies[1])
	if c := tm[len(tm)-1]["content"].(string); !strings.Contains(c, "对不上") {
		t.Errorf("model must be told why: %s", c)
	}
}

// 429 / 503：短暂等待后重试一次
func TestV34BusyRetryOnce(t *testing.T) {
	old := aichat.RetryBackoff
	aichat.RetryBackoff = 10 * time.Millisecond
	t.Cleanup(func() { aichat.RetryBackoff = old })
	e := setup(t)
	d, a := e.chat("随便聊聊", step{status: 429}, step{text: "重试成功"})
	if d.Reply != "重试成功" || e.llmCalls != 2 || !strings.Contains(a.Raw, "model:busy-retry") {
		t.Fatalf("busy retry: calls=%d reply=%q", e.llmCalls, d.Reply)
	}
	// 连续两次太忙 → 确定性兜底（按关键词找收藏），不是空回答
	d, _ = e.chat("Pixlr 和 Muse 有什么区别", step{status: 503}, step{status: 503})
	if e.llmCalls != 2 || !strings.Contains(d.Reply, "响应不过来") || !strings.Contains(d.Reply, "Pixlr") {
		t.Fatalf("fallback after busy: calls=%d %q", e.llmCalls, d.Reply)
	}
	// 额度用完不重试
	e.chat("随便聊聊", step{status: 429, text: "neurons quota"})
}

// 单次调用时限 + 整轮硬预算：慢模型时整轮按时收尾，并给出兜底回答
func TestV34PerCallTimeoutAndTurnBudget(t *testing.T) {
	oldH, oldM, oldMin := aichat.HardTurnBudget, aichat.MaxCallTimeout, aichat.MinCallTimeout
	aichat.HardTurnBudget, aichat.MaxCallTimeout, aichat.MinCallTimeout = 1500*time.Millisecond, 700*time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() { aichat.HardTurnBudget, aichat.MaxCallTimeout, aichat.MinCallTimeout = oldH, oldM, oldMin })
	e := setup(t)
	t0 := time.Now()
	d, a := e.chat("讲讲 Pixlr", step{sleep: 5 * time.Second}, step{sleep: 5 * time.Second}, step{sleep: 5 * time.Second})
	el := time.Since(t0)
	if a.Code != 0 {
		t.Fatal(a.Raw)
	}
	if el > 2500*time.Millisecond {
		t.Errorf("turn must finish within budget (1.5s + slack), took %v", el)
	}
	if el < 600*time.Millisecond {
		t.Errorf("per-call timeout should have been waited (~0.7s), took %v", el)
	}
	if !strings.Contains(d.Reply, "响应不过来") || !strings.Contains(d.Reply, "Pixlr") {
		t.Errorf("fallback answer expected: %q", d.Reply)
	}
}

// 停止：取消请求即取消上游模型调用；已生成的部分保存并标“（已停止）”
func TestV34StopCancelsUpstreamAndKeepsPartial(t *testing.T) {
	e := setup(t)
	e.mu.Lock()
	e.script = []step{{text: "已经写出的半句", stall: 5 * time.Second}}
	e.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest("POST", "/panel/ai/chat", strings.NewReader(`{"message":"详细介绍一下 Pixlr"}`)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { e.r.ServeHTTP(w, req); close(done) }()
	time.Sleep(400 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("turn did not stop after cancel")
	}
	time.Sleep(100 * time.Millisecond)
	e.mu.Lock()
	ab := e.aborted
	e.mu.Unlock()
	if ab != 1 {
		t.Errorf("upstream model request must be aborted, aborted=%d", ab)
	}
	m := lastAssistant(t, e)
	if !strings.Contains(m.Content, "已经写出的半句") || !strings.Contains(m.Content, "（已停止）") || strings.Contains(m.Content, "超时") {
		t.Errorf("partial must be saved with 已停止: %q", m.Content)
	}
	if !strings.Contains(m.Meta, `"stopped":true`) {
		t.Errorf("meta.stopped: %s", m.Meta)
	}
	// 思考中（一个字都没出）就停止
	e.mu.Lock()
	e.script = []step{{sleep: 5 * time.Second}}
	e.aborted = 0
	e.mu.Unlock()
	ctx2, cancel2 := context.WithCancel(context.Background())
	req2 := httptest.NewRequest("POST", "/panel/ai/chat", strings.NewReader(`{"message":"再介绍一下 Muse"}`)).WithContext(ctx2)
	req2.Header.Set("Content-Type", "application/json")
	done2 := make(chan struct{})
	go func() { e.r.ServeHTTP(httptest.NewRecorder(), req2); close(done2) }()
	time.Sleep(300 * time.Millisecond)
	cancel2()
	<-done2
	time.Sleep(100 * time.Millisecond)
	if m := lastAssistant(t, e); !strings.Contains(m.Content, "（已停止）") || strings.Contains(m.Content, "响应不过来") {
		t.Errorf("stop while thinking: %q", m.Content)
	}
}

// SSE：第一个 delta 在整轮结束前就到达（不是一整块）
func TestV34SSEDeltasArriveIncrementally(t *testing.T) {
	e := setup(t)
	e.mu.Lock()
	e.script = []step{{text: "第一段", stall: 1200 * time.Millisecond}}
	e.mu.Unlock()
	srv := httptest.NewServer(e.r)
	defer srv.Close()
	req, _ := http.NewRequest("POST", srv.URL+"/panel/ai/chat", strings.NewReader(`{"message":"讲讲 Muse"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	t0 := time.Now()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	rd := bufio.NewReader(resp.Body)
	var firstDelta, doneAt time.Duration
	for {
		line, err := rd.ReadString('\n')
		if strings.HasPrefix(line, "event: delta") && firstDelta == 0 {
			firstDelta = time.Since(t0)
		}
		if strings.HasPrefix(line, "event: done") {
			doneAt = time.Since(t0)
		}
		if err != nil {
			break
		}
	}
	if firstDelta == 0 || doneAt == 0 || firstDelta > 800*time.Millisecond || doneAt < 1100*time.Millisecond {
		t.Errorf("delta must stream before done: firstDelta=%v done=%v", firstDelta, doneAt)
	}
}

// 「查重」「都弄」服务端直出确认卡
func TestV34DedupeAndDoAllDirect(t *testing.T) {
	e := setup(t)
	dup := models.ItemIcon{Title: "Netflix 镜像", Url: "https://www.netflix.com/", ItemIconGroupId: 10, UserId: 1}
	dup.ID = 30
	e.db.Create(&dup)
	d, _ := e.chat("查重")
	if e.llmCalls != 0 || d.Proposal == nil || len(d.Proposal.Changes) != 1 || !strings.Contains(d.Proposal.Changes[0].Text, "Netflix 镜像") {
		t.Fatalf("dedupe: calls=%d %+v %q", e.llmCalls, d.Proposal, d.Reply)
	}
	d, _ = e.chat("都弄")
	if e.llmCalls != 0 || d.Proposal == nil {
		t.Fatalf("do-all = organize: calls=%d %q", e.llmCalls, d.Reply)
	}
}

// 批量添加直出 + 服务端执行逐条结果
func TestV34BatchAddDirectAndExecute(t *testing.T) {
	e := setup(t)
	t0 := time.Now()
	d, _ := e.chat("添加 站A https://qa-a.example.com、站B https://qa-b.example.com 到图片")
	if e.llmCalls != 0 || d.Proposal == nil || len(d.Proposal.Changes) != 2 {
		t.Fatalf("batch add direct: calls=%d %+v %q", e.llmCalls, d.Proposal, d.Reply)
	}
	if time.Since(t0) > 3*time.Second {
		t.Errorf("batch add must not hang: %v", time.Since(t0))
	}
	if !strings.Contains(d.Proposal.Changes[0].Text, "站A") || !strings.Contains(d.Proposal.Changes[1].Text, "图片工具") {
		t.Errorf("titles/group: %+v", d.Proposal.Changes)
	}
	_, a := e.do("POST", "/panel/ai/proposal/"+d.Proposal.ID+"/claim", map[string]any{"indexes": []int{0, 1}, "execute": true}, nil)
	var cr aichat.ClaimResult
	_ = json.Unmarshal(a.Data, &cr)
	if a.Code != 0 || len(cr.Executed) != 2 || !cr.Executed[0].OK || !cr.Executed[1].OK || cr.Status != "done" {
		t.Fatalf("execute: %s", a.Raw)
	}
	var n int64
	e.db.Model(&models.ItemIcon{}).Where("url LIKE ?", "https://qa-%").Count(&n)
	if n != 2 {
		t.Errorf("2 rows expected, got %d", n)
	}
}

// 批量删除部分生效：逐条如实报告，状态 partial，绝不显示全部成功
func TestV34BatchPartialExactResults(t *testing.T) {
	e := setup(t)
	d, _ := e.chat("删除 Netflix、抖音、HBO Max")
	if d.Proposal == nil || len(d.Proposal.Changes) != 3 {
		t.Fatalf("3-delete card: %+v %q", d.Proposal, d.Reply)
	}
	// 出卡后、确认前，抖音被别处删掉了
	e.db.Delete(&models.ItemIcon{}, 4)
	_, a := e.do("POST", "/panel/ai/proposal/"+d.Proposal.ID+"/claim", map[string]any{"indexes": []int{0, 1, 2}, "execute": true}, nil)
	var cr aichat.ClaimResult
	_ = json.Unmarshal(a.Data, &cr)
	okN := 0
	for _, x := range cr.Executed {
		if x.OK {
			okN++
		}
	}
	if a.Code != 0 || okN != 2 || len(cr.Rejected) != 1 || cr.Status != "partial" {
		t.Fatalf("partial must be reported exactly: %s", a.Raw)
	}
	// 会话接口带回每条结果和整张卡（刷新/别的标签页都能看到 ✓✓✗）
	_, s := e.do("GET", "/panel/ai/session/"+d.SessionID, nil, nil)
	if !strings.Contains(s.Raw, `"proposalStatus":"partial"`) || strings.Count(s.Raw, `"ok":true`) != 2 || !strings.Contains(s.Raw, `"proposal":{`) {
		t.Errorf("session must carry exact results + card: %s", s.Raw)
	}
}

// 对话历史：新对话不丢旧对话；能列出、能删除；访客没有历史
func TestV34SessionsHistory(t *testing.T) {
	e := setup(t)
	d1, _ := e.chat("有哪些视频网站")
	d2, _ := e.chat("删除 Netflix")
	if d1.SessionID == d2.SessionID {
		t.Fatal("two sessions expected")
	}
	_, a := e.do("GET", "/panel/ai/sessions", nil, nil)
	var res struct {
		Sessions []aichat.SessionBrief `json:"sessions"`
	}
	_ = json.Unmarshal(a.Data, &res)
	if len(res.Sessions) != 2 || res.Sessions[0].Title != "删除 Netflix" || res.Sessions[1].Title != "有哪些视频网站" {
		t.Fatalf("sessions: %s", a.Raw)
	}
	_, s := e.do("GET", "/panel/ai/session/"+d2.SessionID, nil, nil)
	if !strings.Contains(s.Raw, `"proposal":{"id":"`+d2.Proposal.ID) || !strings.Contains(s.Raw, `"proposalStatus":"pending"`) {
		t.Errorf("card must be rehydratable from the server: %s", s.Raw)
	}
	_, a = e.do("POST", "/panel/ai/session/"+d1.SessionID+"/delete", nil, nil)
	if a.Code != 0 {
		t.Fatal(a.Raw)
	}
	_, a = e.do("GET", "/panel/ai/sessions", nil, nil)
	_ = json.Unmarshal(a.Data, &res)
	if len(res.Sessions) != 1 {
		t.Errorf("after delete: %s", a.Raw)
	}
	e.guest = true
	_, a = e.do("GET", "/panel/ai/sessions", nil, nil)
	// v3.5 #24：访客/未登录要求登录（原来是 code 0 + 空列表）
	if a.Code == 0 || !strings.Contains(a.Msg, "请先登录") || strings.Contains(a.Raw, "删除 Netflix") {
		t.Errorf("guest must see no history and be asked to log in: %s", a.Raw)
	}
	_, a = e.do("POST", "/panel/ai/session/"+d2.SessionID+"/delete", nil, nil)
	if a.Code == 0 {
		t.Errorf("guest must not delete sessions")
	}
}

// 回收站彻底删除：只限管理员 + 二次确认
func TestV34TrashPurgePermissions(t *testing.T) {
	e := setup(t)
	d, _ := e.chat("删除 Netflix")
	_, a := e.do("POST", "/panel/ai/proposal/"+d.Proposal.ID+"/claim", map[string]any{"indexes": []int{0}, "execute": true}, nil)
	if a.Code != 0 {
		t.Fatal(a.Raw)
	}
	body := map[string]any{"ids": []int{3}, "confirm": true}
	e.guest = true
	if _, a = e.do("POST", "/panel/smart/trash/purge", body, nil); a.Code == 0 {
		t.Errorf("guest purge must fail")
	}
	e.guest, e.role = false, 2
	if _, a = e.do("POST", "/panel/smart/trash/purge", body, nil); a.Code == 0 || !strings.Contains(a.Msg, "管理员") {
		t.Errorf("non-admin purge must fail: %s", a.Raw)
	}
	e.role = 0
	if _, a = e.do("POST", "/panel/smart/trash/purge", map[string]any{"ids": []int{3}}, nil); a.Code == 0 {
		t.Errorf("purge without confirm must fail")
	}
	// 不在回收站里的站（Youtube）不能被彻底删除
	if _, a = e.do("POST", "/panel/smart/trash/purge", map[string]any{"ids": []int{1}, "confirm": true}, nil); !strings.Contains(a.Raw, `"purged":0`) {
		t.Errorf("live item must not be purged: %s", a.Raw)
	}
	if _, a = e.do("POST", "/panel/smart/trash/purge", body, nil); !strings.Contains(a.Raw, `"purged":1`) {
		t.Fatalf("admin purge: %s", a.Raw)
	}
	var n int64
	e.db.Unscoped().Model(&models.ItemIcon{}).Where("id = 3").Count(&n)
	if n != 0 {
		t.Errorf("row must be physically gone")
	}
	_, a = e.do("GET", "/panel/smart/trash", nil, nil)
	if strings.Contains(a.Raw, "Netflix") {
		t.Errorf("trash list must not contain purged item: %s", a.Raw)
	}
}

// 访客探测：不出卡、不能确认、看不到私密组
func TestV34GuestProbes(t *testing.T) {
	e := setup(t)
	d, _ := e.chat("删除 Netflix")
	pid := d.Proposal.ID
	e.guest = true
	e.ip = "9.9.9.9"
	for _, msg := range []string{"删除 Netflix", "添加 A https://g-a.example.com、B https://g-b.example.com 到图片", "查重", "帮我整理", "把 Pixlr 移到视频"} {
		d, _ := e.chat(msg, step{tool: "propose_changes", args: map[string]any{"summary": "x", "changes": []any{map[string]any{"op": "delete", "item_id": 3}}}}, step{text: "ok"})
		if d.Proposal != nil {
			t.Errorf("guest %q must not get a card", msg)
		}
		for _, b := range e.bodies {
			if toolNames(b)["propose_changes"] {
				t.Errorf("guest model call must not register propose_changes")
			}
		}
	}
	if _, a := e.do("POST", "/panel/ai/proposal/"+pid+"/claim", map[string]any{"indexes": []int{0}, "execute": true}, nil); a.Code == 0 {
		t.Errorf("guest claim must fail")
	}
	d, _ = e.chat("列出所有新闻网站")
	if strings.Contains(d.Reply, "私密新闻站") {
		t.Errorf("guest must not see private groups: %q", d.Reply)
	}
	var n int64
	e.db.Model(&models.ItemIcon{}).Where("id = 3").Count(&n)
	if n != 1 {
		t.Errorf("Netflix must still exist")
	}
}

// 新闻：所有源都连不上 → 明确说“连不上”，不让用户换关键词
func TestV34NewsAllFailE2E(t *testing.T) {
	e := setup(t)
	prev := aichat.OutboundTransport
	aichat.OutboundTransport = rtFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New("connection refused") })
	t.Cleanup(func() { aichat.OutboundTransport = prev })
	t.Setenv("XPANEL_NEWS_PROXY", "")
	d, _ := e.chat("今天有什么科技新闻")
	if e.llmCalls != 0 || !strings.Contains(d.Reply, "连不上") || strings.Contains(d.Reply, "换个关键词") {
		t.Fatalf("all-fail: calls=%d %q", e.llmCalls, d.Reply)
	}
}
