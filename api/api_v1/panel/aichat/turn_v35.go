package aichat

// v3.5 编排辅助：健康报告直出、多意图分段回答、新闻直出文案、收尾时清理被截断的 markdown 链接。

import (
	"fmt"
	"regexp"
	"strings"

	"gorm.io/gorm"
)

func withoutTool(all []ToolDef, name string) []ToolDef {
	out := make([]ToolDef, 0, len(all))
	for _, t := range all {
		if t.Function.Name != name {
			out = append(out, t)
		}
	}
	return out
}

// HealthReport 「健康报告」纯服务端（v3.5 #4）：体检数字 + 最近一次链接检测的分类统计（只读库，不现场探测）
func HealthReport(db *gorm.DB, userID int, d *PanelData) string {
	h := d.ComputeHealth()
	out := fmt.Sprintf("健康报告：共 %d 个站、%d 个分组。缺描述 %d 个，缺图标 %d 个，重复网址 %d 组。", h.NavTotal, len(d.Groups), len(h.NoDescription), len(h.NoIcon), len(h.DuplicateGroups))
	if db != nil {
		nav := d.NavItems()
		ids := make([]int, len(nav))
		for i, it := range nav {
			ids[i] = it.ID
		}
		hs := HealthOf(db, userID, ids)
		ignored := IgnoredLinkIDs(db, userID)
		checked, dead, suspect, blocked, cert := 0, 0, 0, 0, 0
		for _, it := range nav {
			r, ok := hs[it.ID]
			if !ok || ignored[it.ID] {
				continue
			}
			checked++
			class, _, legacy := HealthClass(r, it.URL)
			switch {
			case class == LinkFail && !legacy && r.FailCount >= 2:
				dead++
			case class == LinkFail || class == LinkError:
				suspect++
			case class == LinkBlocked:
				blocked++
			case class == LinkCert:
				cert++
			}
		}
		if checked > 0 {
			out += fmt.Sprintf("\n\n链接（按最近一次检测）：查过 %d 个，死链 %d 个，疑似 %d 个，可能拦截探测 %d 个，证书警告 %d 个。", checked, dead, suspect, blocked, cert)
		} else {
			out += "\n\n链接还没检测过。"
		}
	}
	var next []string
	if len(h.DuplicateGroups) > 0 {
		next = append(next, "「查重」处理重复")
	}
	if len(h.NoDescription) > 0 {
		next = append(next, "「补描述」批量补描述")
	}
	next = append(next, "「检测死链」看名单", "「帮我整理」出一张整理卡")
	return out + "\n\n下一步可以说：" + strings.Join(next, "、") + "。"
}

// newsReply 新闻直出（服务端，不经模型）
func newsReply(result J, text string, guest bool) string {
	okv, _ := result["ok"].(bool)
	rows, _ := result["untrusted"].([]NewsRow)
	if okv && len(rows) > 0 {
		return RenderNews(text, rows)
	}
	q := NewsQuery(text)
	if q == "" {
		q = "要闻"
	}
	if af, _ := result["allFailed"].(bool); af {
		srcs, _ := result["sources"].([]SourceStat)
		return NewsUnreachableMsg(srcs, guest)
	}
	if errStr := str(result["error"]); strings.Contains(errStr, "搜过") {
		return "这一轮已经查过两次了，稍后再问一次。"
	}
	return fmt.Sprintf("最近 3 天没找到和「%s」相关的新闻（新闻源是通的）。可以问“今天有什么新闻”看看要闻。", q)
}

var (
	reMultiConnective = regexp.MustCompile(`(顺便|顺带|然后|并且|同时|另外|还有|以及|再)`)
	reMultiListy      = regexp.MustCompile(`(看|找|有哪些|有什么|有啥|列|推荐|来点|想要)`)
)

