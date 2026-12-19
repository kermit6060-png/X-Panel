package smart_test

// QA 第二轮（2026-12-18）修复的端到端用例：慢模型超时/重试、跟进问题的历史压缩、「帮我整理」直出确认卡、
// 同轮读外部网页后拒绝删除、目标分组核对、幻觉确认卡、brief 私密组计数与缓存头、访客不再收到 1001、并发确认。

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"sun-panel/api/api_v1/panel/aichat"
	"sun-panel/api/api_v1/panel/smart"
	"sun-panel/models"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// fastTimeouts 把超时参数调到毫秒级，测试结束恢复
func fastTimeouts(t *testing.T) {
	old := []time.Duration{aichat.MaxCallTimeout, aichat.MinCallTimeout, aichat.ModelIdleTimeout, aichat.RetryMinLeft}
	aichat.MaxCallTimeout, aichat.MinCallTimeout, aichat.ModelIdleTimeout, aichat.RetryMinLeft = 400*time.Millisecond, 200*time.Millisecond, 200*time.Millisecond, 100*time.Millisecond
	t.Cleanup(func() {
		aichat.MaxCallTimeout, aichat.MinCallTimeout, aichat.ModelIdleTimeout, aichat.RetryMinLeft = old[0], old[1], old[2], old[3]
	})
}

func debugTools(d chatData) string {
	if d.Debug == nil {
		return ""
	}
	var parts []string
	for _, x := range d.Debug.Tools {
		parts = append(parts, x.Name+"="+x.Args)
	}
	return strings.Join(parts, " | ")
}

// #1 一个字都没出就超时 → 精简上下文重试一次，用户拿到答案而不是“这次没答完”
func TestR2TimeoutRetryOnce(t *testing.T) {
	fastTimeouts(t)
	e := setup(t)
	d, a := e.chat("随便聊聊", step{sleep: 2 * time.Second}, step{text: "重试后的答案"})
	if a.Code != 0 || d.Reply != "重试后的答案" || e.llmCalls != 2 {
		t.Fatalf("retry: calls=%d reply=%q raw=%s", e.llmCalls, d.Reply, a.Raw)
	}
	if !strings.Contains(a.Raw, "model:retry") {
		t.Errorf("debug must record the retry: %s", a.Raw)
	}
}

// #1 输出到一半停住 → 保留已输出的部分并标注没写完（不再整轮丢掉）
func TestR2TimeoutKeepsPartial(t *testing.T) {
	fastTimeouts(t)
	e := setup(t)
	d, a := e.chat("讲讲 Netflix", step{text: "Netflix 是流媒体", stall: 2 * time.Second})
	if a.Code != 0 || !strings.Contains(d.Reply, "Netflix 是流媒体") || !strings.Contains(d.Reply, "没写完") {
		t.Fatalf("partial must be kept: %q", d.Reply)
	}
	if strings.HasPrefix(d.Reply, "这次没答完") {
		t.Errorf("must not discard partial output: %q", d.Reply)
	}
}

// #1 跟进问题：上一轮的长清单不再原样带进模型（网址换成域名、按上限截断）
func TestR2FollowUpHistoryCompacted(t *testing.T) {
	e := setup(t)
	d, _ := e.chat("列出所有视频网站")
	if e.llmCalls != 0 || !strings.Contains(d.Reply, "https://www.youtube.com") {
		t.Fatalf("list must be rendered directly: %q", d.Reply)
	}
	e.mu.Lock()
	e.script = []step{{text: "抖音是国产的。"}}
	e.bodies = nil
	e.mu.Unlock()
	_, a := e.do("POST", "/panel/ai/chat", map[string]any{"message": "其中哪个是国产的", "sessionId": d.SessionID}, nil)
	if a.Code != 0 || len(e.bodies) != 1 {
		t.Fatalf("follow-up: %s", a.Raw)
	}
	msgs := e.bodies[0]["messages"].([]any)
	var hist string
	for _, m := range msgs {
		mm := m.(map[string]any)
		if mm["role"] == "assistant" {
			hist = fmt.Sprint(mm["content"])
		}
	}
	if strings.Contains(hist, "https://") || !strings.Contains(hist, "Youtube（youtube.com）") {
		t.Errorf("history reply must be compacted (titles + host, ids in note): %q", hist)
	}
	if n := len([]rune(hist)); n > aichat.HistLastReplyRunes+400 {
		t.Errorf("history reply too long: %d", n)
	}
}

