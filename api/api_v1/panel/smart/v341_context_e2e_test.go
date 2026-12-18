package smart_test

// v3.4.1 对话容错 / 猜测 / 上下文（端到端：假模型 + 假新闻源 + 临时 SQLite）

import (
	"strings"
	"testing"

	"sun-panel/models"
)

func lastUserToModel(e *env) string {
	if len(e.bodies) == 0 {
		return ""
	}
	msgs, _ := e.bodies[0]["messages"].([]any)
	if len(msgs) == 0 {
		return ""
	}
	m, _ := msgs[len(msgs)-1].(map[string]any)
	s, _ := m["content"].(string)
	return s
}

// 看完新闻说「删除第二个」：不能拿更早列出的面板站去出删除卡
func TestV341NewsThenOrdinalDoesNotHitPanel(t *testing.T) {
	e := setup(t)
	d, _ := e.chat("列出所有视频网站")
	sid := d.SessionID
	d, _ = e.chatS("今天有什么科技新闻？", sid)
	if !strings.Contains(d.Reply, "新闻") {
		t.Fatalf("news: %q", d.Reply)
	}
	var m models.AiMessage
	e.db.Where("session_id = ? AND role = ?", sid, "assistant").Order("id DESC").Limit(1).Find(&m)
	if !strings.Contains(m.Meta, `"foreignList":true`) {
		t.Fatalf("news turn must be marked foreignList: %s", m.Meta)
	}
	d, _ = e.chatS("删除第二个", sid, step{text: "第二条是新闻，不是面板里的站，没法删除。"})
	if d.Proposal != nil {
		t.Fatalf("must not propose deleting a panel site after a news list: %+v %q", d.Proposal, d.Reply)
	}
	if e.llmCalls != 1 || !strings.Contains(lastUserToModel(e), "不是面板里的站") {
		t.Errorf("model must be told the list was news: calls=%d %q", e.llmCalls, lastUserToModel(e))
	}
}

// 「第一次」「第一个分组」「第2页」不是指代
func TestV341OrdinalFalsePositives(t *testing.T) {
	e := setup(t)
	d, _ := e.chat("列出所有视频网站")
	sid := d.SessionID
	e.chatS("我第一次用这个面板，有什么建议", sid, step{text: "先试试「健康报告」。"})
	if c := lastUserToModel(e); strings.Contains(c, "》次") || strings.Contains(c, "服务端按上一轮列表解析") {
		t.Errorf("第一次 must not be a reference: %q", c)
	}
	e.chatS("第一个分组有几个站", sid, step{text: "谷歌 2 个。"})
	if c := lastUserToModel(e); strings.Contains(c, "》分组") {
		t.Errorf("第一个分组 must not be a reference: %q", c)
	}
}

// 删除不存在的站：直接说找不到/列近似，不交给模型猜一个删
func TestV341DeleteUnknownNoGuess(t *testing.T) {
	e := setup(t)
	d, _ := e.chat("删除 Netflx 2")
	if d.Proposal != nil || e.llmCalls != 0 {
		t.Fatalf("unknown delete: calls=%d %+v %q", e.llmCalls, d.Proposal, d.Reply)
	}
	if !strings.Contains(d.Reply, "面板没有改动") {
		t.Errorf("must say nothing changed: %q", d.Reply)
	}
	d, _ = e.chat("删除 QA不存在XYZ")
	if d.Proposal != nil || !strings.Contains(d.Reply, "没有") {
		t.Errorf("missing site: %+v %q", d.Proposal, d.Reply)
	}
	// 一类站（不是站名）仍交给模型
	e.chat("删掉一些没用的", step{text: "你想删哪几类？"})
	if e.llmCalls != 1 {
		t.Errorf("generic delete goes to model: %d", e.llmCalls)
	}
}

// 纠正：「不对，我说的是 B」沿用上一张卡的操作，旧卡作废
func TestV341CorrectionRetargets(t *testing.T) {
	e := setup(t)
	d, _ := e.chat("删除 Netflix")
	sid := d.SessionID
	if d.Proposal == nil {
		t.Fatalf("first card: %q", d.Reply)
	}
	oldID := d.Proposal.ID
	d, _ = e.chatS("不对，我说的是 抖音", sid)
	if d.Proposal == nil || len(d.Proposal.Changes) != 1 || !strings.Contains(d.Proposal.Changes[0].Text, "抖音") || e.llmCalls != 0 {
		t.Fatalf("retarget: calls=%d %+v %q", e.llmCalls, d.Proposal, d.Reply)
	}
	if !strings.Contains(d.Reply, "上一张确认卡已作废") {
		t.Errorf("must say old card void: %q", d.Reply)
	}
	var p models.AiProposal
	e.db.Where("id = ?", oldID).Find(&p)
	if p.Status != "cancelled" {
		t.Errorf("old card must be cancelled, got %s", p.Status)
	}
	// 「算了，删除 X」：不是停止，是新指令
	d, _ = e.chatS("算了，删除 HBO Max", sid)
	if d.Proposal == nil || !strings.Contains(d.Proposal.Changes[0].Text, "HBO Max") {
		t.Fatalf("算了 + command: %+v %q", d.Proposal, d.Reply)
	}
	// 纯停止
	d, _ = e.chatS("算了", sid)
	if !strings.Contains(d.Reply, "先停在这里") {
		t.Errorf("pure stop: %q", d.Reply)
	}
}

// 分组名近似：多个分组接近时不出卡、列候选；唯一近似出卡并写明按哪个理解
func TestV341GroupGuessExplicit(t *testing.T) {
	e := setup(t)
	d, _ := e.chat("把 Netflix 移到 图片工貝")
	if d.Proposal == nil || !strings.Contains(d.Reply, "按最接近的「图片工具」") {
		t.Errorf("typo group must be explicit: %+v %q", d.Proposal, d.Reply)
	}
	d, _ = e.chat("把 Pixlr 移到 视频")
	if d.Proposal == nil || !strings.Contains(d.Proposal.Changes[0].Text, "视频资讯") {
		t.Errorf("partial unique group: %+v %q", d.Proposal, d.Reply)
	}
}

// 找体检网站不是面板体检
func TestV341HealthNotHijacked(t *testing.T) {
	e := setup(t)
	d, _ := e.chat("有哪些体检预约网站")
	if strings.HasPrefix(d.Reply, "健康报告") {
		t.Errorf("site search hijacked by health report: %q", d.Reply)
	}
	d, _ = e.chat("健康报告")
	if !strings.HasPrefix(d.Reply, "健康报告") {
		t.Errorf("health: %q", d.Reply)
	}
}
