package aichat

// 提速版（local-speed，2026-12-19）：按博客 AI 的套路改导航 AI。
//
//   1. 单次调用：服务端先从全部收藏里挑候选站（关键词 + 模糊 + 向量，前 12 个），再加上上一轮列出的站
//      （「第二个」「它」「这些」要靠它们），放进提示词，只调一次模型、流式输出；工具最多一轮 + 收尾一轮。
//      计数、查重、体检、整理、按分组列举、新闻仍由服务端对全部站点计算，不交给模型。
//   2. 更多明确意图不走模型：分组计数、列出某分组、按名字找站（错别字/繁体/拼音走 fuzzy.go）、
//      移动时站名有歧义 → 直接问。写操作仍然只走确认卡；访客不能写；普通用户只看得到自己的分组（LoadPanel 按 user_id）。
//   3. 一轮硬时限真正兜住用户等待：模型、工具都挂在本轮的 deadline 上；入口另有看门狗（handlers.go TurnWithWatchdog，沿用 v3.5 的 WatchdogSlack/WatchdogReply）。

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
)

// SingleCallEnabled 单次调用模式（默认开；XPANEL_AI_SINGLE_CALL=0 退回旧的多轮工具模式，仅供排障）
var SingleCallEnabled = envBool("XPANEL_AI_SINGLE_CALL", true)

const (
	// FastMaxSteps 单次调用模式下模型最多调用几次：一轮工具 + 一轮收尾
	FastMaxSteps = 2
	// PreselectCap 服务端预选的候选站个数（上一轮列出的站另算，不占名额）
	PreselectCap = 12
)

var (
	// EmptyRetryMinLeft 模型空回时，剩余时间够这么多才同模型再要一次
	EmptyRetryMinLeft = 4 * time.Second
	// FallbackMinLeft 主模型失败后，剩余时间够这么多才换 Gemma 兜底
	FallbackMinLeft = 6 * time.Second
)

// ErrEmptyReply 模型连续空回（同模型重试、兜底模型都没给出内容）
var ErrEmptyReply = ErrUserFacing{"AI 模型这次没有给出回答"}

func envBool(name string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "0", "false", "off", "no":
		return false
	case "1", "true", "on", "yes":
		return true
	}
	return def
}

// ---------------- 候选站预选 ----------------

// Preselected 预选结果：Prev 是上一轮列出的站（按原顺序，始终带上），Hits 是这句话检索出的相关站（最多 PreselectCap 个）
type Preselected struct {
	Prev []SiteRef
	Hits []SiteRef
}

// All 全部候选（Prev 在前）
func (p Preselected) All() []SiteRef { return append(append([]SiteRef{}, p.Prev...), p.Hits...) }

// PreselectSites 服务端预选候选站：上一轮列出的站（listed，其次 recent）+ 本轮指代到的站 + 检索前 12。
// 检索用已有的 SiteSearch（关键词 + 向量，向量超时自动降级为关键词），名字类的再用 ResolveItem 补错别字/繁体/拼音。
func PreselectSites(tc *ToolCtx, text string, prev ...[]MetaSite) Preselected {
	out := Preselected{}
	if tc == nil || tc.Data == nil {
		return out
	}
	got := map[int]bool{}
	for _, l := range prev {
		for _, m := range l {
			if got[m.ID] {
				continue
			}
			if it, ok := tc.Data.ItemByID[m.ID]; ok {
				got[m.ID] = true
				out.Prev = append(out.Prev, tc.Data.ToRef(it))
			}
		}
	}
	q := strings.TrimSpace(text)
	if q == "" {
		return out
	}
	add := func(it Item) bool {
		if got[it.ID] || len(out.Hits) >= PreselectCap {
			return false
		}
		got[it.ID] = true
		out.Hits = append(out.Hits, tc.Data.ToRef(it))
		return true
	}
	// 名字模糊匹配（错别字、繁体、拼音、别名）：查询里能抠出站名时优先放进候选
	if name := cleanName(reFindLead.ReplaceAllString(NormalizeIntentText(q), "")); name != "" && runeLen(name) <= 24 {
		if _, ms, _ := ResolveItem(tc.Data, name); len(ms) > 0 {
			for i, m := range ms {
				if i >= 4 || m.Score < 70 {
					break
				}
				add(m.Item)
			}
		}
	}
	if tc.Search != nil {
		for _, h := range tc.Search.Search(runeSlice(q, 120), PreselectCap) {
			add(h.Item)
		}
	}
	return out
}

