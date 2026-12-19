package aichat

// 类别召回 + 意图识别（对应 CF 版 topics.ts，v3.3 词表）。
// 「列出所有视频网站」不能只看分组名：Youtube 在「谷歌」组、抖音描述里没有“视频”二字。
// 做法：类别词表（中英文词 + 代表域名）扫全部站，再叠加向量相似度；分组名只算弱信号。

import (
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
)

type Topic struct {
	Key   string
	Words []string
	Hosts []string
}

// Topics 词表：words 命中标题/描述/域名，hosts 命中域名（最强信号）。
var Topics = []Topic{
	{Key: "视频",
		Words: []string{"视频", "影视", "电影", "电视剧", "剧集", "追剧", "番剧", "动漫", "直播", "流媒体", "短视频", "纪录片", "video", "movie", "film", "stream", "tv", "anime"},
		Hosts: []string{"youtube.com", "youtu.be", "bilibili.com", "netflix.com", "disneyplus.com", "max.com", "hbomax.com", "tiktok.com", "douyin.com", "iqiyi.com", "youku.com", "v.qq.com", "mgtv.com", "kuaishou.com", "ixigua.com", "twitch.tv", "vimeo.com", "hulu.com", "primevideo.com", "tv.apple.com", "crunchyroll.com", "dailymotion.com", "acfun.cn", "huya.com", "douyu.com", "nicovideo.jp", "paramountplus.com", "peacocktv.com", "viu.com", "wetv.vip", "iq.com", "jellyfin", "plex.tv", "emby"}},
	{Key: "音乐",
		Words: []string{"音乐", "歌曲", "听歌", "播客", "电台", "music", "podcast", "radio"},
		Hosts: []string{"music.163.com", "y.qq.com", "spotify.com", "music.apple.com", "music.youtube.com", "soundcloud.com", "kugou.com", "kuwo.cn", "xiami.com", "ximalaya.com", "tidal.com", "deezer.com", "bandcamp.com"}},
	{Key: "AI",
		Words: []string{"ai", "人工智能", "人工智慧", "大模型", "模型", "对话", "聊天机器人", "chatbot", "llm", "gpt", "智能体", "agent"},
		Hosts: []string{"chatgpt.com", "openai.com", "claude.ai", "anthropic.com", "gemini.google.com", "aistudio.google.com", "deepseek.com", "kimi.com", "kimi.moonshot.cn", "moonshot.cn", "doubao.com", "tongyi.aliyun.com", "qianwen", "chatglm.cn", "zhipuai", "yiyan.baidu.com", "perplexity.ai", "poe.com", "huggingface.co", "midjourney.com", "jimeng", "grok.com", "x.ai", "mistral.ai", "copilot.microsoft.com", "notebooklm.google", "yuanbao.tencent.com", "metaso.cn"}},
	{Key: "修图",
		// 不放“设计/design/海报”这类泛词：会把“智能创意设计工具”之类误当修图站
		Words: []string{"修图", "图片编辑", "图像编辑", "照片编辑", "p图", "抠图", "滤镜", "美图", "photo editor", "image editor", "photoshop", "retouch"},
		Hosts: []string{"photopea.com", "canva.com", "pixlr.com", "fotor.com", "remove.bg", "gaoding.com", "chuangkit.com", "figma.com", "photoroom.com", "befunky.com", "meitu.com", "tinypng.com", "squoosh.app", "cleanup.pictures"}},
	{Key: "新闻",
		Words: []string{"新闻", "资讯", "快讯", "时报", "日报", "头条", "报道", "news", "times", "post", "daily"},
		Hosts: []string{"nytimes.com", "cn.nytimes.com", "cnn.com", "bbc.com", "bbc.co.uk", "reuters.com", "apnews.com", "theguardian.com", "wsj.com", "ft.com", "bloomberg.com", "economist.com", "zaobao.com", "thepaper.cn", "toutiao.com", "news.google.com", "news.qq.com", "sina.com.cn", "163.com", "ifeng.com", "caixin.com", "dw.com", "rfi.fr", "nikkei.com", "washingtonpost.com", "news.ycombinator.com", "36kr.com", "ithome.com", "solidot.org"}},
	{Key: "购物",
		Words: []string{"购物", "电商", "商城", "比价", "shop", "store", "mall"},
		Hosts: []string{"taobao.com", "tmall.com", "jd.com", "pinduoduo.com", "amazon.", "ebay.com", "aliexpress.com", "smzdm.com", "xianyu", "goofish.com", "walmart.com", "shein.com", "temu.com"}},
	{Key: "社交",
		Words: []string{"社交", "社区", "论坛", "微博", "social", "forum", "community"},
		Hosts: []string{"weibo.com", "weibo.cn", "twitter.com", "x.com", "facebook.com", "instagram.com", "reddit.com", "threads.net", "xiaohongshu.com", "douban.com", "zhihu.com", "tieba.baidu.com", "v2ex.com", "linkedin.com", "discord.com", "telegram.org", "t.me", "mastodon", "bsky.app"}},
	{Key: "开发",
		Words: []string{"代码", "编程", "开发", "开源", "程序员", "code", "developer", "git", "api", "docs", "devops"},
		Hosts: []string{"github.com", "gitlab.com", "gitee.com", "stackoverflow.com", "npmjs.com", "pypi.org", "developer.mozilla.org", "vercel.com", "netlify.com", "cloudflare.com", "docker.com", "hub.docker.com", "codepen.io", "leetcode", "juejin.cn", "csdn.net", "cnblogs.com", "segmentfault.com", "replit.com"}},
	{Key: "网盘",
		Words: []string{"网盘", "云盘", "云存储", "下载", "资源", "drive", "cloud storage", "download", "torrent"},
		Hosts: []string{"drive.google.com", "pan.baidu.com", "aliyundrive.com", "alipan.com", "onedrive.live.com", "dropbox.com", "mega.nz", "123pan.com", "quark.cn", "lanzou", "icloud.com", "box.com"}},
	{Key: "翻译",
		Words: []string{"翻译", "词典", "字典", "translate", "translator", "dictionary"},
		Hosts: []string{"translate.google", "deepl.com", "fanyi.baidu.com", "fanyi.youdao.com", "youdao.com", "bing.com/translator", "papago.naver.com", "dict.cn", "merriam-webster.com", "dictionary.cambridge.org"}},
	{Key: "金融",
		Words: []string{"金融", "财经", "股票", "基金", "理财", "行情", "加密", "币", "finance", "stock", "crypto", "market", "trading"},
		Hosts: []string{"finance.yahoo.com", "xueqiu.com", "eastmoney.com", "investing.com", "tradingview.com", "coinmarketcap.com", "coingecko.com", "binance.com", "okx.com", "futunn.com", "bloomberg.com", "wsj.com", "jin10.com", "sina.com.cn/finance"}},
	{Key: "邮箱",
		Words: []string{"邮箱", "邮件", "mail", "email", "inbox"},
		Hosts: []string{"mail.google.com", "gmail.com", "outlook.live.com", "outlook.com", "mail.qq.com", "mail.163.com", "proton.me", "mail.yahoo.com", "icloud.com/mail"}},
	{Key: "搜索",
		Words: []string{"搜索引擎", "百科", "search engine", "wiki"},
		Hosts: []string{"google.com/", "baidu.com", "bing.com", "duckduckgo.com", "sogou.com", "so.com", "yandex.", "search.yahoo.com", "wikipedia.org", "baike.baidu.com", "baike.com"}},
	{Key: "网络工具",
		Words: []string{"测速", "ip", "dns", "泄露", "网络", "ping", "whois", "域名", "speedtest", "network", "proxy", "vpn"},
		Hosts: []string{"speedtest.net", "fast.com", "browserleaks.com", "ipleak.net", "ip.sb", "ipinfo.io", "whatismyip", "dnsleaktest.com", "test-ipv6.com", "ipv6.google.com", "whois", "cloudflare.com/cdn-cgi/trace", "itdog.cn", "boce.com"}},
}

