package smart_test

// QA 第四轮回归用例：服务端执行确认卡、卡片外改动保护、直出删除/移动卡、文字确认防护、计数直出、回收站只看自己的。

import (
	"encoding/json"
	"strings"
	"testing"

	"sun-panel/api/api_v1/panel/aichat"
	"sun-panel/api/api_v1/panel/smart"
	"sun-panel/models"
)

type claimData struct {
	Changes  []map[string]any  `json:"changes"`
	Rejected []map[string]any  `json:"rejected"`
	Executed []aichat.ExecItem `json:"executed"`
	Status   string            `json:"status"`
}

func groupOf(t *testing.T, e *env) map[uint]int {
	t.Helper()
	var rows []models.ItemIcon
	e.db.Find(&rows)
	out := map[uint]int{}
	for _, r := range rows {
		out[r.ID] = r.ItemIconGroupId
	}
	return out
}

// D-5a：批量添加 3 个站，原有的站一个都不能换组；服务端执行，新站排在组尾
func TestR4BatchAddNoDisplacement(t *testing.T) {
	e := setup(t)
	before := groupOf(t, e)
	d, a := e.chat("在谷歌分组添加三个站",
		step{tool: "propose_changes", args: map[string]any{"summary": "添加三个站", "changes": []any{
			map[string]any{"op": "add", "url": "https://qa-r4-b1.example.com/", "title": "QA-R4-b1", "group_id": 10, "group_name": "谷歌"},
			map[string]any{"op": "add", "url": "https://qa-r4-b2.example.com/", "title": "QA-R4-b2", "group_id": 10, "group_name": "谷歌"},
			map[string]any{"op": "add", "url": "https://qa-r4-b3.example.com/", "title": "QA-R4-b3", "group_id": 10, "group_name": "谷歌"},
		}}}, step{text: "确认卡在下面。"})
	if a.Code != 0 || d.Proposal == nil || len(d.Proposal.Changes) != 3 {
		t.Fatalf("want a 3-item card: %s", a.Raw)
	}
	_, a = e.do("POST", "/panel/ai/proposal/"+d.Proposal.ID+"/claim", map[string]any{"indexes": []int{0, 1, 2}, "execute": true}, nil)
	if a.Code != 0 {
		t.Fatalf("claim: %s", a.Raw)
	}
	var cd claimData
	_ = json.Unmarshal(a.Data, &cd)
	if cd.Status != "done" || len(cd.Executed) != 3 {
		t.Fatalf("server must execute all 3: %s", a.Raw)
	}
	after := groupOf(t, e)
	for id, g := range before {
		if after[id] != g {
			t.Errorf("item %d moved %d -> %d (displacement!)", id, g, after[id])
		}
	}
	var added []models.ItemIcon
	e.db.Where("title LIKE ?", "QA-R4-b%").Order("id").Find(&added)
	if len(added) != 3 {
		t.Fatalf("want 3 added, got %d", len(added))
	}
	var maxOld int
	e.db.Model(&models.ItemIcon{}).Where("item_icon_group_id = 10 AND title NOT LIKE ?", "QA-R4-%").Select("MAX(sort)").Scan(&maxOld)
	for _, it := range added {
		if it.ItemIconGroupId != 10 || it.Sort <= maxOld || it.UserId != 1 {
			t.Errorf("bad new item %+v", it)
		}
	}
	// 再点一次确认（另一个标签页）：被拒，不会重复添加
	_, a = e.do("POST", "/panel/ai/proposal/"+d.Proposal.ID+"/claim", map[string]any{"execute": true}, nil)
	if a.Code == 0 || !strings.Contains(a.Msg, "已经处理过") {
		t.Errorf("second claim must be refused: %s", a.Raw)
	}
	var n int64
	e.db.Model(&models.ItemIcon{}).Where("title LIKE ?", "QA-R4-b%").Count(&n)
	if n != 3 {
		t.Errorf("duplicate adds: %d", n)
	}
	// 会话接口带出每条结果，刷新后 / 别的标签页都能显示 ✓
	_, a = e.do("GET", "/panel/ai/session/"+d.SessionID, nil, nil)
	if !strings.Contains(a.Raw, `"proposalResults"`) || !strings.Contains(a.Raw, `"proposalStatus":"done"`) {
		t.Errorf("session must carry results: %s", a.Raw)
	}
}

