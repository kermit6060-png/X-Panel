package aichat

// v3.4 上下文指代：「第一个」「它」「刚才那个」「上面那几个」由服务端按上一轮回答里列出的站解析，
// 不靠弱模型去猜。上一轮列出的站（按在回答里出现的顺序）存在助手消息的 meta.listed 里。

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"sun-panel/models"

	"gorm.io/gorm"
)

// ListedCap 一轮最多记多少个“列出的站”
const ListedCap = 40

var reMdLinkURL = regexp.MustCompile(`\[[^\]\n]{1,200}\]\((https?://[^\s)]+)\)`)

// ComputeListed 回答里按出现顺序列出的面板站：markdown 链接对得上面板网址的、以及正文提到标题的工具结果站
func ComputeListed(reply string, d *PanelData, seen map[int]SiteRef, order []int) []MetaSite {
	if d == nil {
		return nil
	}
	type pos struct {
		s MetaSite
		p int
	}
	var out []pos
	got := map[int]bool{}
	for _, m := range reMdLinkURL.FindAllStringSubmatchIndex(reply, -1) {
		u := reply[m[2]:m[3]]
		if it, ok := d.FindByURL(u); ok && !got[it.ID] {
			got[it.ID] = true
			out = append(out, pos{MetaSite{ID: it.ID, Title: it.Title}, m[0]})
		}
	}
	lower := strings.ToLower(reply)
	for _, id := range order {
		s := seen[id]
		if got[s.ID] || runeLen(s.Title) < 2 {
			continue
		}
		if p := strings.Index(lower, strings.ToLower(s.Title)); p >= 0 {
			got[s.ID] = true
			out = append(out, pos{MetaSite{ID: s.ID, Title: s.Title}, p})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].p < out[j].p })
	res := make([]MetaSite, 0, len(out))
	for i, x := range out {
		if i >= ListedCap {
			break
		}
		res = append(res, x.s)
	}
	return res
}

// LastListed 会话里最近列出的站：list = 最近一次列出 ≥2 个站的列表（“第二个”“这些”按它），
// recent = 最近一条助手消息提到的站（“它”按它）。只往回看 4 条助手消息。
func LastListed(db *gorm.DB, sessionID string) (list, recent []MetaSite) {
	list, recent, _ = LastListedFull(db, sessionID)
	return
}

// LastListedFull 同 LastListed；foreign=true 表示最近一次列出的是新闻/联网结果（不是面板里的站）。
// 这时「第二个」「它」说的是那些结果，不能再往回找更早的面板列表（v3.4.1：看完新闻说「删除第二个」删掉了面板站）。
func LastListedFull(db *gorm.DB, sessionID string) (list, recent []MetaSite, foreign bool) {
	if db == nil || sessionID == "" {
		return nil, nil, false
	}
	var rows []models.AiMessage
	if db.Where("session_id = ? AND role = ?", sessionID, "assistant").Order("id DESC").Limit(4).Find(&rows).Error != nil {
		return nil, nil, false
	}
	for i, row := range rows {
		var m TurnMeta
		if row.Meta == "" || json.Unmarshal([]byte(row.Meta), &m) != nil {
			continue
		}
		if m.ForeignList && list == nil {
			if i == 0 {
				return nil, nil, true
			}
			// 更早的面板列表已经被新闻/联网结果“盖住”：序号不再指它
			return recent, recent, true
		}
		l := m.Listed
		if len(l) == 0 {
			l = m.Sites
		}
		if i == 0 {
			recent = l
		}
		if len(l) >= 2 && list == nil {
			list = l
		}
		if list != nil {
			break
		}
	}
	if list == nil {
		list = recent
	}
	return list, recent, false
}

