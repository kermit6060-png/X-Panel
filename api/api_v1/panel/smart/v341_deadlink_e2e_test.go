package smart_test

// v3.4.1 死链误报修复：端到端（管家 → 待整理 → 「检测死链」直出报告 → 忽略检测）

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"sun-panel/models"
)

func TestV341DeadLinkEndToEnd(t *testing.T) {
	e := setup(t)
	e.status["www.douyin.com"] = 404  // 大站 404：风控，不是死链
	e.status["www.netflix.com"] = 412 // 风控
	e.status["pixlr.com"] = 404       // 普通站真 404：死链
	for i := 0; i < 2; i++ {
		if _, a := e.do("POST", "/panel/smart/housekeeper/run", nil, nil); a.Code != 0 {
			t.Fatal(a.Raw)
		}
		e.db.Model(&models.HkState{}).Where("user_id = 1").Update("link_cursor", 0)
	}
	_, a := e.do("GET", "/panel/smart/inbox", nil, nil)
	if !strings.Contains(a.Raw, `"kind":"dead","itemId":7`) {
		t.Errorf("pixlr (small site, 404 twice per round, two rounds) must be dead: %s", a.Raw)
	}
	if strings.Contains(a.Raw, `"kind":"dead","itemId":4`) || strings.Contains(a.Raw, `"kind":"dead","itemId":3`) {
		t.Errorf("major-site 404/412 must never be dead: %s", a.Raw)
	}

	// v3.4 留下的旧“死链”（HEAD 探测）：待整理里不再出现
	now := time.Now().UnixMilli()
	e.db.Create(&models.HkFinding{UserId: 1, Kind: "dead", ItemId: 5, Detail: "{}", Status: "open", CreatedAt: now, UpdatedAt: now})
	e.db.Where("user_id = 1 AND item_id = 5").Delete(&models.ItemHealth{})
	e.db.Create(&models.ItemHealth{UserId: 1, ItemId: 5, Url: "https://www.toutiao.com", Status: 404, FailCount: 2, Error: "", CheckedAt: now})
	_, a = e.do("GET", "/panel/smart/inbox", nil, nil)
	if strings.Contains(a.Raw, `"kind":"dead","itemId":5`) {
		t.Errorf("legacy dead finding on a major site must be hidden: %s", a.Raw)
	}

	// 「检测死链」直出：死链只有 Pixlr；抖音、Netflix 在“可能拦截探测”
	d, ra := e.chat("检测死链")
	if ra.Code != 0 {
		t.Fatal(ra.Raw)
	}
	var out r3Chat
	_ = json.Unmarshal(ra.Data, &out)
	if out.LinkReport == nil || out.LinkReport.DeadCount != 1 || out.LinkReport.Dead[0].ID != 7 {
		t.Fatalf("dead list: %+v / %s", out.LinkReport, d.Reply)
	}
	blocked := map[int]bool{}
	for _, b := range out.LinkReport.Blocked {
		blocked[b.ID] = true
	}
	if !blocked[4] || !blocked[3] {
		t.Errorf("douyin / netflix should be in blocked: %+v", out.LinkReport.Blocked)
	}
	// 旧记录优先按新规则复测：头条现在是正常
	var h models.ItemHealth
	e.db.Where("user_id = 1 AND item_id = 5").Find(&h)
	if !strings.HasPrefix(h.Error, "[ok]") || h.FailCount != 0 {
		t.Errorf("legacy record must be re-probed first: %+v", h)
	}
	if !strings.Contains(out.Reply, "可能拦截探测（浏览器可打开）") || !strings.Contains(out.Reply, "分类说明") {
		t.Errorf("report wording: %s", out.Reply)
	}

	// 忽略检测：标记 Pixlr 后不再报死链
	if _, a := e.do("POST", "/panel/smart/inbox/dismiss", map[string]any{"items": []any{map[string]any{"kind": "linkignore", "itemId": 7}}}, nil); a.Code != 0 {
		t.Fatal(a.Raw)
	}
	_, a = e.do("GET", "/panel/smart/inbox", nil, nil)
	if strings.Contains(a.Raw, `"kind":"dead","itemId":7`) {
		t.Errorf("ignored site must leave the inbox: %s", a.Raw)
	}
	_, ra = e.chat("检测死链")
	out = r3Chat{}
	_ = json.Unmarshal(ra.Data, &out)
	if out.LinkReport == nil || out.LinkReport.DeadCount != 0 || out.LinkReport.IgnoredCount != 1 || !strings.Contains(out.Reply, "忽略检测 1 个") {
		t.Errorf("after ignore: %+v", out.LinkReport)
	}
	// 取消忽略
	e.do("POST", "/panel/smart/inbox/dismiss", map[string]any{"items": []any{map[string]any{"kind": "linkunignore", "itemId": 7}}}, nil)
	var n int64
	e.db.Model(&models.HkFinding{}).Where("user_id = 1 AND item_id = 7 AND kind IN ? AND status = 'dismissed'", []string{"linkignore", "dead"}).Count(&n)
	if n != 0 {
		t.Errorf("unignore must clear the mark")
	}
}
