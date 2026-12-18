package aichat

// v3.4 单元测试：模糊分组/站名解析、指代、模型编 id 的修复与拒绝、新闻回退链（假新闻服务器 + 假代理）、
// 日期解析、fake-ip 拨号、时限参数、兜底回答、查重/批量添加直出、权限。

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// QA 实例上的真实分组
func v34Panel() *PanelData {
	d := &PanelData{GroupNames: map[int]string{}, ItemByID: map[int]Item{}, WebpageGroupIDs: map[int]bool{}}
	for _, g := range []Group{{ID: 1, Title: "人工智慧"}, {ID: 2, Title: "视频资讯"}, {ID: 3, Title: "服务应用"}, {ID: 4, Title: "资源下载"},
		{ID: 5, Title: "金融经济"}, {ID: 6, Title: "网络工具"}, {ID: 7, Title: "阅读", GroupType: "webpage"}} {
		d.Groups = append(d.Groups, g)
		d.GroupNames[g.ID] = g.Title
		if g.GroupType == "webpage" {
			d.WebpageGroupIDs[g.ID] = true
		}
	}
	for _, it := range []Item{
		{ID: 11, Title: "ChatGPT", URL: "https://chatgpt.com", Description: "OpenAI 的 ChatGPT", GID: 1},
		{ID: 12, Title: "Bilibili", URL: "https://www.bilibili.com/", Description: "异次元人群集聚地", GID: 1},
		{ID: 13, Title: "Youtube", URL: "https://www.youtube.com", Description: "传说的油管", GID: 2},
		{ID: 14, Title: "Netflix", URL: "https://www.netflix.com", Description: "剧集电影流媒体", GID: 2},
		{ID: 15, Title: "Canva", URL: "https://www.canva.com", Description: "在线设计修图", GID: 3},
		{ID: 16, Title: "SpeedTest.net", URL: "https://www.speedtest.net", Description: "测速", GID: 6},
		{ID: 17, Title: "Google", URL: "https://www.google.com", Description: "搜索", GID: 3},
		{ID: 18, Title: "Google Drive", URL: "https://drive.google.com", Description: "谷歌云盘", GID: 4},
		{ID: 19, Title: "Netflix 文章", URL: "https://www.netflix.com/a", GID: 7},
	} {
		d.Items = append(d.Items, it)
		d.ItemByID[it.ID] = it
	}
	return d
}

// ---------------- 模糊分组 ----------------

func TestV34FuzzyGroupTable(t *testing.T) {
	d := v34Panel()
	cases := []struct {
		q    string
		want string // "" = 不应匹配；"?" = 应判为有歧义
	}{
		{"人工智慧", "人工智慧"},
		{"人工智能", "人工智慧"},   // 同义词（简体说法）
		{"人工智能分组", "人工智慧"}, // 尾巴词
		{"AI", "人工智慧"},     // 英文同义
		{"ai 分组", "人工智慧"},
		{"大模型", "人工智慧"},
		{"rengongzhihui", "人工智慧"},  // 全拼
		{"rengongzhineng", "人工智慧"}, // 同义写法的全拼
		{"rgzh", "人工智慧"},           // 首字母
		{"rgzn", "人工智慧"},           // 同义写法首字母
		{"視頻資訊", "视频资讯"},           // 繁体
		{"视频", "视频资讯"},             // 部分匹配
		{"视讯", "视频资讯"},             // 同义 + 部分
		{"shipinzixun", "视频资讯"},
		{"shipin", "视频资讯"}, // 拼音部分匹配
		{"spzx", "视频资讯"},
		{"财经", "金融经济"},
		{"金融", "金融经济"},
		{"网路工具", "网络工具"}, // 台湾写法
		{"网络工俱", "网络工具"}, // 错一个字
		{"wangluogongju", "网络工具"},
		{"wangluogonju", "网络工具"}, // 拼音错一个字母
		{"下载", "资源下载"},
		{"应用", "服务应用"}, // 原词部分匹配优先于同义
		{"工具", "网络工具"}, // 字面部分匹配（72）优先于同义词部分匹配（68）
		{"asdfgh", ""},
		{"美食", ""},
	}
	for _, c := range cases {
		id, cands, amb := ResolveGroup(d, c.q)
		switch c.want {
		case "":
			if id != 0 || amb {
				t.Errorf("%q: 不应匹配，得到 id=%d amb=%v %+v", c.q, id, amb, cands)
			}
		case "?":
			if id != 0 || !amb {
				t.Errorf("%q: 应判为歧义，得到 id=%d amb=%v", c.q, id, amb)
			}
		default:
			if d.GroupNames[id] != c.want {
				t.Errorf("%q: want %s, got id=%d(%s) amb=%v cands=%+v", c.q, c.want, id, d.GroupNames[id], amb, cands)
			}
		}
	}
}

