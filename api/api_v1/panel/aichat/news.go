package aichat

// v3.4 新闻：多源回退链 + 代理 + 逐源日志（QA：本地 6/6 “没查到”，π 版正常）。
//
// 根因与对策：
//   - 本地服务器在国内，Bing/Google 新闻经常连不上或被 fake-ip 拦；原来只有这两个源，全失败时还提示“换个关键词”。
//   - 现在顺序（中文问题）：新浪滚动新闻 JSON → 中国新闻网 RSS → Bing News RSS → Google News RSS；
//     英文问题：Bing → Google → 新浪 → 中新网。国内两个源免 key、国内直连可用。
//   - 新浪/中新网是按频道拉的，关键词在本地过滤；没有日期的条目保留（排在有日期的后面）。
//   - 每个源记录一行日志：源名、HTTP 状态、条数、失败原因（不记代理地址，代理里可能有密码）。
//   - 全部源都失败 → 明确说“新闻源连不上”，不说“换个关键词”；永远不把 Google 跳转链接当结果。
//   - 代理：环境变量 XPANEL_NEWS_PROXY 或面板 AI 设置 aiConfig.newsProxy（http://、https://、socks5://）。

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// NewsSource 一个新闻源
type NewsSource struct {
	Name string
	// URL 返回这次要拉的地址；filter=true 表示频道是泛的，要按关键词本地过滤
	URL   func(query string, reg NewsRegion) (u string, filter bool)
	Parse func(body string) []newsItem
}

type newsItem struct {
	title, link, source, date, desc string
}

// SourceStat 每个源的结果（日志和测试用）
type SourceStat struct {
	Name   string `json:"name"`
	Status int    `json:"status"`
	Items  int    `json:"items"`
	Kept   int    `json:"kept"`
	Err    string `json:"err,omitempty"`
}

// NewsResult 新闻检索结果
type NewsResult struct {
	Rows      []NewsRow
	Sources   []SourceStat
	AllFailed bool // 所有源都没连上 / 没返回可解析的内容（不是“没匹配到关键词”）
}

var (
	reTechNews    = regexp.MustCompile(`(?i)(科技|互联网|数码|手机|芯片|人工智能|人工智慧|\bai\b|大模型|半导体|tech|technology)`)
	reWorldNews   = regexp.MustCompile(`(国际|世界|外国|全球|海外|world|international)`)
	reChinaNews   = regexp.MustCompile(`(国内|中国|时政|内地)`)
	reFinanceNews = regexp.MustCompile(`(财经|经济|股市|股票|金融|基金|楼市|finance|economy|stock)`)
	reSportsNews  = regexp.MustCompile(`(体育|足球|篮球|nba|cba|奥运|sports?)`)
	reSocietyNews = regexp.MustCompile(`(社会)`)
	reNewsWords   = regexp.MustCompile(`(?i)(新闻|要闻|快讯|头条|消息|资讯|news|latest|today)`)
)

// newsKeywords 去掉“新闻/要闻”这类词后的关键词；频道词（科技/国际…）也算关键词，但频道对上时不再过滤
func newsKeywords(q string) []string {
	s := reNewsWords.ReplaceAllString(q, " ")
	s = reSpaces.ReplaceAllString(s, " ")
	var out []string
	for _, w := range strings.Split(strings.TrimSpace(s), " ") {
		if w = strings.TrimSpace(w); w != "" {
			out = append(out, strings.ToLower(w))
		}
	}
	return out
}

// onlyChannelWords 关键词是不是全是频道词（如只有“科技”）：是的话频道本身就是答案，不再按词过滤
func onlyChannelWords(kws []string, re *regexp.Regexp) bool {
	if len(kws) == 0 {
		return true
	}
	for _, k := range kws {
		if !re.MatchString(k) || runeLen(re.ReplaceAllString(k, "")) > 0 {
			return false
		}
	}
	return true
}

// SinaRollURL 新浪滚动新闻（lid 2515 科技、2509 全部；2511 已停更别用）
var SinaRollURL = "https://feed.mix.sina.com.cn/api/roll/get?pageid=153&lid=%d&num=50&page=1"

