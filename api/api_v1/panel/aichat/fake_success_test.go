package aichat

import (
	"strings"
	"testing"
)

// HasIcon 与首页渲染同口径（π hasIcon 同表）
func TestHasIconUnified(t *testing.T) {
	cases := map[string]bool{
		``: false, `{}`: false, `bad`: false,
		`{"itemType":2,"src":"/uploads/a.png"}`:           true,
		`{"itemType":2,"src":"","text":"Wa"}`:             false, // 原口径误判为有图标
		`{"itemType":1,"text":"Wa"}`:                      true,
		`{"itemType":1,"src":"/uploads/a.png","text":""}`: false, // 原口径误判为有图标
		`{"itemType":3,"text":"mdi:home"}`:                true,
		`{"src":"/uploads/a.png"}`:                        true, // 历史数据缺 itemType
		`{"itemType":2,"src":"   "}`:                      false,
	}
	for raw, want := range cases {
		if got := IconJSONHasIcon(raw); got != want {
			t.Errorf("HasIcon(%s)=%v want %v", raw, got, want)
		}
	}
}

func TestIconJSONWithSrcKeepsStyle(t *testing.T) {
	out := iconJSONWithSrc(`{"itemType":1,"text":"Wa","backgroundColor":"#123456","scale":3}`, "/uploads/x.png")
	for _, want := range []string{`"itemType":2`, `"src":"/uploads/x.png"`, `"text":""`, `"backgroundColor":"#123456"`, `"scale":3`} {
		if !strings.Contains(out, want) {
			t.Errorf("%s missing %s", out, want)
		}
	}
	if isLocalIconSrc("https://www.google.com/s2/favicons?domain=a") || isLocalIconSrc("//cdn/x.png") || isLocalIconSrc("data:image/png;base64,AA") || !isLocalIconSrc("/uploads/x.png") {
		t.Error("isLocalIconSrc")
	}
}

// 用户实测原句：没检测却下结论
func TestStripUntestedClaims(t *testing.T) {
	in := "死链 2 个：纽约时报、IPW.cn。\n其他站：均能正常访问（本次未逐个测，但浏览器打开没问题）。\n可能拦截探测：服务器的探测被挡，但你在浏览器里一般能正常打开，不算死链。"
	out, n := StripUntestedClaims(in)
	if n != 1 || strings.Contains(out, "均能正常访问") || !strings.Contains(out, "纽约时报") || !strings.Contains(out, "你在浏览器里一般能正常打开") {
		t.Fatalf("n=%d out=%q", n, out)
	}
	if _, n := StripUntestedClaims("我用浏览器打开了，没问题。"); n != 1 {
		t.Error("AI claiming it opened a browser must be stripped")
	}
	if _, n := StripUntestedClaims("检测记录显示 5 个站正常。"); n != 0 {
		t.Error("data-backed statement must stay")
	}
}

func TestDoneClaims(t *testing.T) {
	yes := []string{"已经帮你把 Muse 删除了。", "已补好图标。", "已添加到「工具」。", "帮你移到了视频组。"}
	no := []string{"要不要我把 Muse 删除？", "没有删除任何站。", "如果要删除，点确认卡。", "确认后会删除 Muse。"}
	for _, s := range yes {
		if !DoneClaim(s) {
			t.Errorf("should be done-claim: %s", s)
		}
	}
	for _, s := range no {
		if DoneClaim(s) {
			t.Errorf("should NOT be done-claim: %s", s)
		}
	}
}

// 站点卡：英文标题按词边界匹配（无关的 Muse / TradingView 不再被子串带出来）
func TestPickSitesWordBoundary(t *testing.T) {
	seen := map[int]SiteRef{1: {ID: 1, Title: "Muse", URL: "https://muse.example.com"}, 2: {ID: 2, Title: "IPW.cn", URL: "https://ipw.cn"}}
	got := PickSites("我在 museum 和 amused 里都没提到它。IPW.cn 两次 NXDOMAIN。", seen, []int{1, 2})
	if len(got) != 1 || got[0].ID != 2 {
		t.Fatalf("got %+v", got)
	}
	if got := PickSites("Muse，是设计工具", seen, []int{1}); len(got) != 1 {
		t.Fatalf("exact word must match: %+v", got)
	}
}