func TestV34GroupByNameUsesFuzzyButExactFirst(t *testing.T) {
	d := v34Panel()
	if id, _ := groupByName(d, "人工智能"); d.GroupNames[id] != "人工智慧" {
		t.Errorf("groupByName fuzzy: %d", id)
	}
	// 两个分组都同样像：不猜，按重名处理
	d2 := &PanelData{GroupNames: map[int]string{1: "AI 工具", 2: "AI 资讯"}, ItemByID: map[int]Item{}, WebpageGroupIDs: map[int]bool{},
		Groups: []Group{{ID: 1, Title: "AI 工具"}, {ID: 2, Title: "AI 资讯"}}}
	if id, dup := groupByName(d2, "AI"); id != 0 || !dup {
		t.Errorf("ambiguous must report dup: id=%d dup=%v", id, dup)
	}
	if id, _, amb := ResolveGroup(d2, "人工智能"); id != 0 || !amb {
		t.Errorf("同义词同样歧义: id=%d amb=%v", id, amb)
	}
	if id, _ := groupByName(d2, "AI资讯"); id != 2 {
		t.Errorf("去空格精确: %d", id)
	}
	// 用户原话里用同义写法点名分组
	named := groupsNamedIn(d, "把 QA 加到人工智能分组")
	if !named[1] || len(named) != 1 {
		t.Errorf("groupsNamedIn 同义词: %v", named)
	}
	// gmail 里的 ai 不算点名「人工智慧」
	if n := groupsNamedIn(d, "把 gmail 移到视频资讯"); n[1] {
		t.Errorf("gmail 不应点名 AI 分组: %v", n)
	}
}

func TestV34ResolveItem(t *testing.T) {
	d := v34Panel()
	cases := map[string]int{"youtube": 13, "YouTube": 13, "b站": 12, "bilibili.com": 12, "netflix": 14, "chatgpt": 11, "Canva": 15, "speedtest.net": 16, "Google": 17}
	for q, want := range cases {
		it, ms, ok := ResolveItem(d, q)
		if !ok || it.ID != want {
			t.Errorf("%q: want %d got %d ok=%v %+v", q, want, it.ID, ok, ms)
		}
	}
	// 「Netflix」：网站导航优先于网页收藏里的同名文章
	if it, _, ok := ResolveItem(d, "Netflix"); !ok || it.ID != 14 {
		t.Errorf("nav first: %+v", it)
	}
	// 直接删除只认“确定”的名字：Google 精确命中，不会删到 Google Drive
	if it, ok := findItemByName(d, "google"); !ok || it.ID != 17 {
		t.Errorf("findItemByName google: %+v %v", it, ok)
	}
	if _, ok := findItemByName(d, "Goog"); ok {
		t.Errorf("部分匹配不能直接用于删除")
	}
	if it, ok := findItemByName(d, "drive"); !ok || it.ID != 18 {
		t.Errorf("子域名标签算确定匹配: %+v", it)
	}
}

// ---------------- 模型编的 id ----------------