// ForeignRefHint 上一轮列的是新闻/联网结果，用户又在用「第 N 个/它/这些」：告诉模型指的是那些结果，不是面板站
func ForeignRefHint(text string) string {
	if reRefOrdinal.MatchString(text) || reRefLast.MatchString(text) || reRefPlural.MatchString(text) || reRefSingular.MatchString(text) {
		return "（系统：上一轮列出的是新闻/联网搜索结果，不是面板里的站。用户说的序号或「它/这些」指那些结果；不要把它当成面板里的站去删除、移动或修改，拿不准就先问用户。）"
	}
	return ""
}

var reMdLinkAny = regexp.MustCompile(`\[[^\]\n]{1,200}\]\((https?://[^\s)]+)\)`)

// CountForeignLinks 回答里不是面板站的链接数（新闻、联网结果）
func CountForeignLinks(reply string, d *PanelData) int {
	n := 0
	for _, m := range reMdLinkAny.FindAllStringSubmatch(reply, -1) {
		if d == nil {
			n++
			continue
		}
		if _, ok := d.FindByURL(m[1]); !ok {
			n++
		}
	}
	return n
}

var (
	// v3.4.1：必须带量词（第一个/第2条/第三站），且后面不是「分组/次/页/天…」：「第一个分组」「第一次」「第2页」不是指代
	reRefOrdinal    = regexp.MustCompile(`第\s*([一二两三四五六七八九十\d]{1,3})\s*(?:个|条|项|名|家|款|站|网站|站点)(?:站|网站|站点)?`)
	reOrdinalNotRef = regexp.MustCompile(`^\s*(?:分组|组|次|页|天|步|位|级|章|节|季|集|期|行|列|版|号|周|月|年|小时|分钟|问题|新闻|结果|链接|消息|条新闻)`)
	reRefLast       = regexp.MustCompile(`(?:最后一个|最后那个|最后一条|倒数第一个)(?:站|网站)?`)
	reRefPlural     = regexp.MustCompile(`(?:上面|刚才|刚刚|前面)?(?:它们|这些站|这些网站|那些站|这几个站|这几个|那几个|上面几个|上面这些|刚才这些|前面这些)`)
	reRefSingular   = regexp.MustCompile(`(?:刚才|刚刚|上面|前面|上一个说的)?(?:那个站|这个站|那个网站|这个网站|那个|这一个)|它`)
	reRefLead       = regexp.MustCompile(`^(?:刚才|刚刚|上面|前面)(?:那个|这个)`)
)

// refFollowOK 「那个」后面可以直接跟的字（动词、语气词）；跟别的汉字多半是“那个+名词”，不是指代
const refFollowOK = "是的呢吗吧啊呀还也能可要删移放改加打用怎好有在给帮挪去再先别不就到太很挺被让"

func firstRune(s string) rune {
	for _, r := range s {
		return r
	}
	return 0
}

func reRefOrdinalSub(s string) [][]int { return reRefOrdinal.FindAllStringSubmatchIndex(s, -1) }

var cnDigits = map[rune]int{'一': 1, '二': 2, '两': 2, '三': 3, '四': 4, '五': 5, '六': 6, '七': 7, '八': 8, '九': 9}

// parseOrdinal “三”“十二”“二十”“5” → 数字
func parseOrdinal(s string) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	rs := []rune(s)
	switch {
	case len(rs) == 1 && rs[0] == '十':
		return 10
	case len(rs) == 1:
		return cnDigits[rs[0]]
	case len(rs) == 2 && rs[0] == '十':
		return 10 + cnDigits[rs[1]]
	case len(rs) == 2 && rs[1] == '十':
		return cnDigits[rs[0]] * 10
	case len(rs) == 3 && rs[1] == '十':
		return cnDigits[rs[0]]*10 + cnDigits[rs[2]]
	}
	return 0
}

func quoteNames(list []MetaSite) string {
	parts := make([]string, len(list))
	for i, s := range list {
		parts[i] = "《" + s.Title + "》"
	}
	return strings.Join(parts, "、")
}

