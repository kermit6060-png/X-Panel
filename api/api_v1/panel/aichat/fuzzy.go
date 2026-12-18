package aichat

// v3.4 模糊名称解析：分组名、站名的容错匹配（服务端自己把名字解析成 id，绝不信任模型给的 id）。
//
// 覆盖：
//   - 繁简：人工智慧 / 人工智能、視頻 / 视频（t2sPairs，GB2312 常用字）
//   - 同义：人工智能 = 人工智慧 = AI = 大模型；视频 = 影视 = 视讯；资讯 = 新闻 = 信息 …（fuzzySynonyms）
//   - 拼音：全拼 rengongzhineng、首字母 rgzn、混写 AI工具/aigongju（pinyinTable）
//   - 部分匹配：「视频」→「视频资讯」；「人工」→「人工智慧」（唯一时）
//   - 错别字：编辑距离 ≤1（≥3 字），拼音编辑距离 ≤1（≥5 个字母）
//
// 结果唯一才返回 id；同分多个返回候选（调用方要么拒绝、要么问用户），绝不猜。

import (
	"sort"
	"strings"
	"unicode"
)

var (
	t2sMap     map[rune]rune
	charPinyin map[rune]string
)

func init() {
	t2sMap = map[rune]rune{}
	rs := []rune(t2sPairs)
	for i := 0; i+1 < len(rs); i += 2 {
		t2sMap[rs[i]] = rs[i+1]
	}
	// 词表外几个面板常见的繁体字
	for _, p := range [][2]rune{{'慧', '慧'}, {'訊', '讯'}, {'網', '网'}, {'視', '视'}, {'頻', '频'}, {'具', '具'}, {'體', '体'}, {'軟', '软'}, {'資', '资'}, {'載', '载'}} {
		t2sMap[p[0]] = p[1]
	}
	charPinyin = map[rune]string{}
	for py, chars := range pinyinTable {
		for _, c := range chars {
			if _, ok := charPinyin[c]; !ok {
				charPinyin[c] = py
			}
		}
	}
}

// ToSimplified 繁体字转简体（逐字）
func ToSimplified(s string) string {
	var b strings.Builder
	for _, r := range s {
		if x, ok := t2sMap[r]; ok {
			b.WriteRune(x)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func isHan(r rune) bool { return r >= 0x4E00 && r <= 0x9FFF }

// PinyinOf 全拼与首字母（汉字按拼音，英文数字保留小写，其余丢掉）。
// 「AI工具」→ full=aigongju initials=aigj（英文段整段保留，便于“ai工具/aigj”都能对上）
func PinyinOf(s string) (full, initials string) {
	var f, in strings.Builder
	for _, r := range ToSimplified(strings.ToLower(s)) {
		switch {
		case isHan(r):
			if py, ok := charPinyin[r]; ok {
				f.WriteString(py)
				in.WriteByte(py[0])
			}
		case r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r)):
			f.WriteRune(r)
			in.WriteRune(r)
		}
	}
	return f.String(), in.String()
}

// 同义词组：每组第一个是规范写法。只放面板分组/类别里真会混用的词，避免把不同的分组并成一个。
var fuzzySynonyms = [][]string{
	{"ai", "人工智能", "人工智慧", "大模型", "aigc"},
	{"视频", "影视", "视讯", "影音", "video"},
	{"资讯", "新闻", "信息", "news"},
	{"工具", "应用", "tools", "tool"},
	{"金融", "财经", "经济", "理财", "finance"},
	{"网络", "网路", "network"},
	{"软件", "软体", "software"},
	{"下载", "download"},
	{"资源", "resource"},
	{"服务", "服务器", "service"},
	{"开发", "编程", "程序", "dev", "code"},
	{"音乐", "music"},
	{"游戏", "game", "games"},
	{"社交", "社区", "social"},
	{"购物", "电商", "shopping"},
	{"学习", "教育", "study"},
	{"设计", "design"},
	{"常用", "常去", "favorite"},
}

// 规范化时丢掉的尾巴词（“AI 分组”“视频类”“工具站”）
var fuzzyTails = []string{"分组", "网站", "站点", "类别", "类", "组", "站", "专区", "频道"}

// NormName 规范化：繁转简、小写、去空白和标点、去掉“分组/类/站”尾巴
func NormName(s string) string {
	s = ToSimplified(strings.ToLower(strings.TrimSpace(s)))
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	out := b.String()
	for changed := true; changed; {
		changed = false
		for _, t := range fuzzyTails {
			if strings.HasSuffix(out, t) && runeLen(out) > runeLen(t) {
				out = strings.TrimSuffix(out, t)
				changed = true
			}
		}
	}
	return out
}

// CanonName 同义词换成规范写法（长词优先），用于比较
func CanonName(norm string) string {
	type pair struct{ from, to string }
	var ps []pair
	for _, g := range fuzzySynonyms {
		for _, w := range g[1:] {
			ps = append(ps, pair{strings.ToLower(w), g[0]})
		}
	}
	sort.SliceStable(ps, func(i, j int) bool { return runeLen(ps[i].from) > runeLen(ps[j].from) })
	out := norm
	// 用占位符防止替换结果被再次替换（"智能" 先替成 ai，"人工智能" 已被整体替换过）
	for i, p := range ps {
		if strings.Contains(out, p.from) {
			out = strings.ReplaceAll(out, p.from, "\x00"+itoa(i)+"\x00")
		}
	}
	for i, p := range ps {
		out = strings.ReplaceAll(out, "\x00"+itoa(i)+"\x00", p.to)
	}
	return out
}

// editDistance 按 rune 计算（小字符串用，O(n*m)）
func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			c := 1
			if ra[i-1] == rb[j-1] {
				c = 0
			}
			cur[j] = min3(prev[j]+1, cur[j-1]+1, prev[j-1]+c)
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}