// ChinanewsRSS 中国新闻网 RSS（scroll-news、world、china、finance、sports、society、importnews）
var ChinanewsRSS = "https://www.chinanews.com.cn/rss/%s.xml"

func sinaSource() NewsSource {
	return NewsSource{
		Name: "新浪",
		URL: func(q string, _ NewsRegion) (string, bool) {
			kws := newsKeywords(q)
			if reTechNews.MatchString(q) {
				return fmt.Sprintf(SinaRollURL, 2515), !onlyChannelWords(kws, reTechNews)
			}
			return fmt.Sprintf(SinaRollURL, 2509), len(kws) > 0
		},
		Parse: parseSinaRoll,
	}
}

func chinanewsSource() NewsSource {
	return NewsSource{
		Name: "中国新闻网",
		URL: func(q string, _ NewsRegion) (string, bool) {
			kws := newsKeywords(q)
			for _, x := range []struct {
				re   *regexp.Regexp
				feed string
			}{{reWorldNews, "world"}, {reFinanceNews, "finance"}, {reSportsNews, "sports"}, {reSocietyNews, "society"}, {reChinaNews, "china"}} {
				if x.re.MatchString(q) {
					return fmt.Sprintf(ChinanewsRSS, x.feed), !onlyChannelWords(kws, x.re)
				}
			}
			if len(kws) == 0 {
				return fmt.Sprintf(ChinanewsRSS, "importnews"), false
			}
			return fmt.Sprintf(ChinanewsRSS, "scroll-news"), true
		},
		Parse: func(body string) []newsItem {
			var out []newsItem
			for _, it := range rssItems(body) {
				src := it.source
				if src == "" {
					src = "中国新闻网"
				}
				out = append(out, newsItem{title: it.title, link: it.link, source: src, date: it.date, desc: it.desc})
			}
			return out
		},
	}
}

func bingSource() NewsSource {
	return NewsSource{
		Name: "Bing",
		URL: func(q string, reg NewsRegion) (string, bool) {
			return "https://www.bing.com/news/search?format=rss&q=" + url.QueryEscape(q) + "&" + reg.Bing, false
		},
		Parse: parseRSSNews,
	}
}

func googleSource() NewsSource {
	return NewsSource{
		Name: "Google",
		URL: func(q string, reg NewsRegion) (string, bool) {
			return "https://news.google.com/rss/search?q=" + url.QueryEscape(q+" when:3d") + "&" + reg.Google, false
		},
		Parse: parseRSSNews,
	}
}

func parseRSSNews(body string) []newsItem {
	var out []newsItem
	for _, it := range rssItems(body) {
		out = append(out, newsItem{title: it.title, link: it.link, source: it.source, date: it.date, desc: it.desc})
	}
	return out
}

// parseSinaRoll {"result":{"data":[{"title","url","media_name","ctime"}]}}，ctime 是 unix 秒（字符串或数字）
func parseSinaRoll(body string) []newsItem {
	var w struct {
		Result struct {
			Data []struct {
				Title     string          `json:"title"`
				URL       string          `json:"url"`
				MediaName string          `json:"media_name"`
				Ctime     json.RawMessage `json:"ctime"`
				Intro     string          `json:"intro"`
			} `json:"data"`
		} `json:"result"`
	}
	if json.Unmarshal([]byte(body), &w) != nil {
		return nil
	}
	var out []newsItem
	for _, d := range w.Result.Data {
		date := ""
		raw := strings.Trim(string(d.Ctime), `" `)
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
			date = time.Unix(n, 0).UTC().Format(time.RFC3339)
		}
		src := d.MediaName
		if src == "" {
			src = "新浪"
		}
		out = append(out, newsItem{title: DecodeEntities(d.Title), link: d.URL, source: src, date: date, desc: runeSlice(d.Intro, 200)})
	}
	return out
}

