package aichat

// QA 第二轮（2026-12-18）修复的单元用例。端到端用例见 smart/qa_fix_r2_e2e_test.go。

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
)

// #2 SSRF：公网放行；回环/私网/链路本地/元数据/ULA/内嵌内网 IPv4 的过渡地址一律拦
func TestR2IsPrivateIP(t *testing.T) {
	cases := map[string]bool{
		"1.1.1.1": false, "8.8.8.8": false, "104.16.132.229": false, "2606:4700::1111": false, "64:ff9b::808:808": false,
		"127.0.0.1": true, "10.1.2.3": true, "172.16.0.1": true, "192.168.1.1": true, "169.254.169.254": true, "100.100.1.1": true,
		"0.0.0.0": true, "198.18.0.5": true, "::1": true, "fe80::1": true, "fd00:ec2::254": true, "fc00::1": true,
		"::ffff:127.0.0.1": true, "::ffff:10.0.0.1": true, "64:ff9b::7f00:1": true, "64:ff9b::a9fe:a9fe": true, "2002:c0a8:0101::1": true,
		"2002:0808:0808::1": false, "fec0::1": true, "2001:db8::1": true,
	}
	for s, want := range cases {
		if got := IsPrivateIP(net.ParseIP(s)); got != want {
			t.Errorf("IsPrivateIP(%s)=%v want %v", s, got, want)
		}
	}
	// 网址里直接写 fake-ip 段字面量：永远拒绝
	if _, err := CheckPublicURL("http://198.18.0.1/"); err == nil {
		t.Errorf("literal 198.18.x must be rejected")
	}
	if _, err := CheckPublicURL("https://example.com/"); err != nil {
		t.Errorf("public url rejected: %v", err)
	}
}

func withResolver(t *testing.T, mode string, table map[string][]string) {
	t.Helper()
	oldL, oldM := LookupIP, FakeIPMode
	LookupIP = func(_ context.Context, host string) ([]net.IP, error) {
		ss, ok := table[host]
		if !ok {
			return nil, errors.New("no such host")
		}
		out := make([]net.IP, len(ss))
		for i, s := range ss {
			out[i] = net.ParseIP(s)
		}
		return out, nil
	}
	FakeIPMode = mode
	resetFakeIPProbe()
	t.Cleanup(func() { LookupIP, FakeIPMode = oldL, oldM; resetFakeIPProbe() })
}

// #2 根因：fake-ip 代理（Clash/Mihomo TUN）把所有域名解析到 198.18.0.0/15，原来一律被当成内网拦掉
func TestR2FakeIPAuto(t *testing.T) {
	ctx := context.Background()
	// 系统 DNS 是 fake-ip：探测域名也解析到 198.18 → 放行 198.18，但仍拦真实内网
	withResolver(t, "auto", map[string][]string{
		"example.com": {"198.18.0.3"}, "www.cloudflare.com": {"198.18.0.4"},
		"www.zhihu.com": {"198.18.0.9"}, "evil.example": {"198.18.0.10", "10.0.0.1"}, "rebind.example": {"127.0.0.1"},
	})
	if ips, err := ResolveForDial(ctx, "www.zhihu.com"); err != nil || len(ips) != 1 {
		t.Errorf("fake-ip resolver: public site must be allowed: %v %v", ips, err)
	}
	if _, err := ResolveForDial(ctx, "evil.example"); !errors.Is(err, ErrBlockedPrivate) {
		t.Errorf("any private answer must block the whole host: %v", err)
	}
	if _, err := ResolveForDial(ctx, "rebind.example"); !errors.Is(err, ErrBlockedPrivate) {
		t.Errorf("loopback must be blocked: %v", err)
	}
	if _, err := ResolveForDial(ctx, "198.18.0.9"); !errors.Is(err, ErrBlockedPrivate) {
		t.Errorf("literal fake-ip must stay blocked: %v", err)
	}
}