func isASCIIWord(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r >= 128 || !(unicode.IsLetter(r) || unicode.IsDigit(r)) {
			return false
		}
	}
	return true
}

// FuzzyScore 查询词和名字的匹配分（0 = 不匹配）。分越高越确定：
// 100 原样相等；95 规范化相等（繁简/大小写/尾巴词）；90 同义词相等；85 全拼相等；80 首字母相等；
// 70 包含（≥2 字，任一方向）；62 拼音包含（≥4 字母）；60 错一个字/拼音错一个字母。
func FuzzyScore(query, name string) (int, string) {
	q, n := strings.TrimSpace(query), strings.TrimSpace(name)
	if q == "" || n == "" {
		return 0, ""
	}
	if q == n {
		return 100, "原名"
	}
	nq, nn := NormName(q), NormName(n)
	if nq == "" || nn == "" {
		return 0, ""
	}
	if nq == nn {
		return 95, "繁简/大小写"
	}
	cq, cn := CanonName(nq), CanonName(nn)
	if cq == cn {
		return 90, "同义词"
	}
	fq, iq := PinyinOf(nq)
	fn, _ := PinyinOf(nn)
	if isASCIIWord(nq) {
		// 名字本身和它的同义写法都算（「人工智慧」组用 rengongzhineng / rgzn 也能找到）
		for _, v := range nameVariants(nn) {
			fv, iv := PinyinOf(v)
			if fq == fv && fq != "" {
				return 85, "拼音"
			}
			if runeLen(nq) >= 2 && iq == iv {
				return 80, "首字母"
			}
		}
	}
	if runeLen(nq) >= 2 && runeLen(nn) >= 2 && (strings.Contains(nn, nq) || strings.Contains(nq, nn)) {
		return 72, "部分匹配"
	}
	if runeLen(cq) >= 2 && runeLen(cn) >= 2 && (strings.Contains(cn, cq) || strings.Contains(cq, cn)) {
		return 68, "部分匹配"
	}
	if isASCIIWord(nq) && len(fq) >= 4 && strings.Contains(fn, fq) {
		return 62, "拼音部分匹配"
	}
	if runeLen(cq) >= 3 && runeLen(cn) >= 3 && editDistance(cq, cn) <= 1 {
		return 60, "错一个字"
	}
	if len(fq) >= 5 && len(fn) >= 5 && editDistance(fq, fn) <= 1 {
		return 60, "拼音近似"
	}
	return 0, ""
}

// FuzzyMinScore 低于这个分不算匹配
const FuzzyMinScore = 60

// GroupMatch 分组解析结果
type GroupMatch struct {
	ID    int
	Title string
	Score int
	How   string
}

// ResolveGroup 按名字找分组：唯一最高分才返回 id；多个同分返回候选（ambiguous=true）。
// webpage 类型（网页收藏）分组也参与，但同分时网站导航优先。
func ResolveGroup(d *PanelData, name string) (id int, cands []GroupMatch, ambiguous bool) {
	if d == nil || strings.TrimSpace(name) == "" {
		return 0, nil, false
	}
	var all []GroupMatch
	for _, g := range d.Groups {
		if sc, how := FuzzyScore(name, g.Title); sc >= FuzzyMinScore {
			if g.GroupType == "webpage" {
				sc-- // 同分时网站导航优先
			}
			all = append(all, GroupMatch{ID: g.ID, Title: g.Title, Score: sc, How: how})
		}
	}
	if len(all) == 0 {
		return 0, nil, false
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].Score > all[j].Score })
	top := all[0].Score
	var best []GroupMatch
	for _, m := range all {
		if m.Score >= top-0 && m.Score == top {
			best = append(best, m)
		}
	}
	if len(best) == 1 {
		return best[0].ID, all, false
	}
	return 0, best, true
}

