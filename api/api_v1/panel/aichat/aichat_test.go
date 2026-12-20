package aichat

import (
	"context"
	"net"
	"strings"
	"testing"
)

func TestCheckPublicURL(t *testing.T) {
	bad := []string{"http://127.0.0.1/", "http://localhost:3000", "http://10.0.0.5", "http://192.168.1.60:3001/v1", "http://169.254.169.254/latest",
		"http://[::1]/", "http://[fd00::1]/", "ftp://example.com", "http://user:pw@example.com", "http://intranet/", "http://nas.local/",
		"http://2130706433/", "http://0x7f.1/", "javascript:alert(1)", "not a url", "http://100.64.1.1/"}
	for _, u := range bad {
		if _, err := CheckPublicURL(u); err == nil {
			t.Errorf("%s should be rejected", u)
		}
	}
	u, err := CheckPublicURL("  HTTPS://WWW.Netflix.com ")
	if err != nil || u.String() != "https://www.netflix.com/" {
		t.Errorf("normalize: %v %v", u, err)
	}
	if !IsPrivateIP(net.ParseIP("::ffff:127.0.0.1")) || IsPrivateIP(net.ParseIP("8.8.8.8")) {
		t.Errorf("IsPrivateIP")
	}
}

func TestSafeFetchDialGuard(t *testing.T) {
	// 默认 Transport：域名解析到回环地址时拨号层拦截（localtest.me 不可用时退化为直接 IP 校验）
	tr := newGuardedTransport()
	_, err := tr.DialContext(context.Background(), "tcp", "127.0.0.1:80")
	if err == nil || !strings.Contains(err.Error(), ErrBlockedPrivate.Error()) {
		t.Errorf("dial to loopback must be blocked: %v", err)
	}
}

func TestTidyReply(t *testing.T) {
	in := "推荐 [Netflix]( https://www.netflix.com ) 和 [HBO Max]（https://www.max.com/）\n---\n**重点\n\n\n\n**粗体**"
	out := TidyReply(in)
	if out != "推荐 [Netflix](https://www.netflix.com) 和 [HBO Max](https://www.max.com/)\n\n重点\n\n**粗体**" {
		t.Errorf("got %q", out)
	}
}

func TestMdLink(t *testing.T) {
	if got := MdLink("A [b] c", "https://x.com/a (1) b"); got != "[A 【b】 c](https://x.com/a%20%281%29%20b)" {
		t.Errorf("got %q", got)
	}
}

func TestDetectIntent(t *testing.T) {
	cases := map[string]string{
		"列出所有视频类网站":            "list:视频",
		"有什么好用的修图网站":           "list:修图",
		"今天有什么科技新闻？":           "news:科技 新闻",
		"我的面板里有没有死链？":          "",
		"帮我把 Youtube 移到人工智能分组": "",
		"我一共有多少个网站？":           "",
		"推荐几个AI网站":             "list:AI",
		"最新消息":                 "news:新闻 要闻",
	}
	for q, want := range cases {
		got := ""
		if in := DetectIntent(q); in != nil {
			got = in.Kind + ":" + in.Topic + in.Query
		}
		if got != want {
			t.Errorf("%s => %q, want %q", q, got, want)
		}
	}
}

func TestTopics(t *testing.T) {
	if !HostMatch("google.com/", "google.com/") || HostMatch("gemini.google.com/", "google.com/") {
		t.Errorf("root-domain match")
	}
	d := &PanelData{GroupNames: map[int]string{1: "工具"}, Items: []Item{{ID: 1, Title: "Muse", URL: "https://muse.example.com", Description: "智能创意设计工具", GID: 1}}}
	for _, h := range TopicKeywordHits(d, "修图") {
		if h.Score >= 2 {
			t.Errorf("Muse must not be a sure 修图 hit")
		}
	}
	strong := []TopicRow{{Semantic: 0.7}, {Semantic: 0.9}}
	maybe := []TopicRow{
		{BriefRow: BriefRow{URL: "https://www.zhihu.com"}, Semantic: 0.95},
		{BriefRow: BriefRow{URL: "https://www.baidu.com"}, Semantic: 0.95},
		{BriefRow: BriefRow{URL: "https://foo.example.com"}, Semantic: 0.95},
		{BriefRow: BriefRow{URL: "https://bar.example.com"}, Semantic: 0.5},
	}
	got := PickMaybe("视频", strong, maybe)
	if len(got) != 1 || got[0].URL != "https://foo.example.com" {
		t.Errorf("pickMaybe: %+v", got)
	}
}