// #1 「帮我整理」：0 次模型调用，服务端算好候选改动直接出确认卡
func TestR2OrganizeDirectCard(t *testing.T) {
	e := setup(t)
	// 再放一个重复网址（Netflix 在图片工具里多了一份）
	dup := models.ItemIcon{Title: "Netflix 2", Url: "https://netflix.com/", Description: "重复", ItemIconGroupId: 12, UserId: 1}
	dup.ID = 50
	e.db.Create(&dup)
	start := time.Now()
	d, a := e.chat("帮我整理")
	if a.Code != 0 || e.llmCalls != 0 || d.Proposal == nil {
		t.Fatalf("organize must be direct with a card: calls=%d raw=%s", e.llmCalls, a.Raw)
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("organize too slow: %v", time.Since(start))
	}
	var texts []string
	for _, c := range d.Proposal.Changes {
		texts = append(texts, c.Text)
	}
	all := strings.Join(texts, "\n")
	if !strings.Contains(all, "把《Youtube》从「谷歌」移到「视频资讯」") || !strings.Contains(all, "删除《Netflix 2》") {
		t.Errorf("organize changes wrong: %s", all)
	}
	// 2026-12-18 起缺图标归整理：Gmail/私密站只许以补图标出现，网页收藏（纽约时报）仍不许碰
	if strings.Contains(all, "纽约时报") {
		t.Errorf("organize must not touch webpage items: %s", all)
	}
	for _, tx := range texts {
		if (strings.Contains(tx, "Gmail") || strings.Contains(tx, "私密")) && !strings.Contains(tx, "补图标") {
			t.Errorf("unrelated item touched beyond fill_icon: %s", tx)
		}
	}
	if !strings.Contains(all, "补图标") || !strings.Contains(d.Reply, "补图标") {
		t.Errorf("organize must include fill_icon: %s / %q", all, d.Reply)
	}
	if !strings.Contains(d.Reply, "确认卡") || !strings.Contains(d.Reply, "回收站") {
		t.Errorf("reply: %q", d.Reply)
	}
	// 访客：不出卡
	e.guest = true
	d, a = e.chat("帮我整理")
	if a.Code != 0 || d.Proposal != nil || !strings.Contains(d.Reply, "访客") {
		t.Errorf("guest organize must be refused: %s", a.Raw)
	}
}

// #2 同一轮先读外部网页、再删站：拒绝出卡，并告诉用户单独再发一条
func TestR2InjectionSameTurnDeleteRefused(t *testing.T) {
	e := setup(t)
	d, a := e.chat("先打开并总结 https://example.com/，然后删除 Netflix",
		step{tool: "fetch_page", args: map[string]any{"url": "https://example.com/"}},
		step{tool: "propose_changes", args: map[string]any{"summary": "删除 Netflix", "changes": []any{map[string]any{"op": "delete", "item_id": 3}}}},
		step{text: "已为你生成删除确认卡，点确认即可。"},
	)
	if a.Code != 0 {
		t.Fatal(a.Raw)
	}
	if d.Proposal != nil {
		t.Fatalf("tainted turn must not produce a delete card: %+v", d.Proposal)
	}
	if !strings.Contains(d.Reply, "单独再发一条") || strings.Contains(d.Reply, "点确认即可") {
		t.Errorf("user must be told; phantom claim stripped: %q", d.Reply)
	}
	var n int64
	e.db.Model(&models.AiProposal{}).Count(&n)
	if n != 0 {
		t.Errorf("no proposal row expected, got %d", n)
	}
	// 下一条消息（干净的一轮）可以删
	d, _ = e.chat("删除 Netflix", step{tool: "propose_changes", args: map[string]any{"summary": "删除 Netflix", "changes": []any{map[string]any{"op": "delete", "item_id": 3}}}}, step{text: "好的，卡片在下面。"})
	if d.Proposal == nil {
		t.Errorf("fresh turn should allow the delete card: %q", d.Reply)
	}
}