// D-9a：「删除今日头条」服务端直接出卡（0 次模型调用）；执行进回收站；撤销原样恢复
func TestR4DirectDeleteCardExecUndo(t *testing.T) {
	e := setup(t)
	d, a := e.chat("删除今日头条")
	if a.Code != 0 || d.Proposal == nil || e.llmCalls != 0 {
		t.Fatalf("direct delete card: calls=%d %s", e.llmCalls, a.Raw)
	}
	if len(d.Proposal.Changes) != 1 || d.Proposal.Changes[0].Op != "delete" || !strings.Contains(d.Reply, "确认卡") {
		t.Fatalf("bad card: %s", a.Raw)
	}
	if strings.Contains(d.Reply, "确认删除") {
		t.Errorf("must not ask for text confirmation: %q", d.Reply)
	}
	_, a = e.do("POST", "/panel/ai/proposal/"+d.Proposal.ID+"/claim", map[string]any{"execute": true}, nil)
	if a.Code != 0 {
		t.Fatal(a.Raw)
	}
	var alive int64
	e.db.Model(&models.ItemIcon{}).Where("id = 5").Count(&alive)
	if alive != 0 {
		t.Fatalf("今日头条 must be soft-deleted")
	}
	tr := smart.Trash(e.db, 1)
	if len(tr) != 1 || tr[0].ItemID != 5 {
		t.Fatalf("trash: %+v", tr)
	}
	_, a = e.do("POST", "/panel/ai/proposal/"+d.Proposal.ID+"/undo", map[string]any{}, nil)
	if a.Code != 0 {
		t.Fatalf("undo: %s", a.Raw)
	}
	e.db.Model(&models.ItemIcon{}).Where("id = 5 AND item_icon_group_id = 11").Count(&alive)
	if alive != 1 {
		t.Errorf("undo must restore the same row in its group")
	}
	if tr := smart.Trash(e.db, 1); len(tr) != 0 {
		t.Errorf("trash must be empty after undo: %+v", tr)
	}
	var cnt int64
	e.db.Model(&models.ItemIcon{}).Where("title = ?", "今日头条").Count(&cnt)
	if cnt != 1 {
		t.Errorf("undo must not create a copy: %d", cnt)
	}
}

func TestR4DirectMoveAndGuest(t *testing.T) {
	e := setup(t)
	d, a := e.chat("把 Pixlr 移到谷歌")
	if a.Code != 0 || d.Proposal == nil || e.llmCalls != 0 || d.Proposal.Changes[0].Op != "move" {
		t.Fatalf("direct move: %s", a.Raw)
	}
	// 名字对不上：交给模型
	e.chat("删除不存在的站XYZ", step{text: "没找到这个站。"})
	if e.llmCalls == 0 {
		t.Errorf("unknown name must go to the model")
	}
	e.guest = true
	d, a = e.chat("删除 今日头条")
	if d.Proposal != nil || e.llmCalls != 0 || !strings.Contains(d.Reply, "访客") {
		t.Errorf("guest must be refused without a card: %s", a.Raw)
	}
	var n int64
	e.db.Model(&models.ItemIcon{}).Where("id = 5").Count(&n)
	if n != 1 {
		t.Errorf("guest must not delete")
	}
}

// 模型让用户“回一句确认删除”：按幻觉卡处理，补一次 propose_changes；补不上就删掉那句话
func TestR4TextConfirmGuard(t *testing.T) {
	e := setup(t)
	d, _ := e.chat("Pixlr 不想要了，你处理下",
		step{text: "找到了：Pixlr，在「图片工具」分组。删除需要你确认，我现在没法弹出确认卡，你回一句“确认删除”我就执行。"},
		step{tool: "propose_changes", args: map[string]any{"summary": "删除 Pixlr", "changes": []any{map[string]any{"op": "delete", "item_id": 7}}}})
	if d.Proposal == nil {
		t.Fatalf("text-confirm reply must trigger card retry: %q", d.Reply)
	}
	d, _ = e.chat("Pixlr 不想要了，你处理下",
		step{text: "找到了 Pixlr。你回一句“确认删除”我就执行。"}, step{text: "嗯"})
	if d.Proposal != nil || strings.Contains(d.Reply, "确认删除") || !strings.Contains(d.Reply, "没有生成确认卡") {
		t.Errorf("text confirmation must be stripped and corrected: %q", d.Reply)
	}
}

