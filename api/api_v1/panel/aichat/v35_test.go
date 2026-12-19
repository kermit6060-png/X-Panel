package aichat

// v3.5 单元测试：错别字、拼音类别、纠正解析、多意图拆分、停止判定、写意图、列表名字兜底、截断链接清理、
// 单站添加解析、站名直答、分组列表。

import (
	"strings"
	"testing"
)

func TestV35Typos(t *testing.T) {
	cases := map[string]string{
		"有哪些视屏网站": "有哪些视频网站",
		"资迅类的站":   "资讯类的站",
		"人工只能工具":  "人工智能工具",
		"視頻分组":    "视频分组",
		"有哪些视频网站": "有哪些视频网站", // 正确的不动
		"咨询一下怎么用": "咨询一下怎么用", // 正常词不改
	}
	for in, want := range cases {
		if got := NormalizeTypos(in); got != want {
			t.Errorf("NormalizeTypos(%q)=%q want %q", in, got, want)
		}
	}
}

func TestV35ResolveTopicLoose(t *testing.T) {
	cases := map[string]string{
		"视屏":        "视频",
		"视平":        "视频",
		"shipin":    "视频",
		"shipin 分组": "视频",
		"yinyue":    "音乐",
		"资迅":        "新闻",
		"xiutu":     "修图",
		"音频":        "", // 只差一个字但读音差得远：不猜
		"asdfgh":    "",
		"美食":        "",
	}
	for in, want := range cases {
		tp := ResolveTopicLoose(in)
		got := ""
		if tp != nil {
			got = tp.Key
		}
		if got != want {
			t.Errorf("ResolveTopicLoose(%q)=%q want %q", in, got, want)
		}
	}
	if in := DetectIntent("有哪些视屏网站"); in == nil || in.Topic != "视频" {
		t.Errorf("DetectIntent typo: %+v", in)
	}
	if in := DetectIntent("有哪些shipin网站"); in == nil || in.Topic != "视频" {
		t.Errorf("DetectIntent pinyin: %+v", in)
	}
}

func TestV35Correction(t *testing.T) {
	c, ok := ParseCorrection("不对，我是说音乐网站")
	if !ok || c.Y != "音乐网站" {
		t.Fatalf("不对，我是说: %+v %v", c, ok)
	}
	if txt, ex := c.Rewrite("有哪些视频网站"); txt != "有哪些音乐网站" || ex != "视频" {
		t.Errorf("rewrite: %q %q", txt, ex)
	}
	c, ok = ParseCorrection("我说的不是视频网站，是音乐网站，列一下")
	if !ok || c.X != "视频网站" || c.Y != "音乐网站" || c.Rest != "列一下" {
		t.Fatalf("不是X是Y: %+v", c)
	}
	if txt, ex := c.Rewrite(""); txt != "列一下音乐网站" || ex != "视频" {
		t.Errorf("rewrite X/Y: %q %q", txt, ex)
	}
	if txt := ExtractTopic(txtOrEmpty(c.Rewrite(""))); txt != "音乐" {
		t.Errorf("filler words stripped: %q", txt)
	}
	if c, ok := ParseCorrection("不是视频，是音乐"); !ok || c.X != "视频" || c.Y != "音乐" {
		t.Errorf("short form: %+v", c)
	}
	if c, ok := ParseCorrection("不对"); !ok || !c.Bare {
		t.Errorf("bare: %+v", c)
	}
	if _, ok := ParseCorrection("有哪些视频网站"); ok {
		t.Errorf("not a correction")
	}
	if ExtractTopic("我说的不是视频网站") == "我说 不是视频" {
		t.Errorf("filler must be stripped")
	}
}

func txtOrEmpty(a, _ string) string { return a }

func TestV35StopOnly(t *testing.T) {
	for _, s := range []string{"停", "算了", "取消", "取消吧", "先这样", "不要你测了", "是我记错了"} {
		if !IsStopOnly(s) {
			t.Errorf("want stop: %q", s)
		}
	}
	for _, s := range []string{"不对，我是说音乐网站", "不对", "暂停的视频网站", "不是这个", "停车场网站有哪些", "我说的不是视频网站，是音乐网站，列一下"} {
		if IsStopOnly(s) {
			t.Errorf("must not stop: %q", s)
		}
	}
}

func TestV35SplitIntents(t *testing.T) {
	got := SplitIntents("我想看视频顺便查下新闻再告诉我photopea是啥")
	want := []string{"我想看视频", "查下新闻", "告诉我photopea是啥"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("split: %q", got)
	}
	if got := SplitIntents("有哪些视频网站，然后列一下修图的"); len(got) != 2 {
		t.Errorf("comma + 然后: %q", got)
	}
	for _, s := range []string{"有哪些视频网站", "视频网站还有哪些", "添加 A https://a.com，B https://b.com 到 X"} {
		if p := SplitIntents(s); p != nil {
			t.Errorf("%q must not split: %q", s, p)
		}
	}
}