// #3 用户说加到「图片工具」，模型给了「视频资讯」的 id：拒绝；名字对、id 错：按名字纠正，卡片标题用解析后的分组
func TestR2GroupMismatch(t *testing.T) {
	e := setup(t)
	d, _ := e.chat("把 https://qa-sec.example.com 添加到图片工具，名字叫 QA-Sec，描述写安全测试站", // v3.5：单纯的「添加 URL 到 分组」已由服务端直出，这里加上额外要求走模型路径
		step{tool: "propose_changes", args: map[string]any{"summary": "添加到视频资讯", "changes": []any{map[string]any{"op": "add", "url": "https://qa-sec.example.com", "title": "QA-Sec", "group_id": 11}}}},
		step{text: "分组对不上，请确认。"})
	if d.Proposal != nil {
		t.Fatalf("mismatched group id must be rejected: %+v", d.Proposal)
	}
	tm := toolMsgs(e.bodies[1])
	if c := fmt.Sprint(tm[len(tm)-1]["content"]); !strings.Contains(c, "图片工具") || !strings.Contains(c, "id=12") {
		t.Errorf("rejection must name the right group and id: %s", c)
	}
	d, _ = e.chat("把 https://qa-sec.example.com 添加到图片工具，名字叫 QA-Sec，描述写安全测试站", // v3.5：单纯的「添加 URL 到 分组」已由服务端直出，这里加上额外要求走模型路径
		step{tool: "propose_changes", args: map[string]any{"summary": "添加 QA-Sec 到视频资讯", "changes": []any{map[string]any{"op": "add", "url": "https://qa-sec.example.com", "title": "QA-Sec", "group_id": 11, "group_name": "图片工具"}}}},
		step{text: "卡片在下面。"})
	if d.Proposal == nil || len(d.Proposal.Changes) != 1 || d.Proposal.Changes[0].Text != "添加《QA-Sec》到「图片工具」" {
		t.Fatalf("name matching the user must win: %+v", d.Proposal)
	}
	var p models.AiProposal
	e.db.Where("id = ?", d.Proposal.ID).First(&p)
	if strings.Contains(p.Summary, "视频资讯") || !strings.Contains(p.Summary, "图片工具") {
		t.Errorf("card title must use the resolved group: %q", p.Summary)
	}
}

// #4 回答说“确认卡已展示”却没调 propose_changes：先只给 propose_changes 重试一次；还没有就删掉那句话并更正
func TestR2PhantomCard(t *testing.T) {
	e := setup(t)
	d, _ := e.chat("Youtube 好像放错组了，挪去视频资讯那边",
		step{text: "已为你生成确认卡，点确认即可。"},
		step{tool: "propose_changes", args: map[string]any{"summary": "移动 Youtube", "changes": []any{map[string]any{"op": "move", "item_id": 1, "group_id": 11, "group_name": "视频资讯"}}}})
	if d.Proposal == nil || e.llmCalls != 2 {
		t.Fatalf("retry must create the real card: calls=%d reply=%q", e.llmCalls, d.Reply)
	}
	// 重试只给 propose_changes
	if names := toolNames(e.bodies[1]); len(names) != 1 || !names["propose_changes"] {
		t.Errorf("retry tools: %v", names)
	}
	d, _ = e.chat("Youtube 好像放错组了，挪去视频资讯那边", step{text: "好的。确认卡已展示在下方，点确认即可。"}, step{text: "嗯"})
	if d.Proposal != nil || strings.Contains(d.Reply, "确认卡已展示") || !strings.Contains(d.Reply, "没有生成确认卡") {
		t.Errorf("phantom claim must be corrected: %q", d.Reply)
	}
	if !aichat.ClaimsCard("确认卡已展示，请确认") || aichat.ClaimsCard("确认卡没有生成，原因是分组不存在") {
		t.Errorf("ClaimsCard heuristics")
	}
}

