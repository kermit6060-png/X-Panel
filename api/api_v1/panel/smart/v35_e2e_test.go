package smart_test

// v3.5 端到端用例（假模型 + 假新闻源 + 临时 SQLite）：
// 错别字（视屏）、拼音（shipin）、纠正（不对/不是X是Y/我是说）、多意图拆分、「刚才那个删掉」、只说站名不出写卡、
// 「继续」重跑、整轮预算 + SSE 看门狗、会话接口登录门槛、单站添加/网址已收藏先问、补描述、健康报告直出、
// 模糊说法（太乱了/删掉没用的/有啥好玩的）、回到刚才某个类别、确认后后台补标题。

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"sun-panel/api/api_v1/panel/aichat"
	"sun-panel/models"
)

func addItem(t *testing.T, e *env, id uint, title, url, desc string, gid int) {
	t.Helper()
	m := models.ItemIcon{Title: title, Url: url, Description: desc, ItemIconGroupId: gid, UserId: 1, Sort: int(id)}
	m.ID = id
	if err := e.db.Create(&m).Error; err != nil {
		t.Fatal(err)
	}
}

func lastUserContent(e *env, call int) string {
	msgs, _ := e.bodies[call]["messages"].([]any)
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i].(map[string]any)
		if m["role"] == "user" {
			return fmt.Sprint(m["content"])
		}
	}
	return ""
}

// #10 错别字「视屏」→ 视频：服务端直出，0 次模型调用
func TestV35TypoShiping(t *testing.T) {
	e := setup(t)
	d, a := e.chat("有哪些视屏网站")
	if a.Code != 0 || e.llmCalls != 0 {
		t.Fatalf("typo list must be direct: calls=%d %s", e.llmCalls, a.Raw)
	}
	for _, x := range []string{"Youtube", "Netflix", "抖音"} {
		if !strings.Contains(d.Reply, x) {
			t.Errorf("typo 视屏 must list %s: %q", x, d.Reply)
		}
	}
	d, _ = e.chat("列出所有资迅类网站")
	if e.llmCalls != 0 || !strings.Contains(d.Reply, "今日头条") {
		t.Errorf("资迅 → 资讯: calls=%d %q", e.llmCalls, d.Reply)
	}
}

// #11 拼音：「shipin 分组有哪些网站」→ 视频资讯分组；「有哪些 shipin 网站」→ 视频类
func TestV35PinyinShipin(t *testing.T) {
	e := setup(t)
	d, _ := e.chat("shipin 分组有哪些网站")
	if e.llmCalls != 0 || !strings.Contains(d.Reply, "「视频资讯」分组") || !strings.Contains(d.Reply, "Netflix") || !strings.Contains(d.Reply, "今日头条") {
		t.Errorf("pinyin group list: calls=%d %q", e.llmCalls, d.Reply)
	}
	d, _ = e.chat("視頻资讯分组里有什么网站")
	if e.llmCalls != 0 || !strings.Contains(d.Reply, "「视频资讯」分组") {
		t.Errorf("traditional group list: %q", d.Reply)
	}
	d, _ = e.chat("有哪些shipin网站")
	if e.llmCalls != 0 || !strings.Contains(d.Reply, "Youtube") {
		t.Errorf("pinyin topic list: calls=%d %q", e.llmCalls, d.Reply)
	}
}