// CandidateBlock 候选站写进本轮用户消息（不进历史；history 只存原话）
func CandidateBlock(p Preselected, d *PanelData, total int) string {
	line := func(s SiteRef) string {
		desc := ""
		if s.Description != "" {
			desc = " " + runeSlice(strings.TrimSpace(reSpaces.ReplaceAllString(s.Description, " ")), 40)
		}
		return fmt.Sprintf("- #%d %s%s（分组「%s」#%d）", s.ID, MdLink(s.Title, s.URL), desc, s.GroupName, s.GroupID)
	}
	var b strings.Builder
	b.WriteString("〔系统已查〕")
	if len(p.Prev) > 0 {
		b.WriteString("上一轮列出的站（按顺序，「第N个/它/这些」指它们）：\n")
		for _, s := range p.Prev {
			b.WriteString(line(s) + "\n")
		}
	}
	if len(p.Hits) > 0 {
		fmt.Fprintf(&b, "从全部 %d 个收藏里按这句话挑出的相关站：\n", total)
		for _, s := range p.Hits {
			b.WriteString(line(s) + "\n")
		}
	} else if len(p.Prev) == 0 {
		fmt.Fprintf(&b, "在全部 %d 个收藏里没找到和这句话相关的站。\n", total)
	}
	b.WriteString("直接用这些回答；#编号是 item_id / group_id。")
	return b.String()
}

// fastToolNames 单次调用模式交给模型的工具：查收藏的大部分活已由服务端做完，只留补查、联网和写操作
var fastToolNames = map[string]bool{"search_sites": true, "web_search": true, "fetch_page": true, "propose_changes": true, "remember": true}

// FastToolDefs 单次调用模式的工具（访客照样拿不到写工具）
func FastToolDefs(guest bool) []ToolDef {
	var out []ToolDef
	for _, t := range ToolDefs(guest) {
		if fastToolNames[t.Function.Name] {
			out = append(out, t)
		}
	}
	return out
}

// ---------------- 更多服务端直出 ----------------

var (
	// 分组计数：「常用分组有几个站」「AI組有多少個網站」
	reGroupCount = regexp.MustCompile(`^(?:我的)?[「“"]?(.{1,20}?)[」”"]?(?:分组|组)(?:里|里面|中|下)?(?:现在|目前)?(?:一共|总共|共)?(?:有)?(?:几|多少)个?(?:网站|站点|站)?(?:呀|啊|呢|吗)?$`)
	// 列出分组：「常用分组里有哪些站」「列出 AI 分组」「看看工具组」
	reGroupList1 = regexp.MustCompile(`^(?:帮我)?(?:列出|列一下|看看|看一下|显示|打开)?(?:我的)?[「“"]?(.{1,20}?)[」”"]?(?:分组|组)(?:里|里面|中|下)?(?:都|一共|全部)?(?:有)?(?:哪些|什么|啥|些什么)(?:站|网站|站点)?(?:呀|啊|呢|吗)?$`)
	reGroupList2 = regexp.MustCompile(`^(?:帮我)?(?:列出|列一下|看看|看一下|显示)(?:我的)?[「“"]?(.{1,20}?)[」”"]?(?:分组|组)(?:里|里面|中)?(?:的)?(?:全部|所有)?(?:站|网站|内容)?$`)
	// 「常用里有什么」没写“分组”：只有分组名确定（≥80 分）时才算
	reGroupList3 = regexp.MustCompile(`^[「“"]?(.{1,20}?)[」”"]?(?:里|里面)(?:都)?(?:有)?(?:哪些|什么|啥)(?:站|网站)?(?:呀|啊|呢|吗)?$`)

	// 按名字找站
	reFindLead = regexp.MustCompile(`^(?:请|麻烦)?(?:帮我|给我)?(?:打开|找一下|找找|找|搜一下|搜|查一下|查找|有没有|有无)\s*`)
	reFind1    = regexp.MustCompile(`^(?:请|麻烦)?(?:帮我|给我)?(?:打开|找一下|找找|搜一下|查找)\s*(.{1,24}?)(?:这个站|这个网站|网站|站点|的网址|的链接)?(?:在哪|在哪里|在哪个分组)?(?:呀|啊|呢|吗)?$`)
	reFind2    = regexp.MustCompile(`^(.{1,24}?)(?:的网址|的链接|网址|链接)(?:是什么|是啥|是多少|多少|呢|在哪)?(?:呀|啊|呢|吗)?$`)
	reFind3    = regexp.MustCompile(`^(.{1,24}?)(?:在哪|在哪里|在哪个分组|在哪个组|放哪了|放在哪)(?:呀|啊|呢|吗|了)?$`)
	reFind4    = regexp.MustCompile(`^(?:我)?(?:有没有|有无)(?:收藏)?(?:过)?\s*(.{1,24}?)(?:这个站|这个网站|网站|站点|站)?(?:呀|啊|呢|吗)?$`)
	// 找站句里出现这些词就是在描述“一类站”或要推荐，交给检索/模型
	reFindNotName = regexp.MustCompile(`推荐|好用|类似|相似|像|适合|哪些|什么|哪个|一些|几个|最|免费|的$|的站|类`)
)