// ResolveRefs 把指代换成上一轮列出的站名。返回改写后的话、用到的站、以及是否有没法确定的指代（ambiguous）。
//   - 第 N 个 / 最后一个：按上一轮列出的顺序
//   - 它们 / 这些 / 这几个：上一轮列出的全部（最多 10 个）
//   - 它 / 那个站 / 刚才那个：上一轮只列了一个站时就是它；列了多个则不猜（ambiguous）
func ResolveRefs(text string, listed []MetaSite) (string, []MetaSite, bool) {
	return ResolveRefsCtx(text, listed, listed)
}

// ResolveRefsCtx 同上；序号/复数按 listed，单数“它”优先按 recent（上一条回答只说了一个站时就是它）
func ResolveRefsCtx(text string, listed, recent []MetaSite) (string, []MetaSite, bool) {
	if len(recent) == 1 {
		// 上一条只说了一个站：单数指代就是它；序号/复数仍按更早的列表
	} else {
		recent = listed
	}
	if len(listed) == 0 {
		listed = recent
	}
	if len(listed) == 0 || strings.TrimSpace(text) == "" {
		return text, nil, false
	}
	var used []MetaSite
	ambiguous := false
	// 本轮自己贴了网址（「把这个站 https://… 加到 X」「这几个 https://…」）：指代说的是新网址，不按上一轮解析
	if reURLInMsg.MatchString(text) {
		return text, nil, false
	}
	var ob strings.Builder
	olast := 0
	for _, loc := range reRefOrdinalSub(text) {
		ob.WriteString(text[olast:loc[0]])
		olast = loc[1]
		m := text[loc[0]:loc[1]]
		if reOrdinalNotRef.MatchString(text[loc[1]:]) {
			ob.WriteString(m)
			continue
		}
		n := parseOrdinal(text[loc[2]:loc[3]])
		if n <= 0 || n > len(listed) {
			ambiguous = true
			ob.WriteString(m)
			continue
		}
		used = append(used, listed[n-1])
		ob.WriteString("《" + listed[n-1].Title + "》")
	}
	ob.WriteString(text[olast:])
	out := ob.String()
	out = reRefLast.ReplaceAllStringFunc(out, func(string) string {
		s := listed[len(listed)-1]
		used = append(used, s)
		return "《" + s.Title + "》"
	})
	out = reRefPlural.ReplaceAllStringFunc(out, func(m string) string {
		all := listed
		if len(all) > 10 {
			all = all[:10]
		}
		used = append(used, all...)
		return quoteNames(all)
	})
	// 单数指代：按位置逐个处理（要看前后字：“其它”不是指代，“那个分组”说的是分组）
	{
		var b strings.Builder
		last := 0
		for _, loc := range reRefSingular.FindAllStringIndex(out, -1) {
			m := out[loc[0]:loc[1]]
			before := out[:loc[0]]
			after := out[loc[1]:]
			skip := false
			if strings.HasSuffix(before, "其") && strings.HasPrefix(m, "它") {
				skip = true
			}
			if strings.HasPrefix(after, "分组") || strings.HasPrefix(after, "组") || strings.HasPrefix(after, "时候") || strings.HasPrefix(after, "问题") {
				skip = true
			}
			if (m == "那个" || m == "这一个") && runeLen(text) > 16 && !reRefLead.MatchString(text) {
				skip = true
			}
			// 「那个新闻」「这一个分类」：后面跟的是别的名词，说的不是站（v3.4.1）
			if strings.HasSuffix(m, "那个") || strings.HasSuffix(m, "这一个") {
				if r := firstRune(after); isHan(r) && !strings.ContainsRune(refFollowOK, r) {
					skip = true
				}
			}
			b.WriteString(out[last:loc[0]])
			last = loc[1]
			if skip {
				b.WriteString(m)
				continue
			}
			if len(recent) == 1 {
				used = append(used, recent[0])
				b.WriteString("《" + recent[0].Title + "》")
				continue
			}
			ambiguous = true
			b.WriteString(m)
		}
		b.WriteString(out[last:])
		out = b.String()
	}
	// 去重（保持顺序）
	seen := map[int]bool{}
	var uniq []MetaSite
	for _, s := range used {
		if !seen[s.ID] {
			seen[s.ID] = true
			uniq = append(uniq, s)
		}
	}
	return out, uniq, ambiguous
}