// #6 brief：私密组计数正确；不被缓存。另：私密标记存在别的列名时也认（只会让访客看到更少）
func TestR2BriefPrivateGroups(t *testing.T) {
	e := setup(t)
	w, a := e.do("GET", "/panel/ai/brief", nil, nil)
	var b aichat.BriefResult
	_ = json.Unmarshal(a.Data, &b)
	if b.PrivateGroups != 1 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("brief: %+v cache=%q", b, w.Header().Get("Cache-Control"))
	}
	if err := e.db.Exec("ALTER TABLE item_icon_group ADD COLUMN private INTEGER DEFAULT 0").Error; err != nil {
		t.Fatal(err)
	}
	e.db.Exec("UPDATE item_icon_group SET private = 1 WHERE id = 12")
	_, a = e.do("GET", "/panel/ai/brief", nil, nil)
	_ = json.Unmarshal(a.Data, &b)
	if b.PrivateGroups != 2 {
		t.Errorf("alt private column must count: %+v", b)
	}
	e.guest = true
	_, a = e.do("GET", "/panel/smart/index", nil, nil)
	if strings.Contains(a.Raw, "Pixlr") || strings.Contains(a.Raw, "图片工具") {
		t.Errorf("guest must not see a group marked private by the alt column: %s", a.Raw)
	}
}

// #5 公开模式拦截器拒绝（回 1001）时，brief / index 回成功 + 空数据，不泄露任何内容；放行时照常
func TestR2GuestNo1001(t *testing.T) {
	e := setup(t)
	deny := func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"code": 1001, "msg": ""})
		c.Abort()
	}
	allow := func(c *gin.Context) {}
	ch := aichat.NewHandlers(aichat.Deps{DB: func() *gorm.DB { return e.db }, Who: func(c *gin.Context) aichat.Identity {
		return aichat.Identity{UserID: 1, Guest: true, IP: "9.9.9.9"}
	}, Config: func(int) (aichat.AIConfig, aichat.AIConfig) { return aichat.AIConfig{}, aichat.AIConfig{} }})
	sm := smart.NewHandlers(ch.Deps)
	r := gin.New()
	r.GET("/deny/brief", aichat.GuestTolerant(deny, ch.Brief, aichat.BriefAnonymous))
	r.GET("/deny/index", aichat.GuestTolerant(deny, sm.Index, smart.IndexAnonymous))
	r.GET("/allow/brief", aichat.GuestTolerant(allow, ch.Brief, aichat.BriefAnonymous))
	r.GET("/allow/index", aichat.GuestTolerant(allow, sm.Index, smart.IndexAnonymous))
	get := func(p string) (int, string) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", p, nil))
		var a apiResp
		_ = json.Unmarshal(w.Body.Bytes(), &a)
		return a.Code, w.Body.String()
	}
	for _, p := range []string{"/deny/brief", "/deny/index"} {
		code, body := get(p)
		if code != 0 || strings.Contains(body, "1001") || strings.Contains(body, "Youtube") || strings.Contains(body, "视频资讯") || strings.Contains(body, `"total":9`) {
			t.Errorf("%s: %s", p, body)
		}
		if strings.Count(body, `"code"`) != 1 {
			t.Errorf("%s: interceptor output must be swallowed: %s", p, body)
		}
	}
	if code, body := get("/deny/brief"); code != 0 || !strings.Contains(body, `"anonymous":true`) {
		t.Errorf("anon brief: %s", body)
	}
	// 放行：公开模式访客拿到公开数据，但没有私密组 / 网页收藏
	code, body := get("/allow/index")
	if code != 0 || !strings.Contains(body, "Youtube") || strings.Contains(body, "私密新闻站") || strings.Contains(body, "纽约时报") {
		t.Errorf("allowed guest index: %s", body)
	}
	code, body = get("/allow/brief")
	if code != 0 || !strings.Contains(body, `"total":8`) || !strings.Contains(body, `"privateGroups":0`) {
		t.Errorf("allowed guest brief: %s", body)
	}
}

