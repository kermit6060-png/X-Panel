package aichat

import (
	"fmt"
	"strings"
	"testing"
)

// 2026-12-19 jin 实测（本地 v3.6 + GLM）：整理卡建议把谷歌站挪走，jin 纠正
// 「我特意开了一个谷歌专组，我平时用谷歌比较多」，回答逐条列 105 个缺描述站、
// id 一路编下去（#374/#375…同两个站名交替重复）刷屏。
// 修：纠正句服务端认出保留组并重算整理（该组不动、缺描述只一条 batch_fill）；
// 模型回答的「#编号 站名」名单加护栏（编 id/对不上/重复/超 20 行收起）。
func TestKeepGroupCorrection(t *testing.T) {
	d := testPanel() // Youtube 在「谷歌」(3)，整理本会建议挪到「视频」(4)
	keep, ok := ParseKeepGroupCorrection(d, "我特意开了一个谷歌专组，我平时用谷歌比较多")
	if !ok || keep.ID != 3 {
		t.Fatalf("parse keep: %+v ok=%v", keep, ok)
	}
	for _, s := range []string{"谷歌组有哪些站", "把 Youtube 移到视频组", "帮我整理"} {
		if _, ok := ParseKeepGroupCorrection(d, s); ok {
			t.Errorf("should not be keep correction: %s", s)
		}
	}
	changes, _ := planOrganize(d, nil, map[int]bool{3: true})
	for _, c := range changes {
		m, _ := c.(map[string]any)
		if m["op"] == "move" {
			t.Errorf("keep group must not move: %v", changes)
		}
	}
	// 不保留时照旧建议挪走（对照组，证明保留逻辑真的生效）
	changes, _ = PlanOrganize(d, nil)
	found := false
	for _, c := range changes {
		if m, _ := c.(map[string]any); m["op"] == "move" {
			found = true
		}
	}
	if !found {
		t.Errorf("baseline organize should still propose move: %v", changes)
	}
}

func TestCapIDListLines(t *testing.T) {
	d := testPanel()
	var b strings.Builder
	b.WriteString("补描述（105 个站）\n")
	for i := 0; i < 60; i++ {
		// 复刻实测：真 id 混着编的 id、同站名交替重复
		fmt.Fprintf(&b, "#%d Youtube（分组「谷歌」#3）\n", 374+i*2)
		fmt.Fprintf(&b, "#%d 财新（分组「经济」#1）\n", 375+i*2)
	}
	b.WriteString("#1 Youtube（分组「谷歌」#3）\n")
	out := CapIDListLines(b.String(), d)
	if strings.Count(out, "#374") != 0 || strings.Count(out, "Youtube") != 1 {
		t.Errorf("invented ids must go, real one kept once:\n%s", out)
	}
	if !strings.Contains(out, "已收起") {
		t.Errorf("must note collapsed lines:\n%s", out)
	}
	// 正常短名单不动
	good := "找到：\n#1 Youtube（分组「谷歌」#3）\n#2 财新（分组「经济」#1）"
	if CapIDListLines(good, d) != good {
		t.Errorf("good list changed")
	}
}
