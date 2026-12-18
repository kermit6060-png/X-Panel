package aichat

import (
	"strings"
	"testing"
)

func TestV341RefsFalsePositives(t *testing.T) {
	list := []MetaSite{{ID: 1, Title: "A站"}, {ID: 2, Title: "B站"}}
	one := []MetaSite{{ID: 9, Title: "Netflix"}}
	for _, s := range []string{"我第一次用", "把 X 移到第一个分组", "第2页", "第三天", "那个新闻是哪来的", "把这个站 https://x.example.com 加到 QA", "把这几个 https://x.example.com https://y.example.com 加到 QA"} {
		out, used, _ := ResolveRefsCtx(s, list, one)
		if len(used) != 0 || out != s {
			t.Errorf("%q must not resolve: %q %v", s, out, used)
		}
	}
	for s, want := range map[string]string{"第二个是做什么的": "《B站》", "删除第1个": "《A站》", "它好用吗": "《Netflix》", "那个是什么": "《Netflix》"} {
		out, _, _ := ResolveRefsCtx(s, list, one)
		if !strings.Contains(out, want) {
			t.Errorf("%q → %q, want %s", s, out, want)
		}
	}
}

func TestV341StopAndCorrection(t *testing.T) {
	for _, s := range []string{"停", "算了", "不对", "算了吧", "先停一下", "是我记错了，人不明白吗", "不用了。"} {
		if !IsStopOrCorrection(s) {
			t.Errorf("want stop: %q", s)
		}
	}
	for _, s := range []string{"不对，我说的是 B", "算了，删除 A", "停车场网站有哪些", "暂停一下的站", "不是这个，是第二个"} {
		if IsStopOrCorrection(s) {
			t.Errorf("not a pure stop: %q", s)
		}
	}
	if r, ok := SplitCorrection("不对，我说的是 B"); !ok || r != "我说的是 B" {
		t.Errorf("split: %q %v", r, ok)
	}
	if _, ok := SplitCorrection("不对"); ok {
		t.Errorf("bare 不对 is a stop, not a split")
	}
}

func TestV341GroupForWrite(t *testing.T) {
	d := v34Panel()
	if id, note, ask := ResolveGroupForWrite(d, "网络工具"); id != 6 || note != "" || ask != "" {
		t.Errorf("exact: %d %q %q", id, note, ask)
	}
	if id, _, ask := ResolveGroupForWrite(d, "工具"); id != 0 || !strings.Contains(ask, "网络工具") || !strings.Contains(ask, "服务应用") {
		t.Errorf("close candidates must ask: %d %q", id, ask)
	}
	if id, note, _ := ResolveGroupForWrite(d, "人工智能"); id != 1 || note != "" {
		t.Errorf("synonym is sure: %d %q", id, note)
	}
	if id, note, _ := ResolveGroupForWrite(d, "资源"); id != 4 || !strings.Contains(note, "资源下载") {
		t.Errorf("partial must be explained: %d %q", id, note)
	}
	if id, _, ask := ResolveGroupForWrite(d, "完全没有"); id != 0 || ask != "" {
		t.Errorf("none: %d %q", id, ask)
	}
}

func TestV341HealthAndNotFound(t *testing.T) {
	if IsHealthIntent("有哪些体检预约网站") || IsHealthIntent("健康检查网站推荐") || !IsHealthIntent("收藏体检") || !IsHealthIntent("给我体检一下") {
		t.Errorf("health intent")
	}
	d := v34Panel()
	if r, ok := NotFoundDelete(d, "删除 Netflx"); !ok || !strings.Contains(r, "Netflix") {
		t.Errorf("near miss must list candidates: %q %v", r, ok)
	}
	if _, ok := NotFoundDelete(d, "删除 Netflix"); ok {
		t.Errorf("existing site is not not-found")
	}
	if _, ok := NotFoundDelete(d, "删掉一些没用的"); ok {
		t.Errorf("generic delete is not a name")
	}
	if _, ok := NotFoundDelete(d, "删除第二个"); ok {
		t.Errorf("reference is not a name")
	}
}

func TestV341RepairRejectsTypoID(t *testing.T) {
	d := v34Panel()
	it := d.ItemByID[14] // Netflix
	title := "Netflxx"
	c := Change{Op: "delete", ItemID: 14, Title: &title}
	if _, reason := repairItemID(d, &c, it, true); reason == "" {
		t.Errorf("a typo-close title must not confirm the model's id")
	}
}

func TestV341FallbackNoNoiseOnWrites(t *testing.T) {
	r := DeterministicFallback(nil, "删除第二个", "模型响应超时")
	if !strings.Contains(r, "面板没有任何改动") || strings.Contains(r, "可能是这些") {
		t.Errorf("write fallback: %q", r)
	}
}
