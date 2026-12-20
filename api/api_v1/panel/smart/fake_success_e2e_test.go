package smart_test

// 2026-12-20「假成功 / 乱说」回归（本地 Go 版）。每条都含负路径：做不到必须 ✗，且数据库不能被改。

import (
	"encoding/json"
	"strings"
	"testing"

	"sun-panel/api/api_v1/panel/aichat"
	"sun-panel/models"
)

type execOut struct {
	Executed []aichat.ExecItem `json:"executed"`
	Rejected []aichat.Rejected `json:"rejected"`
	Status   string            `json:"status"`
}

func stubIcons(t *testing.T, src string, exists bool) {
	t.Helper()
	pf, pe := aichat.SiteIconFetcher, aichat.LocalIconExists
	aichat.SiteIconFetcher = func(int, string) (string, error) { return src, nil }
	aichat.LocalIconExists = func(string) bool { return exists }
	t.Cleanup(func() { aichat.SiteIconFetcher, aichat.LocalIconExists = pf, pe })
}

// 给 Muse（id 10）准备一些「别的字段」：补图标只能改 icon_json，这些必须原样
func museExtras(t *testing.T, e *env) {
	e.db.Model(&models.ItemIcon{}).Where("id = 10").Updates(map[string]any{
		"icon_json": "", "lan_url": "http://192.168.1.9:8080", "note": "备注X", "open_method": 2, "pinned": true,
		"extra_links_json": `[{"t":"a"}]`, "url_title": "Muse 官网"})
}

func fillIconCard(t *testing.T, e *env) string {
	d, a := e.chat("给 Muse 补图标",
		step{tool: "propose_changes", args: map[string]any{"summary": "补图标", "changes": []any{map[string]any{"op": "fill_icon", "item_id": 10}}}},
		step{text: "好"})
	if a.Code != 0 || d.Proposal == nil || len(d.Proposal.Changes) != 1 || d.Proposal.Changes[0].Op != "fill_icon" {
		t.Fatalf("no fill_icon card: %s", a.Raw)
	}
	return d.Proposal.ID
}

func claimExec(t *testing.T, e *env, pid string) (execOut, apiResp) {
	_, a := e.do("POST", "/panel/ai/proposal/"+pid+"/claim", map[string]any{"execute": true}, nil)
	var out execOut
	_ = json.Unmarshal(a.Data, &out)
	return out, a
}

func TestFakeSuccess_FillIconServerExecVerifyUndo(t *testing.T) {
	e := setup(t)
	museExtras(t, e)
	stubIcons(t, "/uploads/site-icon/u1/site--muse--abc.png", true)
	pid := fillIconCard(t, e)
	out, a := claimExec(t, e, pid)
	if a.Code != 0 || len(out.Executed) != 1 || !out.Executed[0].OK || out.Status != "done" {
		t.Fatalf("fill_icon should be executed+verified by server: %s", a.Raw)
	}
	if !strings.Contains(out.Executed[0].IconJSON, "/uploads/site-icon/u1/site--muse--abc.png") {
		t.Fatalf("result must carry the new icon for instant display: %+v", out.Executed[0])
	}
	var it models.ItemIcon
	e.db.First(&it, 10)
	if !strings.Contains(it.IconJson, `"src":"/uploads/site-icon/u1/site--muse--abc.png"`) || !strings.Contains(it.IconJson, `"itemType":2`) {
		t.Fatalf("icon not written: %s", it.IconJson)
	}
	if it.Title != "Muse" || it.Url != "https://muse.example.com" || it.LanUrl != "http://192.168.1.9:8080" || it.Note != "备注X" ||
		it.OpenMethod != 2 || !it.Pinned || it.ExtraLinksJson != `[{"t":"a"}]` || it.UrlTitle != "Muse 官网" || it.Description != "智能创意设计工具" {
		t.Fatalf("fill_icon must only touch icon_json: %+v", it)
	}
	// 撤销：恢复快照（空图标），回读核对后才标已撤销
	_, a = e.do("POST", "/panel/ai/proposal/"+pid+"/undo", nil, nil)
	if a.Code != 0 || !strings.Contains(a.Raw, `"undone":true`) {
		t.Fatalf("undo: %s", a.Raw)
	}
	e.db.First(&it, 10)
	if it.IconJson != "" || it.LanUrl != "http://192.168.1.9:8080" || it.Note != "备注X" {
		t.Fatalf("undo must restore only the icon snapshot: %+v", it)
	}
}

