package smart_test

// 2026-12-20 用户本地版实测：检测死链 →「很多是好的啊」→「还有很多是好的，有外网就可以打开啊」。
// 原来：追问复读整份报告、编「均能正常访问（本次未逐个测，但浏览器打开没问题）」、拼「这次没有生成确认卡」、
// 底部挂无关站点卡（TradingView / Muse）。

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"sun-panel/api/api_v1/panel/aichat"
	"sun-panel/models"
)

func seedLinkHealth(t *testing.T, e *env) {
	now := time.Now().UnixMilli()
	// 每个站都有新鲜的检测记录（不触发现场探测）
	var items []models.ItemIcon
	e.db.Where("user_id = 1").Find(&items)
	for _, it := range items {
		h := models.ItemHealth{UserId: 1, ItemId: int(it.ID), Url: it.Url, Status: 200, Error: "[ok] ", CheckedAt: now}
		switch it.ID {
		case 3: // Netflix：两次连接超时、经代理 → 死链
			h.Status, h.FailCount, h.Error = 0, 2, "[fail] 连接超时（两次，经代理）"
		case 4: // 抖音：两次 NXDOMAIN → 死链
			h.Status, h.FailCount, h.Error = 0, 2, "[fail] 域名不存在（NXDOMAIN，两次）"
		case 1: // Youtube：拦截探测
			h.Status, h.FailCount, h.Error = 403, 0, "[blocked] 大站风控 403"
		case 7: // Pixlr：证书警告（代理 fake-ip）
			h.Status, h.FailCount, h.Error = 0, 1, "[cert] 证书校验失败（代理 fake-ip 198.18.0.7）"
		}
		if err := e.db.Create(&h).Error; err != nil {
			t.Fatal(err)
		}
	}
}

func (e *env) chatIn(sid, msg string, script ...step) (chatData, apiResp) {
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

func TestLinkFollowUpDoesNotParrotOrFabricate(t *testing.T) {
	e := setup(t)
	seedLinkHealth(t, e)
	d1, a := e.chat("检测死链")
	if a.Code != 0 || !strings.Contains(d1.Reply, "死链 2 个") {
		t.Fatalf("report: %s", a.Raw)
	}
	// 模型如果被调用，会照旧复读 + 编造；断言它根本没被调用
	parrot := step{text: "你说得对，上一轮死链结论偏严了，重新筛一遍：死链 2 个 Netflix、抖音。其他站：均能正常访问（本次未逐个测，但浏览器打开没问题）。卡片如下。"}
	for i, msg := range []string{"很多是好的啊", "还有很多是好的，有外网就可以打开啊"} {
		d, a := e.chatIn(d1.SessionID, msg, parrot, parrot)
		if a.Code != 0 {
			t.Fatal(a.Raw)
		}
		if e.llmCalls != 0 {
			t.Errorf("turn %d: follow-up must be answered from link data, not the model (calls=%d)", i+2, e.llmCalls)
		}
		for _, bad := range []string{"均能正常访问", "浏览器打开没问题", "偏严了", "这次没有生成确认卡", "请再说一次要怎么改", "分类说明："} {
			if strings.Contains(d.Reply, bad) {
				t.Errorf("turn %d must not contain %q:\n%s", i+2, bad, d.Reply)
			}
		}
		// 回应「有外网就能打开」：说明探测网络与用户浏览器不同，且基于检测数据
		for _, want := range []string{"没有重新检测", "服务器", "代理", "Netflix", "抖音", "忽略检测"} {
			if !strings.Contains(d.Reply, want) {
				t.Errorf("turn %d must mention %q:\n%s", i+2, want, d.Reply)
			}
		}
		// 没测过的站不下结论；只给检测记录正常的数量
		if strings.Contains(d.Reply, "其他站") {
			t.Errorf("turn %d: no blanket claim about other sites:\n%s", i+2, d.Reply)
		}
		// 卡片：忽略检测（不口头说改了）
		if d.Proposal == nil || len(d.Proposal.Changes) != 2 {
			t.Fatalf("turn %d: want ignore_link card for the 2 dead sites: %s", i+2, a.Raw)
		}
		for _, c := range d.Proposal.Changes {
			if c.Op != "ignore_link" {
				t.Errorf("turn %d: card op %s", i+2, c.Op)
			}
		}
		if strings.Contains(d.Reply, "已标记") || strings.Contains(d.Reply, "已忽略") {
			t.Errorf("turn %d must not claim it's done before confirm:\n%s", i+2, d.Reply)
		}
		// 站点卡只取回答里讨论的站（死链两站），不出无关的
		for _, s := range d.Sites {
			if s.ID != 3 && s.ID != 4 {
				t.Errorf("turn %d: unrelated site card %+v", i+2, s)
			}
		}
	}
	// 点名一个站：卡只给那一个
	d, _ := e.chatIn(d1.SessionID, "Netflix 是好的，我这边能打开")
	if d.Proposal == nil || len(d.Proposal.Changes) != 1 || !strings.Contains(d.Proposal.Changes[0].Text, "Netflix") {
		t.Fatalf("named site → card for that site only: %+v", d.Proposal)
	}
	// 确认后：服务端执行 + 回读核对；再检测时不再算死链
	out, a := claimExec(t, e, d.Proposal.ID)
	if len(out.Executed) != 1 || !out.Executed[0].OK {
		t.Fatalf("ignore_link exec: %s", a.Raw)
	}
	if !aichat.IgnoredLinkIDs(e.db, 1)[3] {
		t.Fatal("Netflix must be ignored after confirm")
	}
	d2, _ := e.chat("检测死链")
	if !strings.Contains(d2.Reply, "死链 1 个") || !strings.Contains(d2.Reply, "忽略检测 1 个") {
		t.Fatalf("after ignore: %s", d2.Reply)
	}
	// 撤销：回读核对后恢复检测
	_, a = e.do("POST", "/panel/ai/proposal/"+d.Proposal.ID+"/undo", nil, nil)
	if !strings.Contains(a.Raw, `"undone":true`) || aichat.IgnoredLinkIDs(e.db, 1)[3] {
		t.Fatalf("undo ignore: %s", a.Raw)
	}
}

// 负路径：上一轮不是死链报告时，「很多是好的啊」不走死链追问；带删除的仍走写操作流程
func TestLinkFollowUpOnlyAfterReport(t *testing.T) {
	e := setup(t)
	seedLinkHealth(t, e)
	d, _ := e.chat("很多是好的啊", step{text: "嗯，有什么想看的？"})
	if strings.Contains(d.Reply, "没有重新检测") || d.Proposal != nil {
		t.Fatalf("no link follow-up without a prior report: %q", d.Reply)
	}
	if aichat.IsLinkDispute("那就把死链删掉") || !aichat.IsLinkDispute("有外网就可以打开啊") || !aichat.IsLinkDispute("很多是好的啊") {
		t.Fatal("IsLinkDispute")
	}
}

// 非写操作对话里，模型说了“卡片如下”：只删那句，不拼「这次没有生成确认卡…请再说一次要怎么改」
func TestCardGuardOnlyWithWriteIntent(t *testing.T) {
	e := setup(t)
	d, _ := e.chat("Muse 是做什么的", step{text: "Muse 是智能创意设计工具。卡片如下。"}, step{text: "Muse 是智能创意设计工具。卡片如下。"})
	if strings.Contains(d.Reply, "这次没有生成确认卡") || strings.Contains(d.Reply, "卡片如下") || !strings.Contains(d.Reply, "智能创意设计工具") {
		t.Fatalf("guard misfired on read-only turn: %q", d.Reply)
	}
}