// ItemMatch 站点解析结果
type ItemMatch struct {
	Item  Item
	Score int
	How   string
}

// ResolveItem 按名字找站（标题，其次域名/别名）：唯一最高分才算。网站导航优先于网页收藏。
func ResolveItem(d *PanelData, name string) (Item, []ItemMatch, bool) {
	name = strings.TrimSpace(name)
	if d == nil || name == "" {
		return Item{}, nil, false
	}
	lname := strings.ToLower(name)
	aliasHosts := map[string]bool{}
	for k, hosts := range SiteAliases {
		if strings.EqualFold(k, name) {
			for _, h := range hosts {
				aliasHosts[strings.ToLower(h)] = true
			}
		}
	}
	var all []ItemMatch
	for _, it := range d.Items {
		sc, how := FuzzyScore(name, it.Title)
		host := searchHost(it.URL)
		if sc < 92 {
			// 域名：“bilibili.com”、“bilibili”
			hl := strings.ToLower(host)
			label := strings.SplitN(hl, ".", 2)[0]
			if hl == lname || (len(lname) >= 3 && label == lname) {
				sc, how = 92, "域名"
			} else if aliasHosts[label] || aliasHosts[hl] || aliasHosts[strings.ToLower(strings.TrimSpace(it.Title))] {
				sc, how = 88, "别名"
			}
		}
		// 部分匹配只对较长的查询生效，避免“站”“网”这种碎片乱中
		if how == "部分匹配" && runeLen(NormName(name)) < 2 {
			continue
		}
		if sc >= FuzzyMinScore {
			if d.WebpageGroupIDs[it.GID] {
				sc--
			}
			all = append(all, ItemMatch{Item: it, Score: sc, How: how})
		}
	}
	if len(all) == 0 {
		return Item{}, nil, false
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].Score > all[j].Score })
	top := all[0].Score
	n := 0
	for _, m := range all {
		if m.Score == top {
			n++
		}
	}
	if n == 1 {
		return all[0].Item, all, true
	}
	return Item{}, all[:n], false
}

// nameVariants 名字 + 把其中的同义词换成同组其它写法（只换一层）
func nameVariants(nn string) []string {
	out := []string{nn}
	seen := map[string]bool{nn: true}
	for _, g := range fuzzySynonyms {
		for _, w := range g {
			w = strings.ToLower(w)
			if !strings.Contains(nn, w) {
				continue
			}
			for _, o := range g {
				o = strings.ToLower(o)
				if o == w {
					continue
				}
				v := strings.Replace(nn, w, o, 1)
				if !seen[v] {
					seen[v] = true
					out = append(out, v)
				}
			}
		}
	}
	return out
}

// ResolveGroupForWrite 服务端直出确认卡时的目标分组（v3.4.1）：
//   - 原名 / 繁简 / 同义词 / 拼音 / 首字母（≥80）：直接用
//   - 部分匹配、错一个字（60~72）：唯一且比第二名高 ≥5 分才用，并在回答里写明“按「某某」理解”
//   - 两个以上分组分数接近：不出卡，把候选列给用户选（绝不替用户挑）
//
// 返回 id=0 且 ask="" 表示一个都对不上（交给模型：可能要新建分组）。
func ResolveGroupForWrite(d *PanelData, name string) (id int, note string, ask string) {
	name = strings.TrimSpace(name)
	if d == nil || name == "" {
		return 0, "", ""
	}
	exact := 0
	for _, g := range d.Groups {
		if g.Title == name || strings.EqualFold(strings.TrimSpace(g.Title), name) {
			if exact != 0 {
				return 0, "", "有多个分组叫「" + name + "」，请在分组设置里改个名再试，或者说清楚放到哪个分组。"
			}
			exact = g.ID
		}
	}
	if exact != 0 {
		return exact, "", ""
	}
	_, cands, _ := ResolveGroup(d, name)
	if len(cands) == 0 {
		return 0, "", ""
	}
	top := cands[0]
	close := []GroupMatch{top}
	for _, c := range cands[1:] {
		if top.Score-c.Score < 5 {
			close = append(close, c)
		}
	}
	if len(close) > 1 {
		var ns []string
		for i, c := range close {
			if i >= 4 {
				break
			}
			ns = append(ns, "「"+c.Title+"」")
		}
		return 0, "", "没有叫「" + name + "」的分组，能对上的有 " + strings.Join(ns, "、") + "，你说的是哪一个？面板没有改动。"
	}
	if top.Score >= 80 {
		return top.ID, "", ""
	}
	return top.ID, "（没有叫「" + name + "」的分组，按最接近的「" + top.Title + "」出卡；不对就点取消。）", ""
}