func TestV34InventedIDsRepairedOrRejected(t *testing.T) {
	d := v34Panel()
	raw := []any{
		// 不存在的 id + 正确站名 → 按站名修复
		map[string]any{"op": "delete", "item_id": float64(999), "title": "Netflix"},
		// 存在但是错的 id（Canva）+ 站名 Youtube → 修复成 Youtube
		map[string]any{"op": "move", "item_id": float64(15), "title": "Youtube", "group_name": "人工智能"},
		// 编出来的站名 → 拒绝
		map[string]any{"op": "delete", "item_id": float64(998), "title": "不存在的站"},
		// 错 id + 对不上的名字（没有唯一站）→ 拒绝，不删错
		map[string]any{"op": "delete", "item_id": float64(11), "title": "Goog"},
		// 编出来的分组 id + 分组名（繁简不同）→ 按名字解析
		map[string]any{"op": "add", "url": "https://qa.example.com", "group_id": float64(4242), "group_name": "人工智能"},
		// 编出来的分组 id、没有分组名 → 拒绝
		map[string]any{"op": "add", "url": "https://qa2.example.com", "group_id": float64(4243)},
	}
	acc, rej := ValidateChanges(raw, ValidateCtx{Data: d, UserText: "整理一下"})
	got := map[string]bool{}
	for _, c := range acc {
		got[fmt.Sprintf("%s:%d:%d", c.Op, c.ItemID, c.GroupID)] = true
	}
	for _, k := range []string{"delete:14:0", "move:13:1", "add:0:1"} {
		if !got[k] {
			t.Errorf("missing accepted %s; acc=%+v rej=%+v", k, acc, rej)
		}
	}
	if len(acc) != 3 || len(rej) != 3 {
		t.Fatalf("acc=%d rej=%d: %+v %+v", len(acc), len(rej), acc, rej)
	}
	reasons := ""
	for _, r := range rej {
		reasons += r.Reason + "|"
	}
	for _, want := range []string{"找不到「不存在的站」", "对不上", "目标分组不存在"} {
		if !strings.Contains(reasons, want) {
			t.Errorf("reasons missing %q: %s", want, reasons)
		}
	}
	// 快照必须是修复后的站
	for _, c := range acc {
		if c.Op == "move" && (c.Snapshot == nil || c.Snapshot.Title != "Youtube" || c.Snapshot.GID != 2) {
			t.Errorf("snapshot must follow repaired item: %+v", c.Snapshot)
		}
	}
	// 复核（claim）时存储的 Change 再走一遍仍然通过
	re := make([]any, len(acc))
	for i, c := range acc {
		re[i] = changeToMap(c)
	}
	acc2, rej2 := ValidateChanges(re, ValidateCtx{Data: d})
	if len(acc2) != 3 || len(rej2) != 0 {
		t.Errorf("claim re-validate: %+v %+v", acc2, rej2)
	}
}

// ---------------- 指代 ----------------

func TestV34ResolveRefs(t *testing.T) {
	listed := []MetaSite{{ID: 15, Title: "Canva"}, {ID: 21, Title: "Photopea"}, {ID: 22, Title: "Figma"}}
	cases := []struct {
		in, out string
		n       int
		amb     bool
	}{
		{"第一个是做什么的", "《Canva》是做什么的", 1, false},
		{"删除第二个", "删除《Photopea》", 1, false},
		{"第 3 个呢", "《Figma》呢", 1, false},
		{"最后一个怎么样", "《Figma》怎么样", 1, false},
		{"把它们都删了", "把《Canva》、《Photopea》、《Figma》都删了", 3, false},
		{"上面这几个移到视频", "《Canva》、《Photopea》、《Figma》移到视频", 3, false},
		{"它是免费的吗", "它是免费的吗", 0, true},  // 列了 3 个，“它”不猜
		{"其它的呢", "其它的呢", 0, false},     // “其它”不是指代
		{"第十个", "第十个", 0, true},        // 越界
		{"删除那个分组", "删除那个分组", 0, false}, // 说的是分组
	}
	for _, c := range cases {
		out, used, amb := ResolveRefs(c.in, listed)
		if out != c.out || len(used) != c.n || amb != c.amb {
			t.Errorf("%q → %q used=%d amb=%v; want %q %d %v", c.in, out, len(used), amb, c.out, c.n, c.amb)
		}
	}
	one := []MetaSite{{ID: 15, Title: "Canva"}}
	if out, used, _ := ResolveRefs("它是做什么的", one); out != "《Canva》是做什么的" || len(used) != 1 {
		t.Errorf("single listed: %q", out)
	}
	if out, used, _ := ResolveRefs("刚才那个加到常用", one); !strings.Contains(out, "《Canva》") || len(used) != 1 {
		t.Errorf("刚才那个: %q", out)
	}
	if parseOrdinal("十二") != 12 || parseOrdinal("二十") != 20 || parseOrdinal("两") != 2 || parseOrdinal("21") != 21 {
		t.Errorf("parseOrdinal")
	}
	if h := RefHint(nil, true, listed); !strings.Contains(h, "1.《Canva》") || !strings.Contains(h, "不要猜") {
		t.Errorf("hint: %s", h)
	}
}

func TestV34ComputeListedAndWhatIs(t *testing.T) {
	d := v34Panel()
	reply := "收藏里的视频类网站有 2 个：\n\n- [Netflix](https://www.netflix.com)\n- [Youtube](https://www.youtube.com) 传说的油管"
	l := ComputeListed(reply, d, map[int]SiteRef{}, nil)
	if len(l) != 2 || l[0].ID != 14 || l[1].ID != 13 {
		t.Fatalf("listed order: %+v", l)
	}
	out, refs, _ := ResolveRefs("第一个是做什么的", l)
	ans, ok := AnswerWhatIs(out, refs, d)
	if !ok || !strings.Contains(ans, "剧集电影流媒体") || !strings.Contains(ans, "[Netflix](https://www.netflix.com)") {
		t.Errorf("what-is: %q %v", ans, ok)
	}
}