func init() {
	// v3.5 #19：「有啥好玩的」要能找到游戏站
	Topics = append(Topics, Topic{Key: "游戏",
		Words: []string{"游戏", "手游", "网游", "单机", "主机游戏", "电竞", "game", "games", "gaming", "steam"},
		Hosts: []string{"steampowered.com", "steamcommunity.com", "epicgames.com", "4399.com", "7k7k.com", "taptap.cn", "taptap.io", "nintendo.com", "playstation.com", "xbox.com", "gamersky.com", "3dmgame.com", "itch.io", "ign.com", "gog.com", "ea.com", "blizzard.com", "mihoyo.com", "hoyoverse.com"}})
}

// topicAliases 有序（与 TS Object.entries 顺序一致，先命中先用）。
var topicAliases = [][2]string{
	{"影视", "视频"}, {"电影", "视频"}, {"追剧", "视频"}, {"流媒体", "视频"}, {"直播", "视频"}, {"短视频", "视频"}, {"动漫", "视频"}, {"番剧", "视频"}, {"看剧", "视频"},
	{"人工智能", "AI"}, {"人工智慧", "AI"}, {"大模型", "AI"}, {"聊天机器人", "AI"}, {"ai", "AI"},
	{"图片编辑", "修图"}, {"p图", "修图"}, {"ps", "修图"}, {"抠图", "修图"}, {"图片处理", "修图"}, {"美图", "修图"},
	{"搜索引擎", "搜索"}, {"百科", "搜索"},
	{"资讯", "新闻"}, {"媒体", "新闻"}, {"报纸", "新闻"},
	{"电商", "购物"}, {"买东西", "购物"},
	{"社区", "社交"}, {"论坛", "社交"},
	{"编程", "开发"}, {"程序", "开发"}, {"代码", "开发"}, {"开源", "开发"},
	{"云盘", "网盘"}, {"下载", "网盘"}, {"存储", "网盘"},
	{"词典", "翻译"},
	{"财经", "金融"}, {"股票", "金融"}, {"理财", "金融"}, {"加密货币", "金融"}, {"炒股", "金融"},
	{"邮件", "邮箱"},
	{"测速", "网络工具"}, {"网络", "网络工具"}, {"dns", "网络工具"},
	{"歌", "音乐"}, {"听歌", "音乐"}, {"播客", "音乐"},
	{"手游", "游戏"}, {"网游", "游戏"}, {"电竞", "游戏"}, {"玩游戏", "游戏"},
}