func TestV35WriteIntent(t *testing.T) {
	for _, s := range []string{"删除 Netflix", "把 Youtube 挪到视频", "添加 https://a.com", "好的", "可以", "Pixlr 不想要了", "帮我整理"} {
		if !HasWriteIntent(s) {
			t.Errorf("want write intent: %q", s)
		}
	}
	for _, s := range []string{"哔哩哔哩", "Youtube 适合看什么", "有哪些视频网站", "第一个是做什么的"} {
		if HasWriteIntent(s) {
			t.Errorf("no write intent: %q", s)
		}
	}
}

func TestV35ListNameFallback(t *testing.T) {
	if got := MdLink("", "https://www.example.com/a"); got != "[www.example.com](https://www.example.com/a)" && got != "[example.com](https://www.example.com/a)" {
		t.Errorf("MdLink empty title: %q", got)
	}
	rows := []TopicRow{{BriefRow: BriefRow{Title: "", URL: "https://v.example.com", Group: "视频资讯"}}, {BriefRow: BriefRow{Title: "Netflix", URL: "https://www.netflix.com", Group: "视频资讯"}}}
	out := RenderList("视频", rows, []TopicRow{{BriefRow: BriefRow{Title: " ", URL: "https://m.example.com"}}})
	if strings.Contains(out, "[](") || strings.Contains(out, "- （视频资讯）") || strings.Contains(out, "、 、") || !strings.Contains(out, "v.example.com") || !strings.Contains(out, "m.example.com") {
		t.Errorf("names must never be empty: %s", out)
	}
	if got := displayTitle("", ""); got == "" {
		t.Errorf("displayTitle never empty")
	}
}

func TestV35DanglingLinks(t *testing.T) {
	cases := map[string]string{
		"推荐 [Perplexity](https://www.per":         "推荐 Perplexity",
		"推荐 [MiniMax](":                           "推荐 MiniMax",
		"推荐 [MiniMax":                             "推荐 MiniMax",
		"- [DNS Leaktest]( 测 DNS 泄露":              "- DNS Leaktest测 DNS 泄露",
		"[A](https://a.com) 和 [B](https://b.com)": "[A](https://a.com) 和 [B](https://b.com)",
		"[QA](https://qa-example.test/path) 完整":   "[QA](https://qa-example.test/path) 完整",
		"空链接 [X]() 后面":                            "空链接 X 后面",
	}
	for in, want := range cases {
		if got := CloseDanglingLinks(in); got != want {
			t.Errorf("CloseDanglingLinks(%q)=%q want %q", in, got, want)
		}
	}
	if got := TidyReply("先看 [Perplexity](https://www.per"); strings.Contains(got, "](") {
		t.Errorf("TidyReply must drop dangling link: %q", got)
	}
}

func TestV35ParseAddOne(t *testing.T) {
	cases := []struct {
		in           string
		title, group string
		ok           bool
	}{
		{"添加 QA-New https://qa.example.com 到图片工具", "QA-New", "图片工具", true},
		{"QA-New https://qa.example.com 加到「视频资讯」分组", "QA-New", "视频资讯", true},
		{"把 https://qa.example.com 添加到图片工具", "", "图片工具", true},
		{"添加 https://qa.example.com", "", "", true},
		{"把 https://qa.example.com 添加到图片工具，名字叫 X，描述写 Y", "", "", false},
		{"添加 A https://a.com、B https://b.com 到 X", "", "", false},
		{"https://qa.example.com 是什么", "", "", false},
	}
	for _, c := range cases {
		a, ok := ParseAddOne(c.in)
		if ok != c.ok || (ok && (a.Title != c.title || a.Group != c.group)) {
			t.Errorf("ParseAddOne(%q)=%+v %v", c.in, a, ok)
		}
	}
}