// #13 纠正：不对/我是说/不是X是Y → 用新说法重跑、排除旧类别；「不对」单独出现是问，不是停
func TestV35Correction(t *testing.T) {
	e := setup(t)
	addItem(t, e, 50, "Spotify", "https://open.spotify.com", "音乐流媒体", 10)
	addItem(t, e, 51, "网易云音乐", "https://music.163.com", "听歌", 11)
	d, _ := e.chat("有哪些视频网站")
	sid := d.SessionID
	d, _ = e.chatS("不对，我是说音乐网站", sid)
	if e.llmCalls != 0 || !strings.Contains(d.Reply, "Spotify") || !strings.Contains(d.Reply, "网易云音乐") || strings.Contains(d.Reply, "Netflix") {
		t.Errorf("correction must re-run with 音乐: calls=%d %q", e.llmCalls, d.Reply)
	}
	if strings.Contains(d.Reply, "先停在这里") {
		t.Errorf("correction is not stop: %q", d.Reply)
	}
	d, _ = e.chat("我说的不是视频网站，是音乐网站，列一下")
	if e.llmCalls != 0 || !strings.Contains(d.Reply, "Spotify") || strings.Contains(d.Reply, "我说") || strings.Contains(d.Reply, "Youtube") {
		t.Errorf("不是X是Y must list Y only and strip filler: %q", d.Reply)
	}
	d, _ = e.chatS("不对", sid)
	if e.llmCalls != 0 || strings.Contains(d.Reply, "先停在这里") || !strings.Contains(d.Reply, "哪里不对") {
		t.Errorf("bare 不对 must ask: %q", d.Reply)
	}
	d, _ = e.chatS("算了", sid)
	if !strings.Contains(d.Reply, "先停在这里") {
		t.Errorf("算了 alone is stop: %q", d.Reply)
	}
}

// #14 多意图连写：视频列表 + 新闻服务端直答，photopea 交给模型；模型超时时对剩下部分也给确定性兜底
func TestV35MultiIntent(t *testing.T) {
	e := setup(t)
	d, a := e.chat("我想看视频顺便查下新闻再告诉我photopea是啥", step{text: "Photopea 是一个在线修图工具。"})
	if a.Code != 0 {
		t.Fatal(a.Raw)
	}
	if !strings.Contains(d.Reply, "Youtube") || !strings.Contains(d.Reply, "苹果发布新芯片") || !strings.Contains(d.Reply, "在线修图工具") {
		t.Errorf("all three parts expected: %q", d.Reply)
	}
	if e.llmCalls != 1 {
		t.Fatalf("only the photopea part goes to the model: calls=%d", e.llmCalls)
	}
	if c := lastUserContent(e, 0); !strings.Contains(c, "photopea") || strings.Contains(c, "查下新闻") {
		t.Errorf("model must only get the remaining part: %s", c)
	}
	// 模型挂了：已答部分保留，photopea 用词表兜底（修图类，不在收藏里）
	old := aichat.MaxCallTimeout
	aichat.MaxCallTimeout = 300 * time.Millisecond
	oldMin := aichat.MinCallTimeout
	aichat.MinCallTimeout = 100 * time.Millisecond
	t.Cleanup(func() { aichat.MaxCallTimeout, aichat.MinCallTimeout = old, oldMin })
	d, _ = e.chat("我想看视频顺便告诉我photopea是啥", step{sleep: 2 * time.Second}, step{sleep: 2 * time.Second}, step{sleep: 2 * time.Second})
	if !strings.Contains(d.Reply, "Youtube") || !strings.Contains(d.Reply, "photopea.com") || !strings.Contains(d.Reply, "修图") {
		t.Errorf("partial answer + fallback expected: %q", d.Reply)
	}
	// 「视频网站还有哪些」不是两件事
	if p := aichat.SplitIntents("视频网站还有哪些"); p != nil {
		t.Errorf("must not split: %v", p)
	}
}