// ---------------- 列举 / 查重 / 都弄 意图 ----------------

func TestV34IntentDetectors(t *testing.T) {
	for _, s := range []string{"有哪些视频网站", "有什么 AI 工具", "列出所有视频网站", "哪些网盘"} {
		if !IsSimpleList(s) {
			t.Errorf("simple list: %q", s)
		}
	}
	for _, s := range []string{"有什么好用的视频网站", "推荐几个免费的修图网站", "有哪些国内能用的 AI", "把视频网站都删了"} {
		if IsSimpleList(s) {
			t.Errorf("not simple: %q", s)
		}
	}
	for _, s := range []string{"查重", "帮我查重", "去重", "查一下重复站", "清理重复的网站"} {
		if !IsDedupeIntent(s) {
			t.Errorf("dedupe: %q", s)
		}
	}
	for _, s := range []string{"都弄", "都处理一下", "全部处理", "那就都弄了吧", "一键整理"} {
		if !IsDoAllIntent(s) {
			t.Errorf("do-all: %q", s)
		}
	}
	if IsDoAllIntent("都弄成视频分组") {
		t.Errorf("不是整体整理")
	}
}

func TestV34DirectAddBatch(t *testing.T) {
	d := v34Panel()
	args := DirectAdd(d, "添加 QA-A https://qa-a.example.com、QA-B https://qa-b.example.com 和 https://qa-c.example.com/x 到人工智能分组")
	if args == nil {
		t.Fatal("batch add must be direct")
	}
	ch := args["changes"].([]any)
	if len(ch) != 3 {
		t.Fatalf("changes: %+v", ch)
	}
	c0 := ch[0].(map[string]any)
	c1 := ch[1].(map[string]any)
	c2 := ch[2].(map[string]any)
	if c0["title"] != "QA-A" || c1["title"] != "QA-B" || c2["title"] != nil || c0["group_id"] != float64(1) {
		t.Errorf("titles/group: %+v %+v %+v", c0, c1, c2)
	}
	if DirectAdd(d, "添加 https://a.example.com 到人工智能") != nil {
		t.Errorf("single url goes to the model (writes a description)")
	}
	if DirectAdd(d, "添加 https://a.example.com https://b.example.com 到 美食") != nil {
		t.Errorf("unknown group must not be guessed")
	}
}

// ---------------- 新闻 ----------------

type newsFake struct {
	mu    sync.Mutex
	hits  map[string]int
	reply map[string]func(*http.Request) (*http.Response, error)
}

func (f *newsFake) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	f.hits[r.URL.Hostname()]++
	h := f.reply[r.URL.Hostname()]
	f.mu.Unlock()
	if h == nil {
		return nil, errors.New("dial tcp: connection refused")
	}
	return h(r)
}

func httpResp(code int, ct, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {ct}}, Body: io.NopCloser(strings.NewReader(body))}
}

func withNewsFake(t *testing.T, reply map[string]func(*http.Request) (*http.Response, error)) *newsFake {
	t.Helper()
	f := &newsFake{hits: map[string]int{}, reply: reply}
	old := OutboundTransport
	OutboundTransport = f
	t.Setenv("XPANEL_NEWS_PROXY", "")
	t.Setenv("XPANEL_NEWS_SOURCES", "")
	t.Cleanup(func() { OutboundTransport = old })
	return f
}