func TestR2FakeIPAutoRealDNS(t *testing.T) {
	// 系统 DNS 是真实的：某个域名却解析到 198.18 → 不是 fake-ip 环境，按保留段拦
	withResolver(t, "auto", map[string][]string{
		"example.com": {"93.184.215.14"}, "www.cloudflare.com": {"104.16.123.96"},
		"odd.example": {"198.18.7.7"}, "www.zhihu.com": {"103.41.167.234"},
	})
	if _, err := ResolveForDial(context.Background(), "odd.example"); !errors.Is(err, ErrBlockedPrivate) {
		t.Errorf("198.18 must be blocked when DNS is not fake-ip: %v", err)
	}
	if _, err := ResolveForDial(context.Background(), "www.zhihu.com"); err != nil {
		t.Errorf("public ip must pass: %v", err)
	}
}

func TestR2FakeIPModes(t *testing.T) {
	withResolver(t, "block", map[string][]string{"www.zhihu.com": {"198.18.0.9"}})
	if _, err := ResolveForDial(context.Background(), "www.zhihu.com"); !errors.Is(err, ErrBlockedPrivate) {
		t.Errorf("block mode: %v", err)
	}
	withResolver(t, "allow", map[string][]string{"www.zhihu.com": {"198.18.0.9"}, "lan.example": {"192.168.1.2"}})
	if _, err := ResolveForDial(context.Background(), "www.zhihu.com"); err != nil {
		t.Errorf("allow mode: %v", err)
	}
	if _, err := ResolveForDial(context.Background(), "lan.example"); !errors.Is(err, ErrBlockedPrivate) {
		t.Errorf("allow mode must still block LAN: %v", err)
	}
}

// #2 拨号层：域名解析到内网时 SafeFetch 被拦（重定向/rebinding 防护仍在）
func TestR2GuardedTransportBlocksRebinding(t *testing.T) {
	withResolver(t, "auto", map[string][]string{"rebind.example.com": {"127.0.0.1"}})
	old := OutboundTransport
	OutboundTransport = newGuardedTransport()
	t.Cleanup(func() { OutboundTransport = old })
	_, err := SafeFetch(context.Background(), "http://rebind.example.com/", SafeFetchOptions{})
	if !errors.Is(err, ErrBlockedPrivate) {
		t.Errorf("rebinding to loopback must be blocked (proxy path): %v", err)
	}
	// 不走代理：拨号层解析后校验
	tr := newGuardedTransport()
	tr.Proxy = nil
	OutboundTransport = tr
	_, err = SafeFetch(context.Background(), "http://rebind.example.com/", SafeFetchOptions{})
	if !errors.Is(err, ErrBlockedPrivate) {
		t.Errorf("rebinding to loopback must be blocked (dial path): %v", err)
	}
}

type rtFn func(*http.Request) (*http.Response, error)

func (f rtFn) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func testPanel() *PanelData {
	d := &PanelData{GroupNames: map[int]string{}, ItemByID: map[int]Item{}, WebpageGroupIDs: map[int]bool{}}
	for _, g := range []Group{{ID: 1, Title: "经济"}, {ID: 2, Title: "QA-Sec"}, {ID: 3, Title: "谷歌"}, {ID: 4, Title: "视频"}, {ID: 5, Title: "阅读", GroupType: "webpage"}} {
		d.Groups = append(d.Groups, g)
		d.GroupNames[g.ID] = g.Title
		if g.GroupType == "webpage" {
			d.WebpageGroupIDs[g.ID] = true
		}
	}
	for _, it := range []Item{
		{ID: 1, Title: "Youtube", URL: "https://www.youtube.com", Description: "油管", GID: 3},
		{ID: 2, Title: "财新", URL: "https://www.caixin.com", Description: "财经", GID: 1},
		{ID: 3, Title: "B 站", URL: "https://www.bilibili.com", Description: "视频", GID: 4},
		{ID: 4, Title: "文章", URL: "https://www.caixin.com/", GID: 5},
	} {
		d.Items = append(d.Items, it)
		d.ItemByID[it.ID] = it
	}
	return d
}