// AnswerMulti 多意图：逐段尝试服务端回答。answered 按原顺序，rest 是服务端答不了的段（交给模型）。
func AnswerMulti(t *ToolCtx, parts []string) (answered, rest []string, topicKey string) {
	d := t.Data
	for _, p := range parts {
		if r, ok := answerPart(t, d, p, &topicKey); ok {
			answered = append(answered, r)
		} else {
			rest = append(rest, p)
		}
	}
	return answered, rest, topicKey
}

func answerPart(t *ToolCtx, d *PanelData, p string, topicKey *string) (string, bool) {
	if IsHealthIntent(p) {
		if t.Guest {
			return "（体检）访客看不到面板体检结果。", true
		}
		return HealthReport(t.DB, t.UserID, d), true
	}
	if IsCountOnly(p) {
		return RenderCount(d, t.Guest), true
	}
	if r, ok := GroupListDirect(d, p); ok {
		return r, true
	}
	if r, _, ok := AnswerWhatIsName(d, p); ok {
		return r, true
	}
	in := DetectIntent(p)
	if in != nil && in.Kind == "news" {
		if !t.Allowed["web_search"] {
			return "", false
		}
		res := RunTool(t, "web_search", toJSON(J{"query": in.Query, "news": true}))
		return newsReply(res, p, t.Guest), true
	}
	key := ""
	if in != nil && in.Kind == "list" {
		if tp := TopicOf(in.Topic); tp != nil {
			key = tp.Key
		}
	}
	if key == "" && reMultiListy.MatchString(p) {
		key = TopicKeyIn(p)
	}
	if key == "" || !t.Allowed["list_by_topic"] {
		return "", false
	}
	res := RunTool(t, "list_by_topic", toJSON(J{"topic": key}))
	sites, _ := res["sites"].([]TopicRow)
	if *topicKey == "" {
		*topicKey = key
	}
	if len(sites) == 0 {
		return RenderListEmpty(key, nil), true
	}
	more := ""
	if len(sites) > 10 {
		more = fmt.Sprintf("\n\n另有 %d 个，说「列出所有%s网站」看全部。", len(sites)-10, key)
		sites = sites[:10]
	}
	return RenderList(key, sites, nil) + more, true
}

// ---------------- 截断的 markdown 链接 ----------------

var (
	// 「[Perplexity](https://www.per」「[MiniMax](」：行尾没闭合的链接
	reDanglingLink = regexp.MustCompile(`\[([^\]\n]{0,200})\]\s*[(（]\s*[^)）\s]*\s*$`)
	// 「[MiniMax」：行尾没闭合的方括号
	reDanglingBracket = regexp.MustCompile(`\[([^\]\n]{0,200})$`)
	// 行中间的「[X](」：后面不是网址就是被截断/写坏的链接
	reLinkOpen = regexp.MustCompile(`\[([^\]\n]{1,200})\]\s*[(（]\s*`)
)

// CloseDanglingLinks 被截断（模型超时/停止）留下的半截链接：去掉链接语法只留文字，绝不渲染成假链接（v3.5 #7）
func CloseDanglingLinks(md string) string {
	lines := strings.Split(md, "\n")
	for i, line := range lines {
		line = reDanglingLink.ReplaceAllString(line, "$1")
		line = reDanglingBracket.ReplaceAllString(line, "$1")
		var b strings.Builder
		last := 0
		for _, m := range reLinkOpen.FindAllStringSubmatchIndex(line, -1) {
			if m[0] < last {
				continue
			}
			after := line[m[1]:]
			if strings.HasPrefix(strings.ToLower(after), "http://") || strings.HasPrefix(strings.ToLower(after), "https://") {
				continue
			}
			b.WriteString(line[last:m[0]])
			b.WriteString(line[m[2]:m[3]])
			last = m[1]
			// 紧跟的空括号收尾也去掉：「[X]()」
			if strings.HasPrefix(after, ")") {
				last++
			} else if strings.HasPrefix(after, "）") {
				last += len("）")
			}
		}
		b.WriteString(line[last:])
		lines[i] = b.String()
	}
	return strings.Join(lines, "\n")
}