// NewsSourcesFor 按问题语言给出源顺序。XPANEL_NEWS_SOURCES（如 "sina,chinanews"）可以改顺序/去掉某些源。
func NewsSourcesFor(query string) []NewsSource {
	all := map[string]NewsSource{"sina": sinaSource(), "chinanews": chinanewsSource(), "bing": bingSource(), "google": googleSource()}
	order := []string{"sina", "chinanews", "bing", "google"}
	if !reCJK.MatchString(query) && strings.TrimSpace(query) != "" {
		order = []string{"bing", "google", "sina", "chinanews"}
	}
	if env := strings.TrimSpace(os.Getenv("XPANEL_NEWS_SOURCES")); env != "" {
		order = nil
		for _, k := range strings.Split(env, ",") {
			if _, ok := all[strings.TrimSpace(k)]; ok {
				order = append(order, strings.TrimSpace(k))
			}
		}
	}
	out := make([]NewsSource, 0, len(order))
	for _, k := range order {
		out = append(out, all[k])
	}
	return out
}

// newsMatch 本地关键词过滤：英文按词、中文按整词或一半以上的二元组
func newsMatch(title, desc string, kws []string) bool {
	if len(kws) == 0 {
		return true
	}
	hay := strings.ToLower(ToSimplified(title + " " + desc))
	for _, k := range kws {
		k = ToSimplified(k)
		if strings.Contains(hay, k) {
			return true
		}
		r := []rune(k)
		if len(r) >= 3 {
			hit := 0
			for i := 0; i+1 < len(r); i++ {
				if strings.Contains(hay, string(r[i:i+2])) {
					hit++
				}
			}
			if hit*2 >= len(r)-1 {
				return true
			}
		}
	}
	return false
}

// isRedirectLink Google News 解不出原文的跳转链接、Bing 的 apiclick：不能当结果给用户
func isRedirectLink(u string) bool {
	pu, err := url.Parse(u)
	if err != nil {
		return true
	}
	h := strings.ToLower(pu.Hostname())
	return h == "news.google.com" || strings.HasSuffix(h, ".google.com") && strings.HasPrefix(pu.Path, "/url") ||
		(strings.HasSuffix(h, "bing.com") && strings.Contains(pu.Path, "apiclick"))
}

// ---------------- 代理 ----------------

var (
	newsTrMu    sync.Mutex
	newsTrCache = map[string]http.RoundTripper{}
)

// NewsProxyFromEnv XPANEL_NEWS_PROXY
func NewsProxyFromEnv() string { return strings.TrimSpace(os.Getenv("XPANEL_NEWS_PROXY")) }

// ValidNewsProxy 只接受 http/https/socks5 代理地址
func ValidNewsProxy(raw string) (*url.URL, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return nil, false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
		return u, true
	}
	return nil, false
}

// ProxyTransport 走指定代理的 Transport（代理地址是主人配置的可信地址，可以在内网；目标网址仍按公网规则校验）
func ProxyTransport(raw string) http.RoundTripper {
	u, ok := ValidNewsProxy(raw)
	if !ok {
		return nil
	}
	newsTrMu.Lock()
	defer newsTrMu.Unlock()
	if t, ok := newsTrCache[u.String()]; ok {
		return t
	}
	d := &net.Dialer{Timeout: 8 * time.Second}
	t := &http.Transport{
		Proxy:                 http.ProxyURL(u),
		DialContext:           d.DialContext,
		MaxIdleConns:          10,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   8 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
	}
	newsTrCache[u.String()] = t
	return t
}

// NewsPerSourceTimeout 单个新闻源的时限（整条链最多 4 个源）
var NewsPerSourceTimeout = 6 * time.Second