func TestFakeSuccess_FillIconNotFoundIsFailure(t *testing.T) {
	cases := []struct {
		name, src string
		exists    bool
		want      string
	}{
		{"没抓到", "", true, "这个站没找到图标"},
		{"外链不算", "https://www.google.com/s2/favicons?domain=muse.example.com", true, "外链"},
		{"没落盘", "/uploads/site-icon/u1/x.png", false, "没有落盘"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := setup(t)
			museExtras(t, e)
			stubIcons(t, c.src, c.exists)
			pid := fillIconCard(t, e)
			out, a := claimExec(t, e, pid)
			if a.Code != 0 || len(out.Executed) != 1 || out.Executed[0].OK || !strings.Contains(out.Executed[0].Error, c.want) || out.Status != "failed" {
				t.Fatalf("must be ✗ %q: %s", c.want, a.Raw)
			}
			var it models.ItemIcon
			e.db.First(&it, 10)
			if it.IconJson != "" { // 不许退回文字图标冒充
				t.Fatalf("icon must stay untouched, got %s", it.IconJson)
			}
		})
	}
}

func TestFakeSuccess_UnknownOpAndNoFetcher(t *testing.T) {
	e := setup(t)
	// 不认识的操作：ExecuteChanges 明确 ✗，不写库
	res, err := aichat.ExecuteChanges(e.db, 1, []aichat.PublicChange{{Index: 0, Change: aichat.Change{Op: "frobnicate", ItemID: 10}}})
	if err != nil || len(res) != 1 || res[0].OK || !strings.Contains(res[0].Error, "不认识的操作") {
		t.Fatalf("unknown op must be ✗: %+v %v", res, err)
	}
	// 没接上图标抓取：✗，不是 ✓
	pf := aichat.SiteIconFetcher
	aichat.SiteIconFetcher = nil
	t.Cleanup(func() { aichat.SiteIconFetcher = pf })
	museExtras(t, e)
	res, _ = aichat.ExecuteChanges(e.db, 1, []aichat.PublicChange{{Index: 0, Change: aichat.Change{Op: "fill_icon", ItemID: 10}}})
	if len(res) != 1 || res[0].OK {
		t.Fatalf("fill_icon without fetcher must be ✗: %+v", res)
	}
	// VerifyExec 对不认识的操作永远不通过
	d, _ := aichat.LoadPanel(e.db, 1, false)
	if why := aichat.VerifyExec(d, nil, aichat.Change{Op: "frobnicate"}, aichat.ExecItem{OK: true}); why == "" {
		t.Fatal("VerifyExec must reject unknown op")
	}
}

func TestFakeSuccess_EditOnlyChangesItsColumns(t *testing.T) {
	e := setup(t)
	museExtras(t, e)
	d, a := e.chat("把 Muse 改名为 Muse 设计",
		step{tool: "propose_changes", args: map[string]any{"summary": "改名", "changes": []any{map[string]any{"op": "edit", "item_id": 10, "title": "Muse 设计"}}}},
		step{text: "好"})
	if d.Proposal == nil {
		t.Fatalf("no card: %s", a.Raw)
	}
	out, a := claimExec(t, e, d.Proposal.ID)
	if len(out.Executed) != 1 || !out.Executed[0].OK {
		t.Fatalf("edit: %s", a.Raw)
	}
	var it models.ItemIcon
	e.db.First(&it, 10)
	if it.Title != "Muse 设计" || it.LanUrl != "http://192.168.1.9:8080" || it.Note != "备注X" || it.OpenMethod != 2 || !it.Pinned || it.UrlTitle != "Muse 官网" {
		t.Fatalf("edit must not wipe other columns: %+v", it)
	}
}