// #16 「刚才那个删掉」：服务端指代 → 直接出删除卡；指代不唯一 → 列候选，不出卡、不调模型
func TestV35RefDeleteJustNow(t *testing.T) {
	e := setup(t)
	d, _ := e.chat("Pixlr 是做什么的")
	sid := d.SessionID
	if e.llmCalls != 0 || !strings.Contains(d.Reply, "在线图片编辑") {
		t.Fatalf("what-is from stored description: calls=%d %q", e.llmCalls, d.Reply)
	}
	d, _ = e.chatS("刚才那个删掉", sid)
	if e.llmCalls != 0 || d.Proposal == nil || len(d.Proposal.Changes) != 1 || d.Proposal.Changes[0].Op != "delete" || !strings.Contains(d.Proposal.Changes[0].Text, "Pixlr") {
		t.Fatalf("delete card for Pixlr expected: calls=%d %+v %q", e.llmCalls, d.Proposal, d.Reply)
	}
	// 上一轮列了好几个：问是哪一个
	d, _ = e.chat("有哪些视频网站")
	sid = d.SessionID
	d, _ = e.chatS("刚才那个删掉", sid)
	if e.llmCalls != 0 || d.Proposal != nil || !strings.Contains(d.Reply, "哪一个") || !strings.Contains(d.Reply, "1. 《") {
		t.Errorf("ambiguous ref must ask: calls=%d %q", e.llmCalls, d.Reply)
	}
	var n int64
	e.db.Model(&models.ItemIcon{}).Where("id = 7").Count(&n)
	if n != 1 {
		t.Errorf("nothing is deleted before confirm")
	}
}

// #12 只说站名：回答在哪/是什么，绝不出写卡；问问题时模型拿不到 propose_changes
func TestV35BareNameNoWriteCard(t *testing.T) {
	e := setup(t)
	addItem(t, e, 60, "哔哩哔哩", "https://www.bilibili.com", "", 10)
	d, _ := e.chat("哔哩哔哩")
	if e.llmCalls != 0 || d.Proposal != nil || !strings.Contains(d.Reply, "谷歌") {
		t.Errorf("bare name → where it is, no card: calls=%d %+v %q", e.llmCalls, d.Proposal, d.Reply)
	}
	d, _ = e.chat("b站")
	if d.Proposal != nil || !strings.Contains(d.Reply, "哔哩哔哩") {
		t.Errorf("alias bare name: %q", d.Reply)
	}
	d, _ = e.chat("Youtube 适合看什么",
		step{tool: "propose_changes", args: map[string]any{"summary": "移动", "changes": []any{map[string]any{"op": "move", "item_id": 1, "group_id": 11, "group_name": "视频资讯"}}}},
		step{text: "适合看各种视频。"})
	if d.Proposal != nil {
		t.Fatalf("no write intent → no card: %+v", d.Proposal)
	}
	if toolNames(e.bodies[0])["propose_changes"] {
		t.Errorf("propose_changes must not be offered without write intent")
	}
	// 明确的写意图照常可以出卡
	d, _ = e.chat("Youtube 放错组了，挪去视频资讯",
		step{tool: "propose_changes", args: map[string]any{"summary": "移动", "changes": []any{map[string]any{"op": "move", "item_id": 1, "group_id": 11, "group_name": "视频资讯"}}}},
		step{text: "卡片在下面。"})
	if d.Proposal == nil {
		t.Errorf("explicit write intent still works: %q", d.Reply)
	}
}

// #15 「继续」：上一轮没答完 → 用上一轮的问题重跑；没有没答完的 → 直接说，不调模型
func TestV35ContinueResume(t *testing.T) {
	e := setup(t)
	d, _ := e.chat("讲讲 Pixlr 的历史", step{status: 503}, step{status: 503})
	sid := d.SessionID
	if !strings.Contains(d.Reply, "响应不过来") {
		t.Fatalf("first turn falls back: %q", d.Reply)
	}
	d, _ = e.chatS("继续", sid, step{text: "Pixlr 2008 年上线。"})
	if e.llmCalls != 1 || !strings.Contains(lastUserContent(e, 0), "讲讲 Pixlr 的历史") || !strings.Contains(d.Reply, "2008") {
		t.Errorf("继续 must re-run the pending question: calls=%d %q", e.llmCalls, d.Reply)
	}
	d, _ = e.chatS("继续", sid)
	if e.llmCalls != 0 || !strings.Contains(d.Reply, "已经答完") {
		t.Errorf("nothing pending: calls=%d %q", e.llmCalls, d.Reply)
	}
}