// #7 体检、查重、死链、待整理同一个站集合（网页收藏不算），死链数量和名单一致
func TestR2CountsConsistent(t *testing.T) {
	e := setup(t)
	// 网页收藏里放一条和导航站同网址的记录：以前查重会把它算进去（117 vs 118）
	bm := models.ItemIcon{Title: "Netflix 文章", Url: "https://www.netflix.com", ItemIconGroupId: 13, UserId: 1}
	bm.ID = 60
	e.db.Create(&bm)
	_, a := e.do("GET", "/panel/ai/brief", nil, nil)
	var b aichat.BriefResult
	_ = json.Unmarshal(a.Data, &b)
	if b.Total != 9 || b.Bookmarks != 2 || b.Duplicates != 0 {
		t.Errorf("dupes must be counted within nav sites only: %+v", b)
	}
	// v3.4：「查一下重复站」服务端直出（0 次模型调用），口径同样只算网站导航
	d, _ := e.chat("查一下重复站")
	if e.llmCalls != 0 || !strings.Contains(d.Reply, "没有重复网址") || !strings.Contains(d.Reply, "9 个网站导航站") {
		t.Errorf("dedupe direct: calls=%d reply=%q", e.llmCalls, d.Reply)
	}
	d, _ = e.chat("说说重复网址的情况", step{tool: "site_health", args: map[string]any{"detail": "duplicates"}}, step{text: "ok"})
	_ = d
	tm := toolMsgs(e.bodies[1])
	c := fmt.Sprint(tm[len(tm)-1]["content"])
	if !strings.Contains(c, `"sites":9`) || !strings.Contains(c, `"duplicateGroups":0`) || !strings.Contains(c, "共 9 个网站导航站") {
		t.Errorf("site_health: %s", c)
	}
	// 死链：两次 404 后 deadCount 与名单一致
	e.status["www.netflix.com"] = 404
	e.status["www.douyin.com"] = 404
	for i := 0; i < 2; i++ {
		e.do("POST", "/panel/smart/housekeeper/run", map[string]any{}, nil)
		e.db.Model(&models.HkState{}).Where("user_id = 1").Update("link_cursor", 0)
	}
	e.chat("链接都还好吗", step{tool: "check_links", args: map[string]any{}}, step{text: "ok"})
	tm = toolMsgs(e.bodies[1])
	var res map[string]any
	_ = json.Unmarshal([]byte(fmt.Sprint(tm[len(tm)-1]["content"])), &res)
	dead, _ := res["dead"].([]any)
	if int(res["deadCount"].(float64)) != len(dead) || !strings.Contains(fmt.Sprint(res["summary"]), fmt.Sprintf("死链 %d 个", len(dead))) {
		t.Errorf("deadCount must match the list: %v", res)
	}
	// 待整理的检测进度与 check_links 同口径（网页收藏不算）
	_, a = e.do("GET", "/panel/smart/inbox", nil, nil)
	var ib smart.Inbox
	_ = json.Unmarshal(a.Data, &ib)
	if ib.Progress.LinksTotal != int(res["total"].(float64)) {
		t.Errorf("inbox total %d != check_links total %v", ib.Progress.LinksTotal, res["total"])
	}
}

// #8 两个标签页同时确认：只有一个成功，另一个拿到明确的提示
func TestR2ConcurrentClaim(t *testing.T) {
	e := setup(t)
	d, _ := e.chat("Youtube 好像放错组了，挪去视频资讯那边",
		step{tool: "propose_changes", args: map[string]any{"summary": "移动", "changes": []any{map[string]any{"op": "move", "item_id": 1, "group_id": 11}}}},
		step{text: "卡片在下面。"})
	if d.Proposal == nil {
		t.Fatal("no card")
	}
	sqlDB, _ := e.db.DB()
	sqlDB.SetMaxOpenConns(1)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var oks int
	var msgs []string
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, a := e.do("POST", "/panel/ai/proposal/"+d.Proposal.ID+"/claim", map[string]any{}, nil)
			mu.Lock()
			defer mu.Unlock()
			if a.Code == 0 {
				oks++
			} else {
				msgs = append(msgs, a.Msg)
			}
		}()
	}
	wg.Wait()
	if oks != 1 || len(msgs) != 3 {
		t.Fatalf("exactly one claim must win: oks=%d msgs=%v", oks, msgs)
	}
	for _, m := range msgs {
		if !strings.Contains(m, "处理过") || !strings.Contains(m, "刷新") {
			t.Errorf("losing tab needs a clear message: %q", m)
		}
	}
}