func refWords(s string) bool {
	return reRefOrdinal.MatchString(s) || reRefSingular.MatchString(s) || reRefPlural.MatchString(s) || reRefLast.MatchString(s)
}

// groupFor 分组名解析（只读场景）：确定 → id；错一个字等唯一近似 → id + 说明；多个接近 → 问
func groupFor(d *PanelData, name string, needSure bool) (gid int, note, ask string) {
	name = strings.TrimSpace(name)
	if name == "" || d == nil {
		return 0, "", ""
	}
	_, cands, _ := ResolveGroup(d, name)
	if len(cands) == 0 {
		return 0, "", ""
	}
	if needSure && cands[0].Score < 80 {
		return 0, "", ""
	}
	return ResolveGroupForWrite(d, name)
}

// DirectGroupCount 「X 分组有几个站」
func DirectGroupCount(d *PanelData, text string) (string, bool) {
	t := strings.ReplaceAll(strings.TrimSpace(reTrailPunct.ReplaceAllString(NormalizeIntentText(text), "")), " ", "")
	m := reGroupCount.FindStringSubmatch(t)
	if m == nil || refWords(t) {
		return "", false
	}
	gid, note, ask := groupFor(d, cleanName(m[1]), false)
	if ask != "" {
		return ask, true
	}
	if gid == 0 {
		return "", false
	}
	out := fmt.Sprintf("「%s」分组有 %d 个站。", d.GroupNames[gid], countAllInGroup(d, gid))
	if note != "" {
		out = strings.TrimSuffix(strings.TrimPrefix(note, "（"), "）") + "\n\n" + out
	}
	return out, true
}

func countAllInGroup(d *PanelData, gid int) int {
	n := 0
	for _, it := range d.Items {
		if it.GID == gid {
			n++
		}
	}
	return n
}

// DirectGroupList 「X 分组里有哪些站」：服务端列全，不经模型
func DirectGroupList(d *PanelData, text string) (string, bool) {
	t := strings.TrimSpace(reTrailPunct.ReplaceAllString(NormalizeIntentText(text), ""))
	if t == "" || runeLen(t) > 30 || refWords(t) || reWriteVerbs.MatchString(t) || reListExtra.MatchString(t) {
		return "", false
	}
	var name string
	sure := false
	if m := reGroupList1.FindStringSubmatch(t); m != nil {
		name = m[1]
	} else if m := reGroupList2.FindStringSubmatch(t); m != nil {
		name = m[1]
	} else if m := reGroupList3.FindStringSubmatch(t); m != nil {
		name, sure = m[1], true
	} else {
		return "", false
	}
	name = cleanName(name)
	gid, note, ask := groupFor(d, name, sure)
	if ask != "" {
		if sure {
			return "", false
		}
		return ask, true
	}
	if gid == 0 {
		return "", false
	}
	return RenderGroupList(d, gid, note), true
}

// RenderGroupList 一个分组的全部站
func RenderGroupList(d *PanelData, gid int, note string) string {
	var lines []string
	for _, it := range d.Items {
		if it.GID != gid {
			continue
		}
		desc := ""
		if it.Description != "" {
			desc = " " + shortDesc(it.Description)
		}
		lines = append(lines, "- "+MdLink(it.Title, it.URL)+desc)
	}
	head := ""
	if note != "" {
		head = strings.TrimSuffix(strings.TrimPrefix(note, "（"), "）") + "\n\n"
	}
	if len(lines) == 0 {
		return head + fmt.Sprintf("「%s」分组里现在没有站。", d.GroupNames[gid])
	}
	return head + fmt.Sprintf("「%s」分组共 %d 个站：\n\n%s", d.GroupNames[gid], len(lines), strings.Join(lines, "\n"))
}