func TestV35DirectAnswers(t *testing.T) {
	d := v34Panel()
	if r, ok := AnswerBareName(d, "哔哩哔哩"); !ok || !strings.Contains(r, "Bilibili") {
		t.Errorf("bare alias: %q %v", r, ok)
	}
	if _, ok := AnswerBareName(d, "删除 Netflix"); ok {
		t.Errorf("write verbs are not bare names")
	}
	if r, _, ok := AnswerWhatIsName(d, "Canva 是干嘛的"); !ok || !strings.Contains(r, "在线设计修图") {
		t.Errorf("what-is by name: %q", r)
	}
	if r, ok := GroupListDirect(d, "shipin 分组有哪些网站"); !ok || !strings.Contains(r, "视频资讯") || !strings.Contains(r, "Netflix") {
		t.Errorf("pinyin group list: %q", r)
	}
	if r := KnownSiteOutsidePanel("photopea"); !strings.Contains(r, "photopea.com") || !strings.Contains(r, "修图") {
		t.Errorf("outside panel: %q", r)
	}
	if r, ok := RecommendFromList(d, "推荐一个", []MetaSite{{ID: 13, Title: "Youtube"}, {ID: 14, Title: "Netflix"}}); !ok || !strings.Contains(r, "Youtube") {
		t.Errorf("recommend: %q", r)
	}
	if !IsMessyIntent("太乱了") || !IsMessyIntent("面板好乱") || IsMessyIntent("乱码怎么办") {
		t.Errorf("messy intent")
	}
	if !IsUselessDeleteIntent("删掉没用的") || !IsFunIntent("有啥好玩的") {
		t.Errorf("vague intents")
	}
	if !IsContinue("继续") || IsContinue("继续添加 Netflix") {
		t.Errorf("continue")
	}
	if k, rest, ok := ParseTopicReturn("回到刚才修图的，第一个是啥"); !ok || k != "修图" || rest != "第一个是啥" {
		t.Errorf("topic return: %q %q %v", k, rest, ok)
	}
}

func TestV35DeterministicFallbackOnTopic(t *testing.T) {
	d := v34Panel()
	tc := &ToolCtx{Data: d, Search: &SiteSearch{d: d}}
	out := DeterministicFallback(tc, "修图", "模型响应超时")
	if !strings.Contains(out, "Canva") || strings.Contains(out, "Youtube") {
		t.Errorf("修图 fallback must stay on topic: %s", out)
	}
	out = DeterministicFallback(tc, "详细介绍主流视频网站", "模型响应超时")
	if !strings.Contains(out, "Netflix") || strings.Contains(out, "Google Drive") {
		t.Errorf("video fallback: %s", out)
	}
	out = DeterministicFallback(tc, "有没有翻译的站", "模型响应超时")
	if !strings.Contains(out, "没找到「翻译」") {
		t.Errorf("no match must say so: %s", out)
	}
}

func TestV35EnglishIntents(t *testing.T) {
	for in, want := range map[string]string{"list my AI tools": "AI", "show me my video sites": "视频", "What music sites do I have?": "音乐", "list my news websites": "新闻"} {
		if k, ok := EnglishListTopic(in); !ok || k != want {
			t.Errorf("EnglishListTopic(%q)=%q %v want %q", in, k, ok, want)
		}
	}
	if _, ok := EnglishListTopic("list the best AI tools"); ok {
		t.Errorf("conditional english list goes to the model")
	}
	listed := []MetaSite{{ID: 1, Title: "ChatGPT"}, {ID: 2, Title: "Claude"}, {ID: 3, Title: "Kimi"}}
	cases := map[string]string{
		"what about the second one?": "what about 《Claude》?",
		"and the last one":           "and 《Kimi》",
		"tell me about #1":           "tell me about 《ChatGPT》",
	}
	for in, want := range cases {
		if got, refs, _ := ResolveEnglishRefs(in, listed, listed); got != want || len(refs) != 1 {
			t.Errorf("ResolveEnglishRefs(%q)=%q %v", in, got, refs)
		}
	}
	if _, refs, amb := ResolveEnglishRefs("is it free?", listed, listed); len(refs) != 0 || !amb {
		t.Errorf("'it' with several listed is ambiguous")
	}
	if got, refs, _ := ResolveEnglishRefs("is it free?", listed, listed[:1]); len(refs) != 1 || got != "is 《ChatGPT》 free?" {
		t.Errorf("'it' with one recent: %q", got)
	}
	if !IsEnglishWhatIs("what about 《Claude》?") || IsEnglishWhatIs("delete 《Claude》") {
		t.Errorf("english what-is")
	}
	for _, s := range []string{"好的确认", "确认", "确定", "好，执行吧", "确认删除", "ok confirm"} {
		if !IsConfirmPhrase(s) {
			t.Errorf("confirm phrase: %q", s)
		}
	}
	for _, s := range []string{"确认一下 Netflix 在哪个分组", "删除 Netflix", "有哪些视频网站"} {
		if IsConfirmPhrase(s) {
			t.Errorf("not a confirm phrase: %q", s)
		}
	}
	it := Item{Title: "CNN", URL: "https://www.cnn.com", Description: "美国新闻"}
	if realMatch(it, []string{"my", "one", "about", "ai"}) {
		t.Errorf("english noise must not match")
	}
	if !realMatch(Item{Title: "Pixlr", URL: "https://pixlr.com"}, []string{"pixlr"}) {
		t.Errorf("real english word still matches")
	}
}