var (
	reTopicPunct = regexp.MustCompile(`[？?！!。，,、；;：:"'“”‘’（）()【】\[\]]`)
	reTopicStop  = regexp.MustCompile(`(?i)(我说的|我是说|我的意思是|我要的是|我想要|我想看|我想找|想看|想找|给我看|而是|不是|不对|分组|请|帮我|帮忙|给我|麻烦|一下|列出|列一下|列举|罗列|看看|找找|找一下|找|推荐|所有|全部|全都|一共|总共|我的|你的|面板|收藏|这个|里面|里|中|有没有|有哪些|有什么|哪些|什么|好用的|好用|常用的|不错的|靠谱的|的|类|类型|相关|方面|几个|几款|几家|一些|那些|网站|网址|站点|站|工具|平台|应用|组)`)
	reTopicApps  = regexp.MustCompile(`(?i)\bapps?\b`)
	reShortEn    = regexp.MustCompile(`^[a-z]{1,3}$`)
)

// ExtractTopic 从问题里抠出类别词：「列出所有视频类网站」→「视频」；「有什么好用的修图网站」→「修图」
func ExtractTopic(text string) string {
	s := reTopicPunct.ReplaceAllString(text, " ")
	s = reTopicStop.ReplaceAllString(s, " ")
	s = reTopicApps.ReplaceAllString(s, " ")
	return strings.TrimSpace(reSpaces.ReplaceAllString(s, " "))
}

