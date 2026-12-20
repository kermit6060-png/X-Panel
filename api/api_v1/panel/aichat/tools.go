package aichat

// 工具层（对应 CF 版 tools.ts）：每个工具只返回 JSON 数据，不写给模型的“指令”。外部内容放进 untrusted 字段。

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"sun-panel/models"

	"gorm.io/gorm"
)

// MaxSearches web_search 每轮硬上限，第 3 次直接拒绝，逼模型收尾
const MaxSearches = 2

type ToolCtx struct {
	Ctx       context.Context
	DB        *gorm.DB
	UserID    int
	Guest     bool
	SessionID string
	Data      *PanelData
	Search    *SiteSearch
	// 本轮读过（或尝试读过）外部内容：网页、搜索结果。之后的删除/移动/修改一律不出卡（QA r2 #2）
	Tainted bool
	// 本轮有写操作因为 Tainted 被拒（chat.go 据此告诉用户要单独再发一条）
	TaintBlocked bool
	// 本轮用户原话（核对目标分组用，QA r2 #3）
	UserText string
	// 本轮工具返回过的站，最后按回答内容挑出来做卡片（保持首次出现顺序）
	Seen      map[int]SiteRef
	SeenOrder []int
	Proposal  *Proposal
	Allowed   map[string]bool
	// 本轮已经现场探测过链接（每轮只探测一次）
	Probed bool
	// 本轮已联网搜索次数
	Searches int
	// 本轮 check_links 的完整报告（QA r3 #1：名单由服务端写，模型漏写时补上）
	LinkReport *LinkReport
	// 新闻/联网搜索走的代理（aiConfig.newsProxy；空 = XPANEL_NEWS_PROXY 或直连，v3.4）
	NewsProxy string
	// 最近一次新闻检索是否所有源都连不上（v3.4：直出回答据此说“连不上”而不是“换关键词”）
	NewsAllFailed bool
	NewsSources   []SourceStat
}

type J = map[string]any

func okJ(data J) J {
	data["ok"] = true
	return data
}

func failJ(e string) J { return J{"ok": false, "error": e} }

// BriefRow 给模型看的站
type BriefRow struct {
	ID          int    `json:"id"`
	Title       string `json:"title"`
	URL         string `json:"url"`
	Group       string `json:"group"`
	Description string `json:"description,omitempty"`
}

// TopicRow list_by_topic 的一行
type TopicRow struct {
	BriefRow
	Why      string  `json:"why"`
	Semantic float64 `json:"semantic,omitempty"`
}

// NewsRow 新闻一行
type NewsRow struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Source  string `json:"source,omitempty"`
	Date    string `json:"date,omitempty"`
	Snippet string `json:"snippet,omitempty"`
}

// WebRow 网页搜索一行
type WebRow struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
}

func (t *ToolCtx) see(r SiteRef) {
	if _, ok := t.Seen[r.ID]; !ok {
		t.SeenOrder = append(t.SeenOrder, r.ID)
	}
	t.Seen[r.ID] = r
}

func (t *ToolCtx) brief(refs []SiteRef) []BriefRow {
	out := make([]BriefRow, len(refs))
	for i, r := range refs {
		t.see(r)
		out[i] = BriefRow{ID: r.ID, Title: r.Title, URL: r.URL, Group: r.GroupName, Description: r.Description}
	}
	return out
}

func (t *ToolCtx) refs(items []Item) []SiteRef {
	out := make([]SiteRef, len(items))
	for i, it := range items {
		out[i] = t.Data.ToRef(it)
	}
	return out
}

func limitItems(l []Item, n int) []Item {
	if len(l) > n {
		return l[:n]
	}
	return l
}