// RefHint 给模型的指代说明（附在本轮用户消息后面，不存库）
func RefHint(refs []MetaSite, ambiguous bool, listed []MetaSite) string {
	if len(refs) > 0 {
		parts := make([]string, len(refs))
		for i, s := range refs {
			parts[i] = fmt.Sprintf("《%s》(id=%d)", s.Title, s.ID)
		}
		return "（系统：用户话里的指代已由服务端按上一轮列表解析为：" + strings.Join(parts, "、") + "。直接按这些站处理。）"
	}
	if ambiguous && len(listed) > 0 {
		n := len(listed)
		if n > 10 {
			n = 10
		}
		parts := make([]string, n)
		for i := 0; i < n; i++ {
			parts[i] = fmt.Sprintf("%d.《%s》", i+1, listed[i].Title)
		}
		return "（系统：用户的指代不唯一，上一轮列出的站是：" + strings.Join(parts, " ") + "。不确定是哪一个就先问用户，不要猜。）"
	}
	return ""
}

var reWhatIs = regexp.MustCompile(`^(?:《[^》]+》)\s*(?:是)?(?:做什么的|干什么的|干嘛的|是什么|是啥|有什么用|怎么样|介绍一下|讲讲)[？?。!！]*$`)

// AnswerWhatIs 「第一个是做什么的」解析成单个站且有描述时直接回答（0 次模型调用）
func AnswerWhatIs(rewritten string, refs []MetaSite, d *PanelData) (string, bool) {
	if len(refs) != 1 || d == nil || !reWhatIs.MatchString(strings.TrimSpace(rewritten)) {
		return "", false
	}
	it, ok := d.ItemByID[refs[0].ID]
	if !ok || strings.TrimSpace(it.Description) == "" {
		return "", false
	}
	return fmt.Sprintf("%s：%s（在「%s」分组）", MdLink(it.Title, it.URL), strings.TrimSpace(it.Description), d.GroupNames[it.GID]), true
}

var reWhichGroup = regexp.MustCompile(`(?:哪个|哪一个|什么|哪)(?:分组|组)|在哪(?:里|儿)?[？?。]*$|放在哪|归在哪`)

// AnswerWhichGroup 「它在哪个分组」：指代解析成单个站 → 只答分组（不复读上一轮整张介绍）
func AnswerWhichGroup(rewritten string, refs []MetaSite, d *PanelData) (string, bool) {
	t := strings.TrimSpace(rewritten)
	if len(refs) != 1 || d == nil || runeLen(t) > 30 || !reWhichGroup.MatchString(t) || reWriteIntent.MatchString(t) {
		return "", false
	}
	it, ok := d.ItemByID[refs[0].ID]
	if !ok {
		return "", false
	}
	return fmt.Sprintf("%s 在「%s」分组。", MdLink(it.Title, it.URL), d.GroupNames[it.GID]), true
}

var reInternalIDParen = regexp.MustCompile(`\s*[（(]\s*(?:id\s*[=:：]?\s*)?#?\d+\s*[)）]`)
var reInternalIDBare = regexp.MustCompile(`(^|[\s，,、。：:《「])#\d+\b\s*`)

// StripInternalIDs 回答里不露内部编号（「QA-测试站（#129）」「#7」）；网址里的 # 不动
func StripInternalIDs(reply string) string {
	var out []string
	for _, line := range strings.Split(reply, "\n") {
		if strings.Contains(line, "](") || strings.Contains(line, "http") {
			// 链接行只去括号里的编号，避免碰到网址片段
			out = append(out, reInternalIDParen.ReplaceAllString(line, ""))
			continue
		}
		line = reInternalIDParen.ReplaceAllString(line, "")
		line = reInternalIDBare.ReplaceAllString(line, "$1")
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}
