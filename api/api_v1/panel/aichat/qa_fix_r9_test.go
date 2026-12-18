package aichat

import "testing"

// 2026-12-18 jin 实测 r11：健康报告说 12 个分组、开场白说 8 个（口径不一致）；
// 缺图标 14 个没归到整理。修：分组数统一 NavStats 导航口径；整理卡带 fill_icon。
func TestOrganizeIncludesFillIcon(t *testing.T) {
	d := testPanel() // 4 导航组 + 1 网页收藏组；站均无图标
	if got := d.NavStats().Groups; got != 4 {
		t.Fatalf("NavStats groups=%d want 4 (not %d incl webpage)", got, len(d.Groups))
	}
	changes, st := PlanOrganize(d, nil)
	icons := 0
	for _, c := range changes {
		if m, _ := c.(map[string]any); m["op"] == "fill_icon" {
			icons++
		}
	}
	// 导航站 3 个（网页收藏里的不算），全部缺图标
	if icons != 3 || st["noIcon"] != 3 {
		t.Fatalf("fill_icon=%d st=%v changes=%v", icons, st, changes)
	}
	if len(changes) > LimitMaxChanges {
		t.Fatalf("changes %d over card limit %d", len(changes), LimitMaxChanges)
	}
	// 校验层：缺图标的接受并出人话，已有图标的拒绝
	acc, rej := ValidateChanges([]any{
		map[string]any{"op": "fill_icon", "item_id": float64(1)},
	}, ValidateCtx{Data: d})
	if len(acc) != 1 || len(rej) != 0 || DescribeChange(acc[0]) != "给《Youtube》补图标" {
		t.Fatalf("validate fill_icon acc=%+v rej=%+v", acc, rej)
	}
	d.Items[0].IconJSON = `{"itemType":2,"src":"/uploads/x.png"}`
	d.ItemByID[1] = d.Items[0]
	acc, rej = ValidateChanges([]any{
		map[string]any{"op": "fill_icon", "item_id": float64(1)},
	}, ValidateCtx{Data: d})
	if len(acc) != 0 || len(rej) != 1 {
		t.Fatalf("has-icon must reject acc=%+v rej=%+v", acc, rej)
	}
	// 污染轮不接受 fill_icon（与 delete/move/edit 同级）
	d.Items[0].IconJSON = ""
	d.ItemByID[1] = d.Items[0]
	acc, rej = ValidateChanges([]any{
		map[string]any{"op": "fill_icon", "item_id": float64(1)},
	}, ValidateCtx{Data: d, Tainted: true})
	if len(acc) != 0 || len(rej) != 1 {
		t.Fatalf("tainted fill_icon must reject acc=%+v rej=%+v", acc, rej)
	}
}