// NewsSearchEx 新闻回退链。proxy 为空时读 XPANEL_NEWS_PROXY；都没有就直连（仍受 fake-ip/SSRF 规则约束）。
func NewsSearchEx(ctx context.Context, q, proxy string) NewsResult {
	query := strings.TrimSpace(reSpaces.ReplaceAllString(reNewsClean.ReplaceAllString(q, " "), " "))
	if query == "" {
		query = q
	}
	query = localizeNewsQuery(query)
	reg := NewsRegionFor(query)
	if proxy == "" {
		proxy = NewsProxyFromEnv()
	}
	tr := ProxyTransport(proxy)
	kws := newsKeywords(query)
	cutoff := time.Now().Add(-newsLookback)
	res := NewsResult{AllFailed: true}
	for _, src := range NewsSourcesFor(query) {
		if ctx != nil && ctx.Err() != nil {
			break
		}
		u, filter := src.URL(query, reg)
		st := SourceStat{Name: src.Name}
		r, err := SafeFetch(ctx, u, SafeFetchOptions{MaxBytes: 400 * 1024, Timeout: NewsPerSourceTimeout, Transport: tr,
			Headers: map[string]string{"Accept": "application/json, application/rss+xml, application/xml, text/xml, */*"}})
		if err != nil {
			st.Err = shortErr(err)
			res.Sources = append(res.Sources, st)
			log.Printf("[ai-news] src=%s ok=false status=0 items=0 proxy=%v err=%s", src.Name, tr != nil, st.Err)
			continue
		}
		st.Status = r.Status
		if r.Status != 200 {
			st.Err = fmt.Sprintf("HTTP %d", r.Status)
			res.Sources = append(res.Sources, st)
			log.Printf("[ai-news] src=%s ok=false status=%d items=0 proxy=%v", src.Name, r.Status, tr != nil)
			continue
		}
		items := src.Parse(r.Text)
		st.Items = len(items)
		if len(items) == 0 {
			st.Err = "解析不到条目"
			res.Sources = append(res.Sources, st)
			log.Printf("[ai-news] src=%s ok=false status=%d items=0 proxy=%v err=parse", src.Name, r.Status, tr != nil)
			continue
		}
		res.AllFailed = false // 这个源是通的：之后没结果就是“没匹配到”，不是“连不上”
		type row struct {
			it  newsItem
			t   time.Time
			has bool
		}
		var list []row
		for _, it := range items {
			if it.title == "" || !reHTTPPrefix.MatchString(it.link) {
				continue
			}
			link := UnwrapNewsLink(it.link)
			if isRedirectLink(link) {
				continue
			}
			it.link = link
			if filter && !newsMatch(it.title, it.desc, kws) {
				continue
			}
			t, ok := parseDate(it.date)
			if ok && t.Before(cutoff) {
				continue
			}
			list = append(list, row{it, t, ok})
		}
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].has != list[j].has {
				return list[i].has // 有日期的在前，没日期的保留在后
			}
			return list[i].t.After(list[j].t)
		})
		seen := map[string]bool{}
		var out []NewsRow
		for _, x := range list {
			k := runeSlice(x.it.title, 24)
			if seen[k] {
				continue
			}
			seen[k] = true
			date := ""
			if x.has {
				date = x.t.In(cst).Format("1/2 15:04")
			}
			out = append(out, NewsRow{Title: reTitleTail.ReplaceAllString(x.it.title, ""), URL: x.it.link, Source: x.it.source, Date: date, Snippet: x.it.desc})
			if len(out) >= 8 {
				break
			}
		}
		st.Kept = len(out)
		res.Sources = append(res.Sources, st)
		log.Printf("[ai-news] src=%s ok=true status=%d items=%d kept=%d filter=%v proxy=%v", src.Name, r.Status, st.Items, st.Kept, filter, tr != nil)
		if len(out) > 0 {
			res.Rows = out
			return res
		}
	}
	return res
}

// NewsSearch 兼容旧调用
func NewsSearch(ctx context.Context, q string) []NewsRow {
	return NewsSearchEx(ctx, q, "").Rows
}

// NewsUnreachableMsg 所有源都连不上时给用户的话（不让用户去“换关键词”）
func NewsUnreachableMsg(sources []SourceStat, guest bool) string {
	var names []string
	for _, s := range sources {
		names = append(names, s.Name)
	}
	tried := ""
	if len(names) > 0 {
		tried = "（试了" + strings.Join(names, "、") + "）"
	}
	if guest {
		return "新闻源这会儿都连不上" + tried + "，不是关键词的问题，稍后再试。"
	}
	return "新闻源这会儿都连不上" + tried + "，不是关键词的问题：面板服务器可能不能直连这些站。可以给服务器配置新闻代理（环境变量 XPANEL_NEWS_PROXY，或 AI 设置里的 newsProxy，支持 http:// 和 socks5://）后再试。"
}