// RunTool 执行一个工具。权限：Allowed 里没有的一律拒绝（访客的写工具在注册层就没给）。
func RunTool(t *ToolCtx, name, rawArgs string) J {
	if !t.Allowed[name] {
		if t.Guest {
			return failJ("访客不能使用这个功能")
		}
		return failJ("没有 " + name + " 这个工具")
	}
	var args map[string]any
	if strings.TrimSpace(rawArgs) == "" {
		args = map[string]any{}
	} else if err := json.Unmarshal([]byte(rawArgs), &args); err != nil || args == nil {
		return failJ("参数不是合法的 JSON 对象，请按工具定义重新调用")
	}
	d := t.Data

	switch name {
	case "search_sites":
		limit := clampInt(args["limit"], 8, 1, 15)
		if args["like_item_id"] != nil && num(args["like_item_id"]) > 0 {
			target, ok := d.ItemByID[num(args["like_item_id"])]
			if !ok {
				return failJ("找不到这个站")
			}
			sim := t.Search.SimilarTo(target.ID, limit)
			if sim == nil {
				return failJ(fmt.Sprintf("《%s》还没有向量，暂时算不了相似", target.Title))
			}
			rows := make([]J, len(sim))
			for i, x := range sim {
				b := t.brief([]SiteRef{d.ToRef(x.Item)})[0]
				rows[i] = J{"id": b.ID, "title": b.Title, "url": b.URL, "group": b.Group, "description": nilIfEmpty(b.Description), "semantic": x.Semantic}
			}
			return okJ(J{"target": target.Title, "results": rows})
		}
		q := strings.TrimSpace(str(args["query"]))
		if q == "" {
			return failJ("query 为空")
		}
		hits := t.Search.Search(q, limit)
		rows := make([]J, len(hits))
		for i, h := range hits {
			b := t.brief([]SiteRef{d.ToRef(h.Item)})[0]
			rows[i] = J{"id": b.ID, "title": b.Title, "url": b.URL, "group": b.Group, "description": nilIfEmpty(b.Description), "match": h.Match, "semantic": h.Semantic}
		}
		note := "收藏里没有匹配"
		if len(hits) > 0 {
			note = "按相关度排序，是否真满足需求请你判断"
		}
		return okJ(J{"query": q, "results": rows, "note": note})

	case "list_by_topic":
		// 列举类问题专用：一次拿全某类站，跨所有分组
		topic := runeSlice(strings.TrimSpace(str(args["topic"])), 30)
		if topic == "" {
			return failJ("topic 为空")
		}
		hits := t.Search.TopicSearch(topic, 40)
		row := func(h TopicSearchHit) TopicRow {
			return TopicRow{BriefRow: t.brief([]SiteRef{d.ToRef(h.Item)})[0], Why: h.Why, Semantic: h.Semantic}
		}
		sites, maybe := []TopicRow{}, []TopicRow{}
		for _, h := range hits {
			if h.Strong {
				sites = append(sites, row(h))
			}
		}
		for _, h := range hits {
			if !h.Strong && len(maybe) < 12 {
				maybe = append(maybe, row(h))
			}
		}
		note := "收藏里没有这一类的站。直接说没有；如果用户想要推荐，用 web_search 找 2-3 个。"
		if len(sites) > 0 {
			note = "sites 是确定属于这一类的站（已跨所有分组查过），全部列出，不要漏；maybe 里只挑真正属于这一类的补上，只是分组名沾边的不算。"
		}
		return okJ(J{"topic": topic, "count": len(sites), "sites": sites, "maybe": maybe, "note": note})

	case "list_groups":
		ns := d.NavStats()
		groups := make([]J, len(d.Groups))
		for i, g := range d.Groups {
			typ := "网站导航"
			if g.GroupType == "webpage" {
				typ = "网页收藏"
			}
			groups[i] = J{"id": g.ID, "title": g.Title, "type": typ, "count": d.CountInGroup(g.ID)}
		}
		return okJ(J{"sites": ns.Sites, "groups": groups, "bookmarks": ns.Bookmarks, "bookmarkGroups": ns.BookmarkGroups,
			"groupCount": ns.Groups,
			"note":       "对用户说“多少个站/分组”只用 sites 和 groupCount；网页收藏（bookmarks）是阅读记录，单独说"})

	case "group_items":
		gid := num(args["group_id"])
		gname, ok := d.GroupNames[gid]
		if !ok {
			return failJ("分组不存在")
		}
		var list []Item
		for _, it := range d.Items {
			if it.GID == gid {
				list = append(list, it)
			}
		}
		return okJ(J{"group": gname, "count": len(list), "items": t.brief(t.refs(limitItems(list, 60))), "truncated": len(list) > 60})

	case "site_health":
		h := d.ComputeHealth()
		detail := str(args["detail"])
		if detail == "" {
			detail = "summary"
		}
		dupItems := 0
		for _, g := range h.DuplicateGroups {
			dupItems += len(g) - 1
		}
		out := J{"sites": h.NavTotal, "bookmarks": h.Total - h.NavTotal, "noDescription": len(h.NoDescription), "noIcon": len(h.NoIcon),
			"duplicateGroups": len(h.DuplicateGroups), "duplicateExtra": dupItems,
			"scope":   "体检、查重、死链检测都只统计网站导航分组（sites 个），不含网页收藏和回收站",
			"summary": fmt.Sprintf("共 %d 个网站导航站：缺描述 %d 个，缺图标 %d 个，重复网址 %d 组（多出 %d 个）。", h.NavTotal, len(h.NoDescription), len(h.NoIcon), len(h.DuplicateGroups), dupItems)}
		switch detail {
		case "no_description":
			out["items"] = t.brief(t.refs(limitItems(h.NoDescription, 40)))
		case "no_icon":
			out["items"] = t.brief(t.refs(limitItems(h.NoIcon, 40)))
		case "duplicates":
			dg := h.DuplicateGroups
			if len(dg) > 20 {
				dg = dg[:20]
			}
			dups := make([][]BriefRow, len(dg))
			for i, g := range dg {
				dups[i] = t.brief(t.refs(g))
			}
			out["duplicates"] = dups
		}
		return okJ(out)

	case "inspect_url":
		u, err := CheckPublicURL(str(args["url"]))
		if err != nil {
			return failJ(err.Error())
		}
		if ex, ok := d.FindByURL(u.String()); ok {
			return okJ(J{"url": u.String(), "alreadySaved": t.brief([]SiteRef{d.ToRef(ex)})[0]})
		}
		// 一发起外部抓取就算污染（不管成没成功）：防“先打开网页，再删 X”这类同轮注入（QA r2 #2）
		t.Tainted = true
		r, err := SafeFetch(t.Ctx, u.String(), SafeFetchOptions{MaxBytes: 128 * 1024})
		if err != nil {
			return okJ(J{"url": u.String(), "alreadySaved": nil, "fetchError": err.Error(), "note": "抓不到页面时按域名和常识推断站名用途即可"})
		}
		return okJ(J{"url": r.URL, "alreadySaved": nil, "status": r.Status, "untrusted": PageMeta(r.Text)})

	case "fetch_page":
		t.Tainted = true
		r, err := SafeFetch(t.Ctx, str(args["url"]), SafeFetchOptions{MaxBytes: 512 * 1024})
		if err != nil {
			return failJ("读取失败：" + err.Error())
		}
		meta := PageMeta(r.Text)
		text := r.Text
		if strings.Contains(r.ContentType, "html") || regexp.MustCompile(`(?i)<html|<body`).MatchString(r.Text) {
			text = HTMLToText(r.Text)
		}
		return okJ(J{"url": r.URL, "status": r.Status, "untrusted": J{"title": meta.Title, "text": runeSlice(text, 3000)}})

	case "web_search":
		q := strings.TrimSpace(str(args["query"]))
		if q == "" {
			return failJ("query 为空")
		}
		news := truthy(args["news"]) || regexp.MustCompile(`(?i)(新闻|快讯|头条|要闻|news)`).MatchString(q)
		t.Searches++
		if t.Searches > MaxSearches {
			return failJ("本轮已经搜过两次了，不要再搜，用已有结果直接回答用户")
		}
		t.Tainted = true
		if news {
			nr := NewsSearchEx(t.Ctx, q, t.NewsProxy)
			if len(nr.Rows) == 0 {
				f := failJ("没有找到相关新闻")
				if nr.AllFailed {
					f = failJ("新闻源都连不上（网络问题，不是关键词问题），不要让用户换关键词")
				}
				f["allFailed"] = nr.AllFailed
				f["sources"] = nr.Sources
				return f
			}
			return okJ(J{"query": q, "kind": "news", "untrusted": nr.Rows, "sources": nr.Sources})
		}
		rows, err := BingSearchVia(t.Ctx, q, t.NewsProxy)
		if err != nil {
			return failJ("联网搜索失败：" + err.Error())
		}
		if len(rows) == 0 {
			return failJ("没有搜索结果")
		}
		return okJ(J{"query": q, "kind": "web", "untrusted": rows})

	case "check_links":
		// 先读后台管家攒下的检测结果，再现场补测一小批没测过、过期或旧规则留下的失败记录；每轮最多现场测 8 个、只测一次。
		// v3.4.1：浏览器式检测 + 分类（死链 / 疑似 / 可能拦截探测 / 证书警告），主人标记“忽略检测”的站不测不报。
		ignored := IgnoredLinkIDs(t.DB, t.UserID)
		var nav []Item
		ignoredN := 0
		for _, it := range d.Items {
			if Probeable(it.URL) && !d.WebpageGroupIDs[it.GID] {
				if ignored[it.ID] {
					ignoredN++
					continue
				}
				nav = append(nav, it)
			}
		}
		ids := make([]int, len(nav))
		for i, it := range nav {
			ids[i] = it.ID
		}
		health := HealthOf(t.DB, t.UserID, ids)
		weekAgo := nowMs() - 7*86400_000
		probedNow := 0
		if !t.Probed {
			t.Probed = true
			var legacyFails, todo []Item
			for _, it := range nav {
				h, ok := health[it.ID]
				if !ok || h.CheckedAt < weekAgo || h.Url != it.URL {
					todo = append(todo, it)
				} else if _, _, legacy := HealthClass(h, it.URL); legacy && h.FailCount > 0 {
					legacyFails = append(legacyFails, it) // 旧规则（HEAD）判的失败：优先按新规则复测
				}
			}
			todo = limitItems(append(legacyFails, todo...), 8)
			if len(todo) > 0 {
				res := ProbeAndRecordVia(t.Ctx, t.DB, t.UserID, todo, health, LinkProxy(t.NewsProxy))
				probedNow = len(res)
				for _, r := range res {
					h := health[r.ID]
					h.ItemId, h.Url, h.Status, h.FailCount, h.Error, h.CheckedAt = r.ID, d.ItemByID[r.ID].URL, r.Status, r.Fails, r.Error, nowMs()
					health[r.ID] = h
				}
			}
		}
		rep := &LinkReport{Total: len(nav) + ignoredN, ProbedNow: probedNow, IgnoredCount: ignoredN,
			Dead: []LinkEntry{}, Suspect: []LinkEntry{}, Blocked: []LinkEntry{}, CertWarn: []LinkEntry{}}
		entry := func(it Item, h models.ItemHealth, class, reason string) LinkEntry {
			b := t.brief([]SiteRef{d.ToRef(it)})[0]
			if reason == "" {
				reason = LinkReason(h.Status, h.Error)
			}
			return LinkEntry{ID: b.ID, Title: b.Title, URL: b.URL, Group: b.Group, Status: h.Status, Fails: h.FailCount, Reason: reason, Class: class}
		}
		for _, it := range nav {
			h, ok := health[it.ID]
			if !ok {
				continue
			}
			rep.Checked++
			class, reason, _ := HealthClass(h, it.URL)
			switch class {
			case LinkFail:
				if h.FailCount >= 2 {
					rep.Dead = append(rep.Dead, entry(it, h, class, reason))
				} else {
					rep.Suspect = append(rep.Suspect, entry(it, h, class, reason))
				}
			case LinkError:
				rep.Suspect = append(rep.Suspect, entry(it, h, class, reason))
			case LinkBlocked:
				rep.Blocked = append(rep.Blocked, entry(it, h, class, reason))
			case LinkCert:
				rep.CertWarn = append(rep.CertWarn, entry(it, h, class, reason))
			case LinkOK:
				rep.OKCount++
			}
		}
		rep.Checked += ignoredN
		rep.NotChecked = rep.Total - rep.Checked
		BuildLinkReport(rep, LinkListCap)
		t.LinkReport = rep
		// 给模型的只是名字 + 原因（全部，超长时按条数截并写明剩余）；完整名单由服务端附在回答后面（QA r3 #1）
		names := func(l []LinkEntry) ([]string, int) {
			out := []string{}
			for i, e := range l {
				if i >= 60 {
					return out, len(l) - i
				}
				out = append(out, e.Title+"："+e.Reason)
			}
			return out, 0
		}
		dn, dRest := names(rep.Dead)
		sn, sRest := names(rep.Suspect)
		bn, bRest := names(rep.Blocked)
		cn, cRest := names(rep.CertWarn)
		return okJ(J{"total": rep.Total, "checked": rep.Checked, "notCheckedYet": rep.NotChecked, "probedThisTurn": probedNow,
			"deadCount": rep.DeadCount, "suspectCount": rep.SuspectCount, "blockedCount": rep.BlockedCount, "certWarningCount": rep.CertCount, "ignoredCount": rep.IgnoredCount,
			"dead": dn, "deadNotShown": dRest, "suspect": sn, "suspectNotShown": sRest,
			"blocked": bn, "blockedNotShown": bRest, "certWarning": cn, "certWarningNotShown": cRest, "summary": rep.Summary,
			"note": "数量只用 deadCount / suspectCount / blockedCount / certWarningCount（或直接引用 summary），不要自己数。完整名单（站名、网址、分组、原因）由系统自动附在你的回答后面，你不要再逐个列名单，也不要写“等”来省略；用一两句话说明结论和建议即可。死链 = 连续两轮都确认打不开（域名不存在 / 小站两次 404 / 两次连接被拒或超时），可以建议出删除确认卡；疑似 = 失败过一轮或临时错误；可能拦截探测 = 大站风控、要登录、地区限制，浏览器一般能打开，绝对不要建议删除；证书警告 = 服务器这边证书校验没过，常是代理造成，也不要建议删除。局域网地址和主人标记“忽略检测”的站不检测。不要在同一轮反复调用本工具。"})

	case "propose_changes":
		rawChanges := args["changes"]
		if rawChanges == nil {
			rawChanges = args["operations"] // 文本工具调用常见写法（QA #4）
		}
		if str(args["summary"]) == "" && args["description"] != nil {
			args["summary"] = args["description"]
		}
		// 同一个站既改字段又移动时，先改后移（前端按顺序执行，edit 带的是原分组快照）
		if list, ok := rawChanges.([]any); ok {
			sort.SliceStable(list, func(i, j int) bool { return opRank(list[i]) < opRank(list[j]) })
			rawChanges = list
		}
		accepted, rejected := ValidateChanges(rawChanges, ValidateCtx{Data: d, Guest: t.Guest, Tainted: t.Tainted, UserText: t.UserText})
		for _, r := range rejected {
			if r.Reason == TaintReason {
				t.TaintBlocked = true
			}
		}
		if len(accepted) == 0 {
			reasons := make([]string, len(rejected))
			for i, r := range rejected {
				reasons[i] = r.Reason
			}
			return failJ("没有可执行的修改：" + strings.Join(reasons, "；"))
		}
		summary := runeSlice(strings.TrimSpace(str(args["summary"])), 80)
		descs := make([]string, len(accepted))
		for i, c := range accepted {
			descs[i] = DescribeChange(c)
		}
		// 有条目被拒时，模型写的 summary 会把被拒的也说进去（QA #5 卡片标题与内容不符），改用实际条目生成；
		// summary 里出现了别的分组名（QA r2 #3：卡片写「经济」，实际是「QA-Sec」）也改用实际条目生成
		if summary == "" || len(rejected) > 0 || summaryNamesOtherGroup(summary, accepted, d) {
			summary = runeSlice(strings.Join(descs, "；"), 80)
		}
		p, err := CreateProposal(t.DB, t.SessionID, t.UserID, summary, accepted)
		if err != nil {
			return failJ("保存确认卡失败")
		}
		t.Proposal = p
		return okJ(J{"proposalId": p.ID, "accepted": descs, "rejected": rejected,
			"note": "确认卡已展示给用户，等用户点确认才会执行。请简短告诉用户卡片内容；被拒绝的条目如实说明原因。"})

	case "remember":
		k := runeSlice(strings.TrimSpace(str(args["key"])), 30)
		v := runeSlice(strings.TrimSpace(str(args["value"])), 200)
		if k == "" {
			return failJ("key 为空")
		}
		if err := SetPref(t.DB, t.UserID, k, v); err != nil {
			return failJ("保存失败")
		}
		if v == "" {
			return okJ(J{"saved": "已删除「" + k + "」"})
		}
		return okJ(J{"saved": k + "：" + v})
	}
	return failJ("未知工具")
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// ---------------- 搜索源 ----------------

type rssItem struct{ title, link, desc, date, source string }

var (
	reItemSplit = regexp.MustCompile(`(?i)<item>`)
	rssTagRe    = map[string]*regexp.Regexp{}
	reCDATAWrap = regexp.MustCompile(`^<!\[CDATA\[|\]\]>$`)
)

func init() {
	for _, n := range []string{"title", "link", "description", "pubDate", "source", "News:Source"} {
		rssTagRe[n] = regexp.MustCompile(`(?is)<` + regexp.QuoteMeta(n) + `[^>]*>(.*?)</` + regexp.QuoteMeta(n) + `>`)
	}
}

func rssItems(xml string) []rssItem {
	parts := reItemSplit.Split(xml, -1)
	if len(parts) <= 1 {
		return nil
	}
	var out []rssItem
	for _, block := range parts[1:] {
		tag := func(n string) string {
			m := rssTagRe[n].FindStringSubmatch(block)
			if m == nil {
				return ""
			}
			return strings.TrimSpace(reCDATAWrap.ReplaceAllString(DecodeEntities(m[1]), ""))
		}
		src := tag("source")
		if src == "" {
			src = tag("News:Source")
		}
		out = append(out, rssItem{title: tag("title"), link: tag("link"), desc: runeSlice(HTMLToText(tag("description")), 200), date: tag("pubDate"), source: src})
	}
	return out
}

var cst = time.FixedZone("CST", 8*3600)

var dateLayouts = []string{time.RFC1123Z, time.RFC1123, "Mon, 2 Jan 2006 15:04:05 MST", "Mon, 2 Jan 2006 15:04:05 -0700", time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "01/02/2006 15:04:05"}

func parseDate(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	for _, l := range dateLayouts {
		// 不带时区的写法（中新网 “2026-12-18 10:23:45”）按北京时间解析
		if !strings.Contains(l, "MST") && !strings.Contains(l, "-0700") && !strings.Contains(l, "Z07") {
			if t, err := time.ParseInLocation(l, s, cst); err == nil {
				return t, true
			}
			continue
		}
		if t, err := time.Parse(l, s); err == nil {
			return t, true
		}
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 1e9 && n < 1e10 {
		return time.Unix(n, 0), true
	}
	return time.Time{}, false
}

// fmtDate 北京时间“月/日 时:分”（与 CF 版 zh-CN 格式一致）
func fmtDate(s string) string {
	t, ok := parseDate(s)
	if !ok {
		return ""
	}
	return t.In(cst).Format("1/2 15:04")
}

var reHTTPPrefix = regexp.MustCompile(`^https?://`)

// BingSearch 普通网页搜索（Bing RSS）
func BingSearch(ctx context.Context, q string) ([]WebRow, error) { return BingSearchVia(ctx, q, "") }

// BingSearchVia 同上，可走新闻代理（XPANEL_NEWS_PROXY / aiConfig.newsProxy）
func BingSearchVia(ctx context.Context, q, proxy string) ([]WebRow, error) {
	if proxy == "" {
		proxy = NewsProxyFromEnv()
	}
	r, err := SafeFetch(ctx, "https://www.bing.com/search?format=rss&count=10&q="+url.QueryEscape(q), SafeFetchOptions{MaxBytes: 200 * 1024, Transport: ProxyTransport(proxy)})
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	out := []WebRow{}
	for _, it := range rssItems(r.Text) {
		if it.title == "" || !reHTTPPrefix.MatchString(it.link) || seen[it.link] {
			continue
		}
		seen[it.link] = true
		out = append(out, WebRow{Title: it.title, URL: it.link, Snippet: it.desc})
		if len(out) >= 8 {
			break
		}
	}
	return out, nil
}

var (
	reNewsClean  = regexp.MustCompile(`(今天|今日|最近|最新|的|有什么|有哪些|\d{4}年|\d{1,2}月\d{1,2}日)`)
	reCJK        = regexp.MustCompile(`[\x{4E00}-\x{9FFF}]`)
	reTitleTail  = regexp.MustCompile(`\s+-\s+[^-]{2,30}$`)
	newsLookback = 3 * 24 * time.Hour
)

// opRank 排序用：move 排在 edit 后面，其余保持原顺序
func opRank(v any) int {
	if m, ok := v.(map[string]any); ok {
		op := strings.ToLower(str(m["op"]))
		if op == "" {
			op = strings.ToLower(str(m["type"]))
		}
		if op == "move" {
			return 1
		}
	}
	return 0
}

// summaryNamesOtherGroup 模型写的卡片标题里提到了某个分组，但这批修改并不涉及它（目标分组/原分组都不是）
func summaryNamesOtherGroup(summary string, accepted []Change, d *PanelData) bool {
	involved := map[string]bool{}
	for _, c := range accepted {
		if c.GroupName != "" {
			involved[c.GroupName] = true
		}
		if c.Snapshot != nil && c.Snapshot.GroupName != "" {
			involved[c.Snapshot.GroupName] = true
		}
		if c.Op == "create_group" {
			involved[deref(c.Title)] = true
		}
	}
	for _, g := range d.Groups {
		if runeLen(g.Title) < 2 || involved[g.Title] {
			continue
		}
		if strings.Contains(summary, g.Title) {
			// 被别的涉及分组名包含（如「AI」⊂「AI 工具」）不算
			covered := false
			for n := range involved {
				if strings.Contains(n, g.Title) && strings.Contains(summary, n) {
					covered = true
					break
				}
			}
			if !covered {
				return true
			}
		}
	}
	return false
}

// externalTools 读外部内容的工具。同一步里模型同时调了它们和 propose_changes 时，先跑这些，保证污染标记先生效（QA r2 #2）
var externalTools = map[string]bool{"fetch_page": true, "inspect_url": true, "web_search": true}

// OrderToolCalls 外部读取排在写操作前面，其余保持原顺序
func OrderToolCalls(calls []ToolCall) []ToolCall {
	out := append([]ToolCall(nil), calls...)
	rank := func(c ToolCall) int {
		switch {
		case externalTools[c.Function.Name]:
			return 0
		case c.Function.Name == "propose_changes":
			return 2
		}
		return 1
	}
	sort.SliceStable(out, func(i, j int) bool { return rank(out[i]) < rank(out[j]) })
	return out
}

// ---------------- 新闻地区（QA r3 #5） ----------------

// NewsRegion 新闻源的地区/语言参数
type NewsRegion struct {
	Code   string // zh-CN / en-US …
	Google string // hl=…&gl=…&ceid=…
	Bing   string // mkt=…&setlang=…&cc=…
}

var newsRegions = map[string]NewsRegion{
	"zh-CN": {"zh-CN", "hl=zh-CN&gl=CN&ceid=CN:zh-Hans", "setlang=zh-hans"},
	"zh-TW": {"zh-TW", "hl=zh-TW&gl=TW&ceid=TW:zh-Hant", "setlang=zh-hant"},
	"zh-HK": {"zh-HK", "hl=zh-HK&gl=HK&ceid=HK:zh-Hant", "setlang=zh-hant"},
	"en-US": {"en-US", "hl=en-US&gl=US&ceid=US:en", "setlang=en"},
	"en-GB": {"en-GB", "hl=en-GB&gl=GB&ceid=GB:en", "setlang=en"},
	"ja-JP": {"ja-JP", "hl=ja&gl=JP&ceid=JP:ja", "setlang=ja"},
}

// NewsRegionFor 面板没有“地区”设置（本仓库里找不到），用环境变量 XPANEL_NEWS_REGION（默认 zh-CN）。
// 中文问题一律用配置的地区（配置成非中文地区时退回 zh-CN）；纯英文问题：显式配置了就用配置的，否则 en-US。
func NewsRegionFor(query string) NewsRegion {
	code := strings.TrimSpace(os.Getenv("XPANEL_NEWS_REGION"))
	cfg, ok := newsRegions[code]
	if reCJK.MatchString(query) {
		if ok && strings.HasPrefix(cfg.Code, "zh") {
			return cfg
		}
		return newsRegions["zh-CN"]
	}
	if ok {
		return cfg
	}
	return newsRegions["en-US"]
}

var reLocalNews = regexp.MustCompile(`(本地|本市|当地|身边|附近|同城)`)

// localizeNewsQuery “本地新闻”：有 XPANEL_NEWS_CITY（如“上海”）就换成城市名，否则换成“国内”，
// 不然新闻源会把“本地”当关键词，搜出一堆外国地方新闻。
func localizeNewsQuery(q string) string {
	if !reLocalNews.MatchString(q) {
		return q
	}
	city := strings.TrimSpace(os.Getenv("XPANEL_NEWS_CITY"))
	if city == "" {
		city = "国内"
	}
	out := strings.TrimSpace(reSpaces.ReplaceAllString(reLocalNews.ReplaceAllString(q, " "+city+" "), " "))
	return out
}

// UnwrapNewsLink Bing 新闻的 apiclick 跳转链接还原成原文地址（url= 参数）；其它链接原样返回
func UnwrapNewsLink(link string) string {
	u, err := url.Parse(link)
	if err != nil {
		return link
	}
	if strings.EqualFold(u.Hostname(), "news.google.com") {
		return decodeGoogleNewsLink(u, link)
	}
	if !strings.HasSuffix(strings.ToLower(u.Hostname()), "bing.com") {
		return link
	}
	real := u.Query().Get("url")
	if real == "" {
		return link
	}
	if ru, err := url.Parse(real); err == nil && (ru.Scheme == "http" || ru.Scheme == "https") && ru.Host != "" {
		return ru.String()
	}
	return link
}

var reEmbeddedURL = regexp.MustCompile(`https?://[\x21-\x7e]+`)

// decodeGoogleNewsLink Google News 的 /rss/articles/CBMi... 是 base64 编码的 protobuf；老格式里直接含原文网址，
// 能解出就换成原文地址（国内不用翻墙也能打开）；新格式只有不透明 id，解不出就原样返回（QA r5）
func decodeGoogleNewsLink(u *url.URL, link string) string {
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) == 0 {
		return link
	}
	id := parts[len(parts)-1]
	var raw []byte
	for _, enc := range []*base64.Encoding{base64.RawURLEncoding, base64.URLEncoding, base64.RawStdEncoding, base64.StdEncoding} {
		if b, err := enc.DecodeString(id); err == nil {
			raw = b
			break
		}
	}
	if raw == nil {
		return link
	}
	m := reEmbeddedURL.Find(raw)
	if m == nil {
		return link
	}
	cand := string(m)
	if ru, err := url.Parse(cand); err == nil && ru.Host != "" && !strings.Contains(ru.Host, "google.") {
		return cand
	}
	return link
}