func TestV34NewsFallbackChain(t *testing.T) {
	now := time.Now()
	cstNow := now.In(cst).Format("2006-01-02 15:04:05")
	f := withNewsFake(t, map[string]func(*http.Request) (*http.Response, error){
		"feed.mix.sina.com.cn": func(*http.Request) (*http.Response, error) { return httpResp(502, "text/html", "bad gateway"), nil },
		"www.chinanews.com.cn": func(r *http.Request) (*http.Response, error) {
			if !strings.HasSuffix(r.URL.Path, "/world.xml") {
				return httpResp(404, "text/html", ""), nil
			}
			return httpResp(200, "application/xml", `<rss><channel>
<item><title>无日期的国际新闻</title><link>https://www.chinanews.com.cn/gj/1.shtml</link></item>
<item><title>联合国最新决议</title><link>https://www.chinanews.com.cn/gj/2.shtml</link><pubDate>`+cstNow+`</pubDate></item>
<item><title>很久以前的新闻</title><link>https://www.chinanews.com.cn/gj/3.shtml</link><pubDate>2020-01-01 08:00:00</pubDate></item>
</channel></rss>`), nil
		},
	})
	res := NewsSearchEx(context.Background(), "国际 新闻", "")
	if res.AllFailed || len(res.Rows) != 2 {
		t.Fatalf("chain: %+v", res)
	}
	if res.Rows[0].Title != "联合国最新决议" || res.Rows[1].Title != "无日期的国际新闻" || res.Rows[1].Date != "" {
		t.Errorf("dated first, undated kept after, old dropped: %+v", res.Rows)
	}
	if res.Rows[0].Date != now.In(cst).Format("1/2 15:04") {
		t.Errorf("中新网不带时区的时间按北京时间解析: %q", res.Rows[0].Date)
	}
	if res.Rows[0].Source != "中国新闻网" {
		t.Errorf("source: %q", res.Rows[0].Source)
	}
	if f.hits["feed.mix.sina.com.cn"] != 1 || f.hits["www.bing.com"] != 0 || f.hits["news.google.com"] != 0 {
		t.Errorf("order sina → chinanews, stop at first hit: %v", f.hits)
	}
	if len(res.Sources) != 2 || res.Sources[0].Status != 502 || res.Sources[0].Err == "" {
		t.Errorf("per-source stats: %+v", res.Sources)
	}
}

func TestV34NewsSinaTechAndKeywordFilter(t *testing.T) {
	ts := fmt.Sprint(time.Now().Add(-time.Hour).Unix())
	f := withNewsFake(t, map[string]func(*http.Request) (*http.Response, error){
		"feed.mix.sina.com.cn": func(r *http.Request) (*http.Response, error) {
			body := `{"result":{"data":[{"title":"苹果发布 M5 芯片","url":"https://tech.sina.com.cn/1.shtml","media_name":"新浪科技","ctime":"` + ts + `"},{"title":"大模型价格战","url":"https://tech.sina.com.cn/2.shtml","media_name":"","ctime":` + ts + `}]}}`
			if strings.Contains(r.URL.RawQuery, "lid=2515") {
				return httpResp(200, "application/json", body), nil
			}
			return httpResp(200, "application/json", `{"result":{"data":[{"title":"苹果秋季发布会","url":"https://finance.sina.com.cn/a.shtml","media_name":"新浪财经","ctime":"`+ts+`"},{"title":"足球比赛结果","url":"https://sports.sina.com.cn/b.shtml","ctime":"`+ts+`"}]}}`), nil
		},
	})
	// 只说“科技”：科技频道全收，不过滤
	res := NewsSearchEx(context.Background(), "科技 新闻", "")
	if len(res.Rows) != 2 || res.Rows[1].Source != "新浪" {
		t.Fatalf("tech channel: %+v", res.Rows)
	}
	// 具体关键词：全部频道 + 本地过滤
	res = NewsSearchEx(context.Background(), "苹果 新闻", "")
	if len(res.Rows) != 1 || res.Rows[0].Title != "苹果秋季发布会" {
		t.Fatalf("keyword filter: %+v", res.Rows)
	}
	if f.hits["feed.mix.sina.com.cn"] != 2 {
		t.Errorf("hits %v", f.hits)
	}
}