var wordRe sync.Map

// wordHit 英文短词按词边界匹配，避免 tv 命中 itvhub 之类
func wordHit(s, w string) bool {
	if reShortEn.MatchString(w) {
		re, ok := wordRe.Load(w)
		if !ok {
			re, _ = wordRe.LoadOrStore(w, regexp.MustCompile(`(^|[^a-z])`+regexp.QuoteMeta(w)+`([^a-z]|$)`))
		}
		return re.(*regexp.Regexp).MatchString(s)
	}
	return strings.Contains(s, w)
}

func findTopic(key string) *Topic {
	for i := range Topics {
		if Topics[i].Key == key {
			return &Topics[i]
		}
	}
	return nil
}

func TopicOf(query string) *Topic {
	q := strings.TrimSpace(strings.ToLower(query))
	if q == "" {
		return nil
	}
	for i := range Topics {
		k := strings.ToLower(Topics[i].Key)
		if q == k || strings.Contains(q, k) {
			return &Topics[i]
		}
	}
	for _, a := range topicAliases {
		if wordHit(q, strings.ToLower(a[0])) {
			return findTopic(a[1])
		}
	}
	return nil
}

// topicHost 主机名 + 路径，去 www.，小写
func topicHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return strings.ToLower(raw)
	}
	p := u.Path
	if p == "" {
		p = "/"
	}
	return strings.TrimPrefix(strings.ToLower(u.Hostname()+p), "www.")
}

// HostMatch 词表里以 / 结尾的域名只匹配根域（google.com/ 不命中 gemini.google.com），其余按包含匹配
func HostMatch(host, h string) bool {
	if strings.HasSuffix(h, "/") {
		return strings.HasPrefix(host, h)
	}
	return strings.Contains(host, h)
}

type TopicHit struct {
	Item  Item
	Score int
	Why   string
}