// DirectFindSite 「打开 B站」「GitHub 的网址」「知乎在哪个分组」「有没有 Notoin」：按名字找站（繁简、拼音、别名、错一个字）。
// 唯一能对上 → 直接给链接；几个都像 → 列出来问是哪一个；一个都对不上 → 交给后面（模型可能要联网找）。
func DirectFindSite(d *PanelData, text string) (string, bool) {
	t := strings.TrimSpace(reTrailPunct.ReplaceAllString(NormalizeIntentText(text), ""))
	if t == "" || runeLen(t) > 30 || refWords(t) || reWriteVerbs.MatchString(t) || reListExtra.MatchString(t) || strings.Contains(t, "http") {
		return "", false
	}
	var raw string
	for _, re := range []*regexp.Regexp{reFind1, reFind2, reFind3, reFind4} {
		if m := re.FindStringSubmatch(t); m != nil {
			raw = m[1]
			break
		}
	}
	name := cleanName(reFindLead.ReplaceAllString(strings.TrimSpace(raw), "")) // 「查一下财新的网址」：去掉开头的动词
	if name == "" || runeLen(name) > 24 || reFindNotName.MatchString(name) || reGenericDel.MatchString(name) || TopicOf(name) != nil {
		return "", false
	}
	it, ms, ok := ResolveItem(d, name)
	if len(ms) == 0 {
		return "", false
	}
	line := func(x Item) string {
		desc := ""
		if x.Description != "" {
			desc = " " + shortDesc(x.Description)
		}
		return fmt.Sprintf("- %s%s（「%s」分组）", MdLink(x.Title, x.URL), desc, d.GroupNames[x.GID])
	}
	if ok {
		top := ms[0].Score
		second := 0
		if len(ms) > 1 {
			second = ms[1].Score
		}
		switch {
		case top >= ItemSureScore:
			return "收藏里有：\n\n" + line(it), true
		case top >= 70 && top-second >= 5 && runeLen(NormName(name)) >= 2:
			return fmt.Sprintf("没有正好叫「%s」的站，最接近的是：\n\n%s", name, line(it)), true
		case top >= FuzzyMinScore && second == 0 && runeLen(NormName(name)) >= 3:
			return fmt.Sprintf("没有正好叫「%s」的站，按「%s」理解（%s）：\n\n%s", name, it.Title, ms[0].How, line(it)), true
		}
	}
	// 多个同样像：列出来问（不替用户挑）
	var lines []string
	for i, m := range ms {
		if i >= 5 || m.Score < ms[0].Score-5 {
			break
		}
		lines = append(lines, line(m.Item))
	}
	if len(lines) < 2 {
		return "", false
	}
	return fmt.Sprintf("「%s」能对上好几个站，你要找的是哪一个？\n\n%s", name, strings.Join(lines, "\n")), true
}

// DirectMoveAsk 「把 X 移到 Y」X 对不上唯一的站：有近似候选就列出来问，一个都没有就直说（不交给模型去猜一个移）。
// 只处理 directWrite 没出卡的移动句；ok=false 交给后面。
func DirectMoveAsk(d *PanelData, text string) (string, bool) {
	t := strings.TrimSpace(reTrailPunct.ReplaceAllString(NormalizeIntentText(text), ""))
	if t == "" || runeLen(t) > 80 || reBulkWords.MatchString(t) {
		return "", false
	}
	m := reDirectMove.FindStringSubmatch(t)
	if m == nil || reWriteVerbs.MatchString(m[1]) || strings.ContainsAny(m[1], "删加") {
		return "", false // 「把 A 删了，B 挪到 X」这类复合指令交给后面
	}
	var miss, guess []string
	for _, n := range reNameSplit.Split(m[1], -1) {
		name := cleanName(n)
		if name == "" || runeLen(name) > 24 || reGenericDel.MatchString(name) || refWords(name) {
			return "", false // 指代 / 一类站：交给后面
		}
		if _, ok := findItemByName(d, name); ok {
			continue
		}
		_, ms, _ := ResolveItem(d, name)
		if len(ms) == 0 {
			miss = append(miss, "「"+name+"」")
			continue
		}
		var ns []string
		for i, x := range ms {
			if i >= 4 {
				break
			}
			ns = append(ns, "《"+x.Item.Title+"》")
		}
		guess = append(guess, "「"+name+"」像是 "+strings.Join(ns, "、"))
	}
	if len(miss) == 0 && len(guess) == 0 {
		return "", false
	}
	var parts []string
	if len(miss) > 0 {
		parts = append(parts, "收藏里没有 "+strings.Join(miss, "、")+" 这个站")
	}
	if len(guess) > 0 {
		parts = append(parts, "名字对不上："+strings.Join(guess, "；")+"。说清楚是哪一个我再出卡")
	}
	return strings.Join(parts, "；") + "。面板没有改动。", true
}