func TestV34NewsAllFailAndNoRedirectResults(t *testing.T) {
	withNewsFake(t, map[string]func(*http.Request) (*http.Response, error){
		// Google 只有解不出原文的跳转链接：不能当结果
		"news.google.com": func(*http.Request) (*http.Response, error) {
			return httpResp(200, "application/rss+xml", `<rss><channel><item><title>标题</title><link>https://news.google.com/rss/articles/CBMiK0FVX3lxTE9wYXF1ZQ?oc=5</link><pubDate>`+time.Now().UTC().Format(time.RFC1123)+`</pubDate></item></channel></rss>`), nil
		},
	})
	res := NewsSearchEx(context.Background(), "要闻", "")
	if len(res.Rows) != 0 {
		t.Fatalf("google redirect links must never be results: %+v", res.Rows)
	}
	if res.AllFailed {
		t.Errorf("google 是通的（只是结果不可用），不算全部失败")
	}
	// 全部连不上
	withNewsFake(t, map[string]func(*http.Request) (*http.Response, error){})
	res = NewsSearchEx(context.Background(), "科技新闻", "")
	if !res.AllFailed || len(res.Sources) != 4 {
		t.Fatalf("all fail: %+v", res)
	}
	msg := NewsUnreachableMsg(res.Sources, false)
	if strings.Contains(msg, "换个关键词") || !strings.Contains(msg, "连不上") || !strings.Contains(msg, "XPANEL_NEWS_PROXY") || !strings.Contains(msg, "新浪") {
		t.Errorf("all-fail message: %s", msg)
	}
	if g := NewsUnreachableMsg(res.Sources, true); strings.Contains(g, "XPANEL_NEWS_PROXY") {
		t.Errorf("guest message must not mention server config: %s", g)
	}
	// 工具层把 allFailed 带给模型，并明确不要让用户换关键词
	tc := &ToolCtx{Ctx: context.Background(), Data: v34Panel(), Seen: map[int]SiteRef{}, Allowed: map[string]bool{"web_search": true}}
	r := RunTool(tc, "web_search", `{"query":"科技 新闻","news":true}`)
	if r["ok"] == true || r["allFailed"] != true || !strings.Contains(fmt.Sprint(r["error"]), "不要让用户换关键词") {
		t.Errorf("tool all-fail: %v", r)
	}
}

func TestV34NewsEnglishOrderAndSourcesEnv(t *testing.T) {
	names := func(q string) string {
		var out []string
		for _, s := range NewsSourcesFor(q) {
			out = append(out, s.Name)
		}
		return strings.Join(out, ",")
	}
	t.Setenv("XPANEL_NEWS_SOURCES", "")
	if got := names("latest tech"); got != "Bing,Google,新浪,中国新闻网" {
		t.Errorf("english order: %s", got)
	}
	if got := names("科技"); got != "新浪,中国新闻网,Bing,Google" {
		t.Errorf("chinese order: %s", got)
	}
	t.Setenv("XPANEL_NEWS_SOURCES", "chinanews,sina")
	if got := names("科技"); got != "中国新闻网,新浪" {
		t.Errorf("env order: %s", got)
	}
}

func TestV34DateParsing(t *testing.T) {
	cases := map[string]string{
		"Thu, 17 Dec 2026 22:05:00 GMT":   "12/18 06:05",
		"Thu, 17 Dec 2026 22:05:00 +0000": "12/18 06:05",
		"2026-12-18 06:05:00":             "12/18 06:05", // 不带时区 = 北京时间
		"2026-12-17T22:05:00Z":            "12/18 06:05",
		"1797545100":                      "12/18 06:05", // unix 秒
	}
	for in, want := range cases {
		if got := fmtDate(in); got != want {
			t.Errorf("fmtDate(%q) = %q want %q", in, got, want)
		}
	}
	if _, ok := parseDate(""); ok {
		t.Errorf("empty must not parse")
	}
	if _, ok := parseDate("昨天"); ok {
		t.Errorf("garbage must not parse")
	}
}