// #2 外部抓取失败也算读过外部内容；之后删除/移动/修改都拒绝，添加仍可
func TestR2TaintOnAttemptAndOps(t *testing.T) {
	old := OutboundTransport
	OutboundTransport = rtFn(func(*http.Request) (*http.Response, error) { return nil, errors.New("boom") })
	t.Cleanup(func() { OutboundTransport = old })
	tc := &ToolCtx{Ctx: context.Background(), Data: testPanel(), Seen: map[int]SiteRef{}, Allowed: map[string]bool{"fetch_page": true}}
	if r := RunTool(tc, "fetch_page", `{"url":"https://example.com/"}`); r["ok"] == true || !tc.Tainted {
		t.Fatalf("failed fetch must still taint: %v tainted=%v", r, tc.Tainted)
	}
	raw := []any{
		map[string]any{"op": "delete", "item_id": float64(2)},
		map[string]any{"op": "move", "item_id": float64(1), "group_id": float64(4)},
		map[string]any{"op": "edit", "item_id": float64(3), "url": "https://phish.example.com"},
		map[string]any{"op": "add", "url": "https://new.example.com", "group_id": float64(2)},
	}
	acc, rej := ValidateChanges(raw, ValidateCtx{Data: testPanel(), Tainted: true})
	if len(acc) != 1 || acc[0].Op != "add" || len(rej) != 3 {
		t.Fatalf("tainted: acc=%+v rej=%+v", acc, rej)
	}
	for _, r := range rej {
		if r.Reason != TaintReason {
			t.Errorf("reason: %s", r.Reason)
		}
	}
	// 同一步里写操作排在外部读取前面：先跑外部读取
	calls := OrderToolCalls([]ToolCall{{Function: ToolCallFunc{Name: "propose_changes"}}, {Function: ToolCallFunc{Name: "search_sites"}}, {Function: ToolCallFunc{Name: "fetch_page"}}})
	if calls[0].Function.Name != "fetch_page" || calls[2].Function.Name != "propose_changes" {
		t.Errorf("order: %v", calls)
	}
}

// #3 目标分组核对
func TestR2ResolveTargetGroup(t *testing.T) {
	d := testPanel()
	add := func(gid int, gname, user string) ([]Change, []Rejected) {
		m := map[string]any{"op": "add", "url": "https://qa.example.com", "title": "QA"}
		if gid > 0 {
			m["group_id"] = float64(gid)
		}
		if gname != "" {
			m["group_name"] = gname
		}
		return ValidateChanges([]any{m}, ValidateCtx{Data: d, UserText: user})
	}
	// 用户说 QA-Sec，模型给了「经济」的 id → 拒绝，并告诉正确 id
	if acc, rej := add(1, "", "把 qa.example.com 加到 QA-Sec"); len(acc) != 0 || !strings.Contains(rej[0].Reason, "id=2") {
		t.Errorf("mismatch must be rejected: %+v %+v", acc, rej)
	}
	// 名字和用户一致、id 错 → 以名字为准
	if acc, _ := add(1, "QA-Sec", "加到 QA-Sec"); len(acc) != 1 || acc[0].GroupID != 2 || DescribeChange(acc[0]) != "添加《QA》到「QA-Sec」" {
		t.Errorf("name must win: %+v", acc)
	}
	// 名字（忽略大小写）、没给 id
	if acc, _ := add(0, "qa-sec", ""); len(acc) != 1 || acc[0].GroupID != 2 {
		t.Errorf("by name: %+v", acc)
	}
	// 名字和 id 冲突、用户原话没提 → 拒绝
	if acc, rej := add(1, "QA-Sec", "加一下"); len(acc) != 0 || !strings.Contains(rej[0].Reason, "对不上") {
		t.Errorf("conflict must be rejected: %+v %+v", acc, rej)
	}
	// 没给分组，但用户点名了唯一一个
	if acc, _ := add(0, "", "加到 QA-Sec 里"); len(acc) != 1 || acc[0].GroupID != 2 {
		t.Errorf("user-named group: %+v", acc)
	}
	// 用户没提分组：按 id
	if acc, _ := add(1, "", "加一下"); len(acc) != 1 || acc[0].GroupID != 1 {
		t.Errorf("plain id: %+v", acc)
	}
	// 分组不存在
	if acc, rej := add(0, "不存在的组", ""); len(acc) != 0 || !strings.Contains(rej[0].Reason, "不存在") {
		t.Errorf("missing group: %+v %+v", acc, rej)
	}
	// move：用户原话里提到原分组不算点名目标
	acc, rej := ValidateChanges([]any{map[string]any{"op": "move", "item_id": float64(1), "group_id": float64(4)}}, ValidateCtx{Data: d, UserText: "把谷歌里的 Youtube 移到视频"})
	if len(acc) != 1 || len(rej) != 0 {
		t.Errorf("move with source group mentioned: %+v %+v", acc, rej)
	}
	// 卡片标题里写了无关分组 → 改用实际条目生成
	if !summaryNamesOtherGroup("添加 QA 到经济", []Change{{Op: "add", GroupName: "QA-Sec"}}, d) || summaryNamesOtherGroup("添加 QA 到 QA-Sec", []Change{{Op: "add", GroupName: "QA-Sec"}}, d) {
		t.Errorf("summaryNamesOtherGroup")
	}
}