func TestPickSites(t *testing.T) {
	seen := map[int]SiteRef{1: {ID: 1, Title: "Netflix", URL: "https://www.netflix.com"}, 2: {ID: 2, Title: "抖音", URL: "https://www.douyin.com"}, 3: {ID: 3, Title: "Gmail", URL: "https://mail.google.com"}}
	got := PickSites("看 [Netflix](https://www.netflix.com/) 或者抖音", seen, []int{1, 2, 3})
	if len(got) != 1 || got[0].ID != 2 {
		t.Errorf("got %+v", got)
	}
}

func TestEndpointOf(t *testing.T) {
	ep, _ := EndpointOf(AIConfig{Provider: "workers-ai", BaseURL: "https://api.cloudflare.com/client/v4/accounts/abc/ai/run/@cf/google/gemma-4-26b-a4b-it"})
	if ep.URL != "https://api.cloudflare.com/client/v4/accounts/abc/ai/v1/chat/completions" || ep.Model != "@cf/google/gemma-4-26b-a4b-it" {
		t.Errorf("workers: %+v", ep)
	}
	ep, _ = EndpointOf(AIConfig{Provider: "workers-ai", BaseURL: "http://192.168.1.60:3001/v1", Model: "auto"})
	if ep.URL != "http://192.168.1.60:3001/v1/chat/completions" || ep.Model != "auto" {
		t.Errorf("gateway: %+v", ep)
	}
	ep, _ = EndpointOf(AIConfig{Provider: "openai", BaseURL: "https://api.openai.com/v1/chat/completions", Model: "gpt"})
	if ep.URL != "https://api.openai.com/v1/chat/completions" {
		t.Errorf("openai: %+v", ep)
	}
	// 粘贴带进来的尾引号：模型名和地址都不能带引号
	ep, _ = EndpointOf(AIConfig{Provider: "workers-ai", BaseURL: "https://api.cloudflare.com/client/v4/accounts/abc/ai/run/@cf/zai-org/glm-4.7-flash\"", APIKey: " k "})
	if ep.Model != "@cf/zai-org/glm-4.7-flash" || ep.Key != "k" {
		t.Errorf("quoted baseurl endpoint = %+v", ep)
	}
	if _, err := EndpointOf(AIConfig{}); err == nil {
		t.Errorf("empty config must error")
	}
}

func TestFriendlyError(t *testing.T) {
	if FriendlyError("context deadline exceeded") != "AI 响应超时了，再发一次通常就好。" || FriendlyError("模型接口 429：x") != "AI 服务这会儿太忙，过一分钟再试。" || FriendlyError("消息为空") != "消息为空" {
		t.Errorf("friendlyError")
	}
}

func TestValidateGuestAndLimits(t *testing.T) {
	d := &PanelData{GroupNames: map[int]string{1: "A"}, ItemByID: map[int]Item{}, WebpageGroupIDs: map[int]bool{}}
	if acc, rej := ValidateChanges([]any{map[string]any{"op": "create_group", "title": "B"}}, ValidateCtx{Data: d, Guest: true}); len(acc) != 0 || rej[0].Reason != "访客不能修改面板" {
		t.Errorf("guest must be rejected")
	}
	many := make([]any, 31)
	for i := range many {
		many[i] = map[string]any{"op": "batch_fill"}
	}
	if acc, _ := ValidateChanges(many, ValidateCtx{Data: d}); len(acc) != 0 {
		t.Errorf("max 30 changes")
	}
	acc, rej := ValidateChanges([]any{map[string]any{"op": "create_group", "title": "A"}, map[string]any{"op": "edit", "item_id": 99}}, ValidateCtx{Data: d})
	if len(acc) != 0 || len(rej) != 2 {
		t.Errorf("dup group / missing item: %+v %+v", acc, rej)
	}
}