// 假代理：新闻请求必须经过 XPANEL_NEWS_PROXY / aiConfig.newsProxy
func TestV34NewsViaProxy(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.String()) // 代理收到的是绝对网址
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"result":{"data":[{"title":"经由代理的新闻","url":"https://tech.sina.com.cn/p.shtml","media_name":"新浪科技","ctime":"%d"}]}}`, time.Now().Unix())
	}))
	defer proxy.Close()
	oldURL := SinaRollURL
	SinaRollURL = "http://feed.mix.sina.com.cn/api/roll/get?pageid=153&lid=%d&num=50&page=1"
	oldL := LookupIP
	LookupIP = func(_ context.Context, host string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("203.0.114.9")}, nil
	}
	t.Cleanup(func() { SinaRollURL, LookupIP = oldURL, oldL })
	old := OutboundTransport
	OutboundTransport = rtFn(func(*http.Request) (*http.Response, error) { return nil, errors.New("直连不应发生") })
	t.Cleanup(func() { OutboundTransport = old })
	t.Setenv("XPANEL_NEWS_SOURCES", "sina")

	// 1) 面板设置里的代理
	res := NewsSearchEx(context.Background(), "科技", proxy.URL)
	if len(res.Rows) != 1 || res.Rows[0].Title != "经由代理的新闻" {
		t.Fatalf("via aiConfig proxy: %+v", res)
	}
	// 2) 环境变量代理
	t.Setenv("XPANEL_NEWS_PROXY", proxy.URL)
	res = NewsSearchEx(context.Background(), "科技", "")
	if len(res.Rows) != 1 {
		t.Fatalf("via env proxy: %+v", res)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 || !strings.HasPrefix(seen[0], "http://feed.mix.sina.com.cn/") {
		t.Errorf("proxy must receive absolute target URLs: %v", seen)
	}
	// 代理模式下目标域名解析到内网仍然拒绝
	LookupIP = func(_ context.Context, host string) ([]net.IP, error) { return []net.IP{net.ParseIP("10.0.0.8")}, nil }
	if _, err := SafeFetch(context.Background(), "http://intranet.example.com/", SafeFetchOptions{Transport: ProxyTransport(proxy.URL)}); !errors.Is(err, ErrBlockedPrivate) {
		t.Errorf("proxy path must still block private targets: %v", err)
	}
	if _, ok := ValidNewsProxy("ftp://1.2.3.4:21"); ok {
		t.Errorf("ftp proxy must be rejected")
	}
	for _, p := range []string{"http://127.0.0.1:7890", "socks5://127.0.0.1:7891", "https://u:p@proxy.example.com:443"} {
		if _, ok := ValidNewsProxy(p); !ok {
			t.Errorf("valid proxy rejected: %s", p)
		}
	}
}

// ---------------- fake-ip ----------------

func TestV34FakeIPDefaultAllowsDNSOnly(t *testing.T) {
	if os.Getenv("XPANEL_FAKEIP") == "" && FakeIPMode != "dns" {
		t.Errorf("default FakeIPMode must be dns, got %s", FakeIPMode)
	}
	// 探测域名不是 fake-ip（代理规则让它们直连）——旧 auto 模式会误判并拦掉；dns 模式照样放行
	withResolver(t, "dns", map[string][]string{
		"example.com": {"93.184.215.14"}, "www.cloudflare.com": {"104.16.123.96"},
		"feed.mix.sina.com.cn": {"198.18.0.21"}, "mixed.example": {"198.18.0.22", "192.168.1.5"},
	})
	if _, err := ResolveForDial(context.Background(), "feed.mix.sina.com.cn"); err != nil {
		t.Errorf("DNS 给的 fake-ip 必须放行: %v", err)
	}
	if _, err := ResolveForDial(context.Background(), "mixed.example"); !errors.Is(err, ErrBlockedPrivate) {
		t.Errorf("混有真实内网地址必须整域拒绝: %v", err)
	}
	if _, err := ResolveForDial(context.Background(), "198.18.0.21"); !errors.Is(err, ErrBlockedPrivate) {
		t.Errorf("字面量 fake-ip 必须拒绝: %v", err)
	}
	if _, err := CheckPublicURL("http://198.18.0.21/"); err == nil {
		t.Errorf("网址里的字面量 198.18 必须拒绝")
	}
	if _, err := CheckPublicURL("http://[::ffff:198.18.0.21]/"); err == nil {
		t.Errorf("映射写法的 198.18 必须拒绝")
	}
	// 拨号层（真实 Transport）：DNS 给 fake-ip 的域名能连到本地假服务器所在的 198.18? —— 这里只验证解析层放行，
	// 真实拨号在测试机上连不到 198.18，用 block 模式确认会被拒绝
	withResolver(t, "block", map[string][]string{"feed.mix.sina.com.cn": {"198.18.0.21"}})
	if _, err := ResolveForDial(context.Background(), "feed.mix.sina.com.cn"); !errors.Is(err, ErrBlockedPrivate) {
		t.Errorf("block 模式必须拒绝: %v", err)
	}
}

// ---------------- 时限 / 重试 / 兜底 ----------------

func TestV34EnvDurationsAndBusy(t *testing.T) {
	t.Setenv("XPANEL_X_T", "")
	if envDuration("XPANEL_X_T", 25*time.Second, time.Second, time.Minute) != 25*time.Second {
		t.Error("default")
	}
	t.Setenv("XPANEL_X_T", "12")
	if envDuration("XPANEL_X_T", 25*time.Second, time.Second, time.Minute) != 12*time.Second {
		t.Error("seconds")
	}
	t.Setenv("XPANEL_X_T", "2500ms")
	if envDuration("XPANEL_X_T", 25*time.Second, time.Second, time.Minute) != 2500*time.Millisecond {
		t.Error("ms")
	}
	t.Setenv("XPANEL_X_T", "999h")
	if envDuration("XPANEL_X_T", 25*time.Second, time.Second, time.Minute) != 25*time.Second {
		t.Error("out of range → default")
	}
	if os.Getenv("XPANEL_AI_CALL_TIMEOUT") == "" && MaxCallTimeout != 25*time.Second {
		t.Errorf("default per-call timeout must be 25s, got %v", MaxCallTimeout)
	}
	if os.Getenv("XPANEL_AI_TURN_BUDGET") == "" && HardTurnBudget != 45*time.Second {
		t.Errorf("default turn budget must be 45s, got %v", HardTurnBudget)
	}
	if !IsBusyErr(&ProviderError{Status: 429}) || !IsBusyErr(&ProviderError{Status: 503}) || IsBusyErr(&ProviderError{Status: 429, Quota: true}) || IsBusyErr(&ProviderError{Status: 401}) || IsBusyErr(errors.New("x")) {
		t.Error("IsBusyErr")
	}
}

func TestV34DeterministicFallback(t *testing.T) {
	d := v34Panel()
	tc := &ToolCtx{Data: d, Search: &SiteSearch{d: d}}
	out := DeterministicFallback(tc, "有没有测速的站", "AI 服务这会儿太忙")
	if !strings.Contains(out, "SpeedTest.net") || !strings.Contains(out, "太忙") {
		t.Errorf("fallback with hits: %s", out)
	}
	out = DeterministicFallback(tc, "给我讲个笑话", "模型响应超时")
	if !strings.Contains(out, "健康报告") || !strings.Contains(out, "检测死链") {
		t.Errorf("fallback menu: %s", out)
	}
}

// ---------------- 权限 ----------------

func TestV34GuestHasNoWriteTools(t *testing.T) {
	for _, td := range ToolDefs(true) {
		switch td.Function.Name {
		case "propose_changes", "remember", "check_links", "site_health":
			t.Errorf("guest must not get %s", td.Function.Name)
		}
	}
	tc := &ToolCtx{Data: v34Panel(), Guest: true, Seen: map[int]SiteRef{}, Allowed: map[string]bool{}}
	for _, td := range ToolDefs(true) {
		tc.Allowed[td.Function.Name] = true
	}
	if r, ok := RunDirectAdd(tc, "添加 https://a.example.com https://b.example.com 到人工智能"); !ok || tc.Proposal != nil || !strings.Contains(r, "访客") {
		t.Errorf("guest direct add: %q %v", r, ok)
	}
	if r := RunDedupe(tc); tc.Proposal != nil || !strings.Contains(r, "访客") {
		t.Errorf("guest dedupe: %q", r)
	}
	if r := RunTool(tc, "propose_changes", `{"changes":[{"op":"delete","item_id":14}]}`); r["ok"] == true {
		t.Errorf("guest propose must fail at run time too: %v", r)
	}
	// 校验层：访客一律拒绝
	if acc, _ := ValidateChanges([]any{map[string]any{"op": "delete", "item_id": float64(14)}}, ValidateCtx{Data: v34Panel(), Guest: true}); len(acc) != 0 {
		t.Errorf("guest validate")
	}
	_ = url.URL{}
}

func TestV34LetterAvatarAndLongAskFallback(t *testing.T) {
	cases := map[[2]string]string{
		{"Netflix", ""}:                  "Ne",
		{"抖音", ""}:                       "抖",
		{"  《哔哩哔哩》", ""}:                 "哔",
		{"", "https://www.github.com/x"}: "Gi",
		{"", ""}:                         "站",
		{"QA-Example", "https://e.com"}:  "Qa",
	}
	for in, want := range cases {
		if got := LetterAvatar(in[0], in[1]); got != want {
			t.Errorf("LetterAvatar(%q,%q)=%q want %q", in[0], in[1], got, want)
		}
	}
	if j := iconJSONFor("Netflix", "https://www.netflix.com"); !strings.Contains(j, `"itemType":1`) || !strings.Contains(j, `"text":"Ne"`) || strings.Contains(j, "google.com") {
		t.Errorf("icon json: %s", j)
	}
	d := v34Panel()
	tc := &ToolCtx{Data: d, Search: &SiteSearch{d: d}}
	long := strings.Repeat("请帮我看看面板里有几个站、多少没描述、哪些重复，", 4) + "再说说视频网站。"
	out := DeterministicFallback(tc, long, "模型响应超时")
	if !strings.Contains(out, "缺描述") || !strings.Contains(out, "个网站导航站") {
		t.Errorf("long-ask fallback must include health numbers: %s", out)
	}
	tc.Guest = true
	if out := DeterministicFallback(tc, long, "x"); strings.Contains(out, "缺描述") {
		t.Errorf("guest fallback must not include owner health data: %s", out)
	}
}