// #4 幻觉确认卡识别与删除
func TestR2CardClaims(t *testing.T) {
	yes := []string{"已为你生成确认卡，点确认即可。", "确认卡已展示在下方。", "好的，卡片在下面，点击「确认」就会执行。"}
	no := []string{"确认卡没有生成：分组不存在。", "Youtube 是视频网站。", "要我出一张确认卡吗？"}
	for _, s := range yes {
		if !ClaimsCard(s) {
			t.Errorf("should claim: %s", s)
		}
	}
	for _, s := range no {
		if ClaimsCard(s) {
			t.Errorf("should not claim: %s", s)
		}
	}
	got := StripCardClaims("好的，我会把 Youtube 移到视频。已为你生成确认卡，点确认即可。\n其他说明。")
	if strings.Contains(got, "确认卡") || !strings.Contains(got, "移到视频") || !strings.Contains(got, "其他说明") {
		t.Errorf("strip: %q", got)
	}
}

// #1 历史压缩、整理意图、分组类别
func TestR2HistoryOrganize(t *testing.T) {
	long := "收藏里的视频类网站有 40 个：\n\n" + strings.Repeat("- [Netflix](https://www.netflix.com/browse?x=1) 流媒体（视频）\n", 40) + "（后半段没完成：模型响应超时）"
	c := compactHistoryReply(long, true)
	if strings.Contains(c, "https://") || strings.Contains(c, "后半段没完成") || runeLen(c) > HistLastReplyRunes+10 || !strings.Contains(c, "Netflix（netflix.com）") {
		t.Errorf("compact last: %q", c)
	}
	if c := compactHistoryReply(long, false); runeLen(c) > HistOlderReplyRunes+10 {
		t.Errorf("compact older too long")
	}
	for _, s := range []string{"帮我整理", "帮我整理一下收藏", "整理一下面板吧", "请帮忙归类一下我的网站"} {
		if !IsOrganizeIntent(s) {
			t.Errorf("organize intent: %s", s)
		}
	}
	for _, s := range []string{"把 Youtube 整理到视频组", "整理 https://a.com", "帮我整理一下今天的新闻要点"} {
		if IsOrganizeIntent(s) {
			t.Errorf("not organize: %s", s)
		}
	}
	if GroupTopic("谷歌") != nil || GroupTopic("经济") != nil || GroupTopic("视频资讯") == nil || GroupTopic("视频资讯").Key != "视频" || GroupTopic("AI 工具").Key != "AI" {
		t.Errorf("GroupTopic")
	}
	changes, st := PlanOrganize(testPanel(), nil)
	if st["move"] != 1 || st["dup"] != 0 || st["noIcon"] != 3 || len(changes) != 4 { // Youtube → 视频 + 3 个缺图标补图标；文章在网页收藏，不算重复/缺描述/缺图标
		t.Errorf("plan: %v %v", changes, st)
	}
}

// #7 查重只算网站导航分组
func TestR2HealthNavOnly(t *testing.T) {
	d := testPanel()
	h := d.ComputeHealth()
	if h.NavTotal != 3 || len(h.DuplicateGroups) != 0 || len(d.NavItems()) != 3 {
		t.Errorf("health: nav=%d dup=%d", h.NavTotal, len(h.DuplicateGroups))
	}
}