func TestFakeSuccess_UndoFailureIsReported(t *testing.T) {
	e := setup(t)
	d, a := e.chat("把 Pixlr 删了",
		step{tool: "propose_changes", args: map[string]any{"summary": "删", "changes": []any{map[string]any{"op": "move", "item_id": 7, "group_id": 11}}}},
		step{text: "好"})
	if d.Proposal == nil {
		t.Fatalf("no card: %s", a.Raw)
	}
	if out, a := claimExec(t, e, d.Proposal.ID); len(out.Executed) != 1 || !out.Executed[0].OK {
		t.Fatalf("move: %s", a.Raw)
	}
	// 执行后站被别处删掉了：撤销移动不可能成功，必须说清楚，不能标“已撤销”
	e.db.Unscoped().Delete(&models.ItemIcon{}, 7)
	_, a = e.do("POST", "/panel/ai/proposal/"+d.Proposal.ID+"/undo", nil, nil)
	if strings.Contains(a.Raw, `"undone":true`) || !strings.Contains(a.Raw, "undoError") {
		t.Fatalf("undo of vanished item must report failure: %s", a.Raw)
	}
}

func TestFakeSuccess_ResultVerifiesEveryOp(t *testing.T) {
	e := setup(t)
	// 有站缺描述：前端报「批量补描述 ✓」也要按数据库核对成 ✗（部分成功不算成功）
	e.db.Model(&models.ItemIcon{}).Where("id = 10").Update("description", "")
	d, a := e.chat("帮我补描述",
		step{tool: "propose_changes", args: map[string]any{"summary": "补描述", "changes": []any{map[string]any{"op": "batch_fill"}}}},
		step{text: "好"})
	if d.Proposal == nil {
		t.Fatalf("no card: %s", a.Raw)
	}
	pid := d.Proposal.ID
	out, a := claimExec(t, e, pid)
	if a.Code != 0 || out.Status != "executing" {
		t.Fatalf("batch_fill stays for front: %s", a.Raw)
	}
	_, a = e.do("POST", "/panel/ai/proposal/"+pid+"/result", map[string]any{"results": []any{map[string]any{"index": 0, "ok": true}}}, nil)
	if a.Code != 0 {
		t.Fatal(a.Raw)
	}
	var p models.AiProposal
	e.db.First(&p, "id = ?", pid)
	if p.Status != "failed" || !strings.Contains(p.Results, "没有描述") {
		t.Fatalf("front-claimed batch_fill must be verified ✗: %s %s", p.Status, p.Results)
	}
}

func TestFakeSuccess_ServerResultsCannotBeOverwrittenByFront(t *testing.T) {
	e := setup(t)
	museExtras(t, e)
	stubIcons(t, "", true) // 抓不到 → 服务端 ✗
	pid := fillIconCard(t, e)
	claimExec(t, e, pid)
	// 旧前端/伪造回报：说成功、说已撤销——都不能改服务端核对过的结果
	e.do("POST", "/panel/ai/proposal/"+pid+"/result", map[string]any{"results": []any{map[string]any{"index": 0, "ok": true, "undone": true}}}, nil)
	var p models.AiProposal
	e.db.First(&p, "id = ?", pid)
	if p.Status == "done" || strings.Contains(p.Results, `"ok":true`) || strings.Contains(p.Results, `"undone":true`) {
		t.Fatalf("front must not overwrite server-verified ✗: %s %s", p.Status, p.Results)
	}
}

func TestFakeSuccess_DoneClaimWithoutCard(t *testing.T) {
	e := setup(t)
	// 用户要删，模型没出卡却说“已删除”：删掉那句，注明面板没改
	d, a := e.chat("Muse 这个站帮我处理一下吧", step{text: "已经帮你把 Muse 删除了。"}, step{text: "已经帮你把 Muse 删除了。"})
	if a.Code != 0 {
		t.Fatal(a.Raw)
	}
	if strings.Contains(d.Reply, "删除了") || !strings.Contains(d.Reply, "面板没有") {
		t.Fatalf("done-claim without execution must be removed: %q", d.Reply)
	}
	var n int64
	e.db.Model(&models.ItemIcon{}).Where("id = 10").Count(&n)
	if n != 1 {
		t.Fatal("Muse must still exist")
	}
}