// #2 整轮预算：模型慢 + 重试也不超过预算；SSE 看门狗保证 done 一定到达
func TestV35BudgetAndWatchdog(t *testing.T) {
	oldH, oldM, oldMin, oldW := aichat.HardTurnBudget, aichat.MaxCallTimeout, aichat.MinCallTimeout, aichat.WatchdogSlack
	aichat.HardTurnBudget, aichat.MaxCallTimeout, aichat.MinCallTimeout, aichat.WatchdogSlack = 1200*time.Millisecond, 2*time.Second, 2*time.Second, 400*time.Millisecond
	t.Cleanup(func() {
		aichat.HardTurnBudget, aichat.MaxCallTimeout, aichat.MinCallTimeout, aichat.WatchdogSlack = oldH, oldM, oldMin, oldW
	})
	e := setup(t)
	// 单次调用时限（2 秒）比整轮预算（1.2 秒）还长：整轮预算必须先生效
	t0 := time.Now()
	d, _ := e.chat("讲讲 Muse 的设计理念", step{sleep: 5 * time.Second}, step{sleep: 5 * time.Second})
	if el := time.Since(t0); el > 2*time.Second {
		t.Errorf("turn budget must cap the whole turn: %v", el)
	}
	if !strings.Contains(d.Reply, "响应不过来") {
		t.Errorf("fallback expected: %q", d.Reply)
	}
	// 某个环节不响应 ctx（这里是不理会取消的新闻源）：看门狗到点发 done
	var blocked int32
	prev := aichat.OutboundTransport
	aichat.OutboundTransport = rtFunc(func(r *http.Request) (*http.Response, error) {
		if r.Context().Err() != nil {
			return nil, errors.New("cancelled")
		}
		if atomic.AddInt32(&blocked, 1) == 1 {
			time.Sleep(2500 * time.Millisecond) // 故意不理会 ctx
			return nil, errors.New("slow")
		}
		return prev.RoundTrip(r)
	})
	t.Cleanup(func() { aichat.OutboundTransport = prev })
	srv := httptest.NewServer(e.r)
	defer srv.Close()
	req, _ := http.NewRequest("POST", srv.URL+"/panel/ai/chat", strings.NewReader(`{"message":"今天有什么新闻"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	t0 = time.Now()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	rd := bufio.NewReader(resp.Body)
	var doneAt time.Duration
	var doneData string
	sawDone := false
	for {
		line, err := rd.ReadString('\n')
		if strings.HasPrefix(line, "event: done") {
			doneAt = time.Since(t0)
			sawDone = true
		} else if sawDone && strings.HasPrefix(line, "data: ") && doneData == "" {
			doneData = line
		}
		if err != nil {
			break
		}
	}
	resp.Body.Close()
	if doneAt == 0 || doneAt > 2200*time.Millisecond {
		t.Errorf("watchdog must end the stream with done: %v", doneAt)
	}
	if !strings.Contains(doneData, "太久") {
		t.Errorf("watchdog reply: %s", doneData)
	}
	time.Sleep(2700 * time.Millisecond) // 等被卡住的那一轮自己结束，再清理临时库
}

// #3 SSE 保活：注释行 + progress 心跳
func TestV35SSEKeepaliveComment(t *testing.T) {
	t.Setenv("XPANEL_SSE_HEARTBEAT", "3s")
	e := setup(t)
	e.mu.Lock()
	e.script = []step{{sleep: 3500 * time.Millisecond, text: "好"}}
	e.mu.Unlock()
	w, _ := e.do("POST", "/panel/ai/chat", map[string]any{"message": "讲讲 Muse"}, map[string]string{"Accept": "text/event-stream"})
	body := w.Body.String()
	if !strings.Contains(body, ": keepalive") || !strings.Contains(body, `"heartbeat":true`) || !strings.Contains(body, "event: done") {
		t.Errorf("keepalive comment + heartbeat + done expected: %s", body)
	}
}

// #24/#25 会话接口：访客/未登录一律「请先登录」，且先判登录再查会话
func TestV35SessionsAuthGate(t *testing.T) {
	e := setup(t)
	d, _ := e.chat("有哪些视频网站")
	e.guest = true
	for _, p := range []string{"/panel/ai/sessions", "/panel/ai/session/" + d.SessionID, "/panel/ai/session/s_doesnotexist1"} {
		_, a := e.do("GET", p, nil, nil)
		if a.Code == 0 || a.Msg != "请先登录" {
			t.Errorf("%s must require login: %s", p, a.Raw)
		}
	}
	_, a := e.do("POST", "/panel/ai/session/"+d.SessionID+"/delete", nil, nil)
	if a.Code == 0 || a.Msg != "请先登录" {
		t.Errorf("delete must require login: %s", a.Raw)
	}
	e.guest = false
	_, a = e.do("GET", "/panel/ai/sessions", nil, nil)
	if a.Code != 0 || !strings.Contains(a.Raw, d.SessionID) {
		t.Errorf("owner sees own sessions: %s", a.Raw)
	}
}

// #1 / #20 单站添加：分组对上直接出卡；没说分组先问；网址已收藏且名字不同 → 先问（不默认出移动卡），回「移过去」才出卡
func TestV35AddOneAndDuplicateAsk(t *testing.T) {
	e := setup(t)
	d, _ := e.chat("添加 QA-New https://qa-new.example.com 到图片工具")
	if e.llmCalls != 0 || d.Proposal == nil || d.Proposal.Changes[0].Text != "添加《QA-New》到「图片工具」" {
		t.Fatalf("direct single add: calls=%d %+v %q", e.llmCalls, d.Proposal, d.Reply)
	}
	d, _ = e.chat("添加 https://qa-new2.example.com")
	sid := d.SessionID
	if e.llmCalls != 0 || d.Proposal != nil || !strings.Contains(d.Reply, "加到哪个分组") {
		t.Fatalf("no group → ask: %q", d.Reply)
	}
	d, _ = e.chatS("图片工具", sid)
	if d.Proposal == nil || !strings.Contains(d.Proposal.Changes[0].Text, "图片工具") {
		t.Fatalf("group follow-up → card: %+v %q", d.Proposal, d.Reply)
	}
	d, _ = e.chat("添加 QA-Example-V35 https://www.netflix.com 到图片工具")
	sid = d.SessionID
	if e.llmCalls != 0 || d.Proposal != nil || !strings.Contains(d.Reply, "已经收藏过了") || !strings.Contains(d.Reply, "Netflix") || !strings.Contains(d.Reply, "移过去") || !strings.Contains(d.Reply, "改名") {
		t.Fatalf("duplicate URL with new name must ask, not move: %+v %q", d.Proposal, d.Reply)
	}
	d, _ = e.chatS("移过去", sid)
	if d.Proposal == nil || d.Proposal.Changes[0].Op != "move" || !strings.Contains(d.Proposal.Changes[0].Text, "图片工具") {
		t.Errorf("移过去 → move card: %+v %q", d.Proposal, d.Reply)
	}
	d, _ = e.chat("添加 QA-Example-V35 https://www.netflix.com 到图片工具")
	d, _ = e.chatS("改名", d.SessionID)
	if d.Proposal == nil || d.Proposal.Changes[0].Op != "edit" || !strings.Contains(d.Proposal.Changes[0].Text, "QA-Example-V35") {
		t.Errorf("改名 → edit card: %+v %q", d.Proposal, d.Reply)
	}
}

// #1 补描述：「给 X 补描述：TEXT」→ 修改卡；「补描述」→ 批量补描述卡
func TestV35DescribeDirect(t *testing.T) {
	e := setup(t)
	addItem(t, e, 70, "NoDesc", "https://nodesc.example.com", "", 12)
	d, _ := e.chat("给 NoDesc 补描述：一个测试用的站")
	if e.llmCalls != 0 || d.Proposal == nil || d.Proposal.Changes[0].Op != "edit" {
		t.Fatalf("describe edit card: %+v %q", d.Proposal, d.Reply)
	}
	d, _ = e.chat("补描述")
	if e.llmCalls != 0 || d.Proposal == nil || d.Proposal.Changes[0].Op != "batch_fill" {
		t.Errorf("batch fill card: %+v %q", d.Proposal, d.Reply)
	}
}

// #4 / #19 健康报告、太乱了、删掉没用的、有啥好玩的：全部服务端，0 次模型调用
func TestV35DirectChipsAndVague(t *testing.T) {
	e := setup(t)
	for _, q := range []string{"健康报告", "检测死链", "查重", "帮我整理"} {
		t0 := time.Now()
		d, a := e.chat(q, step{sleep: 5 * time.Second})
		if a.Code != 0 || e.llmCalls != 0 {
			t.Errorf("%s must not call the model: calls=%d %s", q, e.llmCalls, a.Raw)
		}
		if time.Since(t0) > 3*time.Second {
			t.Errorf("%s too slow: %v", q, time.Since(t0))
		}
		if strings.TrimSpace(d.Reply) == "" {
			t.Errorf("%s empty reply", q)
		}
	}
	d, _ := e.chat("太乱了")
	if e.llmCalls != 0 || !strings.Contains(fmt.Sprint(d.Debug), "pre:organize") {
		t.Errorf("太乱了 → organize: %q", d.Reply)
	}
	d, _ = e.chat("删掉没用的")
	if e.llmCalls != 0 || d.Proposal != nil || !strings.Contains(d.Reply, "不会直接删") || !strings.Contains(d.Reply, "检测死链") {
		t.Errorf("删掉没用的 must ask, never delete: %+v %q", d.Proposal, d.Reply)
	}
	d, _ = e.chat("有啥好玩的")
	if e.llmCalls != 0 || !strings.Contains(d.Reply, "Netflix") {
		t.Errorf("有啥好玩的 → fun list: %q", d.Reply)
	}
}

// #18 回到刚才某个类别：「回到刚才修图的，第一个是啥」按修图那次的名单解析
func TestV35TopicReturn(t *testing.T) {
	e := setup(t)
	d, _ := e.chat("有哪些修图网站")
	sid := d.SessionID
	if !strings.Contains(d.Reply, "Pixlr") {
		t.Fatalf("修图 list: %q", d.Reply)
	}
	e.chatS("有哪些视频网站", sid)
	d, _ = e.chatS("回到刚才修图的，第一个是啥", sid)
	if e.llmCalls != 0 || !strings.Contains(d.Reply, "Pixlr") || !strings.Contains(d.Reply, "在线图片编辑") {
		t.Errorf("topic return must resolve against the 修图 list: calls=%d %q", e.llmCalls, d.Reply)
	}
}

// #17 兜底：修图 → 修图类的站，不给无关的；没有就明说
func TestV35FallbackOnTopic(t *testing.T) {
	e := setup(t)
	d, _ := e.chat("详细介绍一下修图的站", step{status: 503}, step{status: 503})
	if !strings.Contains(d.Reply, "Pixlr") || strings.Contains(d.Reply, "Youtube") {
		t.Errorf("fallback must stay on topic: %q", d.Reply)
	}
	d, _ = e.chat("详细介绍主流视频网站", step{status: 503}, step{status: 503})
	if !strings.Contains(d.Reply, "Netflix") || strings.Contains(d.Reply, "Gmail") {
		t.Errorf("video fallback: %q", d.Reply)
	}
}

// #5 确认后后台补抓标题/描述（不阻塞确认）
func TestV35BackfillAfterAdd(t *testing.T) {
	e := setup(t)
	aichat.AsyncBackfill = func(f func()) { f() }
	d, _ := e.chat("添加 https://qa-fill.example.com 到图片工具")
	if d.Proposal == nil {
		t.Fatal(d.Reply)
	}
	_, a := e.do("POST", "/panel/ai/proposal/"+d.Proposal.ID+"/claim", map[string]any{"indexes": []int{0}, "execute": true}, nil)
	if a.Code != 0 {
		t.Fatal(a.Raw)
	}
	var it models.ItemIcon
	e.db.Where("url LIKE ?", "https://qa-fill.example.com%").First(&it)
	if it.Title != "T" || it.Description != "一个测试站" {
		t.Errorf("title/description backfilled from the page: %+v", it)
	}
	var res struct {
		Executed []aichat.ExecItem `json:"executed"`
	}
	_ = json.Unmarshal(a.Data, &res)
	if len(res.Executed) != 1 || !res.Executed[0].OK {
		t.Errorf("executed: %s", a.Raw)
	}
}

// #34 英文追问：「list my AI tools」→「what about the second one?」→「the last one」全部服务端；
// 「好的确认」有待确认的卡 → 提示点按钮；没有卡 → 说明没有待确认的改动；都不去搜索、不调模型
func TestV35EnglishFollowUpAndConfirmPhrase(t *testing.T) {
	e := setup(t)
	addItem(t, e, 80, "ChatGPT", "https://chatgpt.com", "OpenAI 的聊天助手", 10)
	addItem(t, e, 81, "Claude", "https://claude.ai", "Anthropic 的 AI 助手", 10)
	addItem(t, e, 82, "CNN", "https://www.cnn.com", "美国新闻", 11)
	addItem(t, e, 83, "DNS查询", "https://dns.example.net/myone", "查 DNS", 12)
	d, a := e.chat("list my AI tools")
	if a.Code != 0 || e.llmCalls != 0 || !strings.Contains(d.Reply, "ChatGPT") || !strings.Contains(d.Reply, "Claude") || strings.Contains(d.Reply, "CNN") || strings.Contains(d.Reply, "DNS查询") {
		t.Fatalf("english list must be direct and on-topic: calls=%d %q", e.llmCalls, d.Reply)
	}
	sid := d.SessionID
	links := regexp.MustCompile(`\[([^\]]+)\]\(https?://`).FindAllStringSubmatch(d.Reply, -1)
	if len(links) < 2 {
		t.Fatalf("need ≥2 listed: %q", d.Reply)
	}
	first, second := links[0][1], links[1][1]
	d, _ = e.chatS("what about the second one?", sid)
	if e.llmCalls != 0 || !strings.Contains(d.Reply, second) || strings.Contains(d.Reply, "CNN") {
		t.Errorf("english ordinal ref (%s): calls=%d %q", second, e.llmCalls, d.Reply)
	}
	d, _ = e.chatS("tell me about the first one", sid)
	if e.llmCalls != 0 || !strings.Contains(d.Reply, first) {
		t.Errorf("the first one (%s): %q", first, d.Reply)
	}
	// 模型挂了时，英文兜底不能被 my/one/about 这些虚词带到 CNN / DNS查询
	d, _ = e.chat("explain my favourite one about weather", step{status: 503}, step{status: 503})
	if strings.Contains(d.Reply, "CNN") || strings.Contains(d.Reply, "DNS查询") {
		t.Errorf("fallback must ignore english noise words: %q", d.Reply)
	}
	// 「好的确认」：有卡
	d, _ = e.chat("删除 Netflix")
	if d.Proposal == nil {
		t.Fatal(d.Reply)
	}
	d, _ = e.chatS("好的确认", d.SessionID)
	if e.llmCalls != 0 || !strings.Contains(d.Reply, "请点卡片上的「确认」") || d.Proposal != nil || strings.Contains(d.Reply, "找到") {
		t.Errorf("confirm phrase with pending card: %q", d.Reply)
	}
	var n int64
	e.db.Model(&models.ItemIcon{}).Where("id = 3").Count(&n)
	if n != 1 {
		t.Errorf("text confirmation must never execute")
	}
	// 没有卡
	d, _ = e.chat("确认")
	if e.llmCalls != 0 || !strings.Contains(d.Reply, "没有待确认") {
		t.Errorf("confirm phrase without card: %q", d.Reply)
	}
}