// TopicKeywordHits 关键词层召回：扫全部分组。
// 域名命中 5 分，标题命中 3 分，描述命中 2 分，分组名命中只给 1 分（防止「视频资讯」组里的今日头条被当成视频站）。
func TopicKeywordHits(d *PanelData, query string) []TopicHit {
	topic := TopicOf(query)
	var words []string
	seen := map[string]bool{}
	add := func(w string) {
		if !seen[w] {
			seen[w] = true
			words = append(words, w)
		}
	}
	if q := strings.ToLower(query); runeLen(q) >= 2 {
		add(q)
	}
	var hosts []string
	if topic != nil {
		for _, w := range topic.Words {
			add(strings.ToLower(w))
		}
		hosts = topic.Hosts
	}
	var out []TopicHit
	for _, it := range d.Items {
		host := topicHost(it.URL)
		title := strings.ToLower(it.Title)
		desc := strings.ToLower(it.Description)
		group := strings.ToLower(d.GroupNames[it.GID])
		score, why := 0, ""
		for _, h := range hosts {
			if HostMatch(host, h) {
				score += 5
				why = "域名"
				break
			}
		}
		for _, w := range words {
			if wordHit(title, w) {
				score += 3
				if why == "" {
					why = "站名"
				}
				break
			}
			if wordHit(desc, w) {
				score += 2
				if why == "" {
					why = "描述"
				}
				break
			}
		}
		if score == 0 {
			for _, w := range words {
				if runeLen(w) >= 2 && strings.Contains(group, w) {
					score, why = 1, "只有分组名沾边"
					break
				}
			}
		}
		if score > 0 {
			out = append(out, TopicHit{Item: it, Score: score, Why: why})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	return out
}

type Intent struct {
	Kind  string // list | news
	Topic string
	Query string
}

var (
	reNewsIntent = regexp.MustCompile(`(?i)(新闻|快讯|头条|要闻|最新消息|发生了什么|news)`)
	reSiteWords  = regexp.MustCompile(`(网站|站点|收藏)`)
	reWriteVerbs = regexp.MustCompile(`(删除|删掉|删了|移到|移动|挪到|添加|加到|加入|收藏到|改名|改成|重命名|修改|编辑|置顶)`)
	reListIntent = regexp.MustCompile(`(列出|列一下|列举|所有|全部|有哪些|有什么|推荐|哪些|找.{0,6}(网站|站))`)
	reListObj    = regexp.MustCompile(`(网站|站点|站|工具|平台|分组|组|收藏)`)
	reWantsAll   = regexp.MustCompile(`(列出|列一下|列举|所有|全部)`)
	reNewsStop   = regexp.MustCompile(`(?i)(查下|看下|搜下|今天|今日|昨天|最近|最新|这几天|有什么|有哪些|有没有|帮我|给我|看看|查一下|查查|搜一下|说说|讲讲|一下|的|吗|呢|？|\?|。|！|!|新闻|快讯|要闻|头条|消息|最新消息|发生了什么|news)`)
)

// DetectIntent 意图：列举类 / 新闻类。命中时服务端先把数据查好，省掉模型一轮“决定调工具”的时间。
func DetectIntent(text string) *Intent {
	t := ToSimplified(strings.TrimSpace(text)) // 不走全归一化：会把 AI 小写，类别词要保原样
	if runeLen(t) > 60 {
		return nil
	}
	// 带写操作动词的（“删除今日头条”“把头条移到…”）是在说站，不是要看新闻（QA r3 测试中发现）
	if reNewsIntent.MatchString(t) && !reSiteWords.MatchString(t) && !reWriteVerbs.MatchString(t) {
		topic := NewsQuery(t)
		q := "新闻 要闻"
		if topic != "" {
			q = topic + " 新闻"
		}
		return &Intent{Kind: "news", Query: q}
	}
	if reListIntent.MatchString(t) && reListObj.MatchString(t) {
		topic := ExtractTopic(t)
		// v3.5 #10/#11：错别字（视屏）、拼音（shipin）、繁体映射到类别
		if topic != "" && TopicOf(topic) == nil {
			if lt := ResolveTopicLoose(topic); lt != nil {
				topic = lt.Key
			}
		}
		if topic != "" && runeLen(topic) <= 12 {
			return &Intent{Kind: "list", Topic: topic}
		}
	}
	return nil
}

// BelongsElsewhere 这个站是否明确属于另一个类别（域名命中别的类）。“可能也算”里要排除它们。
func BelongsElsewhere(rawURL, topicKey string) bool {
	host := topicHost(rawURL)
	for _, t := range Topics {
		if t.Key == topicKey {
			continue
		}
		for _, h := range t.Hosts {
			if HostMatch(host, h) {
				return true
			}
		}
	}
	return false
}

// PickMaybe 「可能也算」：门槛 = max(0.6, 确定项语义分中位数)，排除属于别的类的站，最多 3 个
func PickMaybe(topic string, strong, maybe []TopicRow) []TopicRow {
	key := topic
	if t := TopicOf(topic); t != nil {
		key = t.Key
	}
	var sems []float64
	for _, x := range strong {
		if x.Semantic > 0 {
			sems = append(sems, x.Semantic)
		}
	}
	sort.Float64s(sems)
	median := 0.0
	if len(sems) > 0 {
		median = sems[len(sems)/2]
	}
	bar := 0.6
	if median > bar {
		bar = median
	}
	var out []TopicRow
	for _, m := range maybe {
		if m.Semantic >= bar && !BelongsElsewhere(m.URL, key) {
			out = append(out, m)
			if len(out) == 3 {
				break
			}
		}
	}
	return out
}

// NewsQuery 新闻意图里抠出搜索词。「今天有什么科技新闻？」→「科技」；什么都不剩就返回空
func NewsQuery(text string) string {
	s := reNewsStop.ReplaceAllString(text, " ")
	return strings.TrimSpace(reSpaces.ReplaceAllString(s, " "))
}