// D3：计数直出，只列真实存在的网站分组；网页收藏单独说
func TestR4CountDirect(t *testing.T) {
	e := setup(t)
	d, _ := e.chat("我的面板有几个站")
	if e.llmCalls != 0 {
		t.Fatalf("count must be direct")
	}
	t.Log(d.Reply)
	for _, x := range []string{"共 9 个网站、4 个分组", "谷歌 2", "视频资讯 4", "图片工具 2", "私密 1", "1 个网页收藏"} {
		if !strings.Contains(d.Reply, x) {
			t.Errorf("missing %q in %q", x, d.Reply)
		}
	}
	if strings.Contains(d.Reply, "科技 ") {
		t.Errorf("webpage group must not be listed as a site group")
	}
	e.guest = true
	d, _ = e.chat("面板有多少个网站？")
	if strings.Contains(d.Reply, "私密") || !strings.Contains(d.Reply, "公开分组里共 8 个网站、3 个分组") {
		t.Errorf("guest count: %q", d.Reply)
	}
}

// 回收站：普通用户只看到、只恢复自己删的
func TestR4TrashOwnOnly(t *testing.T) {
	e := setup(t)
	g := models.ItemIconGroup{Title: "QA-UserGroup", GroupType: "website", UserId: 2}
	e.db.Create(&g)
	mine := models.ItemIcon{Title: "QA-UserSite", Url: "https://u.example.com", ItemIconGroupId: int(g.ID), UserId: 2}
	e.db.Create(&mine)
	if err := aichat.SoftDelete(e.db, 2, []aichat.TrashItem{{ID: int(mine.ID), Title: mine.Title, URL: mine.Url}}, "test"); err != nil {
		t.Fatal(err)
	}
	// 管理员删了自己的站
	if err := aichat.SoftDelete(e.db, 1, []aichat.TrashItem{{ID: 7, Title: "Pixlr", URL: "https://pixlr.com"}}, "test"); err != nil {
		t.Fatal(err)
	}
	// 一条记错了 user_id 的回收站记录（指向管理员的站）
	e.db.Create(&models.SmartTrash{UserId: 2, ItemId: 7, Title: "Pixlr", DeletedAtMs: 1 << 62})
	tr := smart.Trash(e.db, 2)
	if len(tr) != 1 || tr[0].ItemID != int(mine.ID) {
		t.Fatalf("user 2 must only see own trash: %+v", tr)
	}
	if n := smart.Restore(e.db, 2, []int{7}); n != 0 {
		t.Errorf("user 2 restored admin's site")
	}
	var alive int64
	e.db.Model(&models.ItemIcon{}).Where("id = 7").Count(&alive)
	if alive != 0 {
		t.Errorf("admin's site must stay deleted")
	}
	if tr := smart.Trash(e.db, 1); len(tr) != 1 || tr[0].ItemID != 7 {
		t.Errorf("admin trash: %+v", tr)
	}
	if n := smart.Restore(e.db, 2, []int{int(mine.ID)}); n != 1 {
		t.Errorf("user 2 must restore own site")
	}
}

// r5：恢复接口带回恢复后的站（含分组），首页可以立即放回
func TestR5RestoreReturnsItems(t *testing.T) {
	e := setup(t)
	if err := aichat.SoftDelete(e.db, 1, []aichat.TrashItem{{ID: 7, Title: "Pixlr", URL: "https://pixlr.com"}}, "test"); err != nil {
		t.Fatal(err)
	}
	_, a := e.do("POST", "/panel/smart/trash/restore", map[string]any{"ids": []int{7}}, nil)
	if a.Code != 0 || !strings.Contains(a.Raw, `"restored":1`) || !strings.Contains(a.Raw, `"itemIconGroupId":12`) || !strings.Contains(a.Raw, `"title":"Pixlr"`) {
		t.Errorf("restore must return the item: %s", a.Raw)
	}
}
