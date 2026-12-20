package aichat

// 死链报告（QA r3 #1）。
//
// 现象：回答说“疑似 17 个”，后面只列了 4 个名字（“DNS Check、Whoer、IP125、IP111 等”）。
// 原因：check_links 只把前 20 条名单交给模型，由模型自己挑着写，模型习惯性“举几个例子 + 等”。
// 现在：名单由服务端写好（每类最多列 LinkListCap 个，超出的写明“另 M 个”，保证 数量 = 列出 + 另 M）；
//   - “检测死链 / 哪些链接打不开”这类问题服务端直出，0 次模型调用；
//   - 模型自己调了 check_links 时，回答里缺了名单上的站，服务端在回答后面补上完整名单；
//   - 结构化结果（TurnResult.linkReport）里是全部条目，不截断。

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// LinkListCap 聊天里每一类（死链/疑似）最多列多少个；超出的写“另 M 个”
const LinkListCap = 30

type LinkEntry struct {
	ID     int    `json:"id"`
	Title  string `json:"title"`
	URL    string `json:"url"`
	Group  string `json:"group"`
	Status int    `json:"status"`
	Fails  int    `json:"fails"`
	Reason string `json:"reason"`
	// Class v3.4.1 检测分类：fail | error | blocked | cert（见 linkcheck.go）
	Class string `json:"class,omitempty"`
}

type LinkReport struct {
	Total        int         `json:"total"`
	Checked      int         `json:"checked"`
	NotChecked   int         `json:"notCheckedYet"`
	ProbedNow    int         `json:"probedThisTurn"`
	DeadCount    int         `json:"deadCount"`
	SuspectCount int         `json:"suspectCount"`
	Dead         []LinkEntry `json:"dead"`
	Suspect      []LinkEntry `json:"suspect"`
	// v3.4.1：可能拦截探测（浏览器可打开）/ 证书警告 / 主人标记忽略检测的数量。这三类都不算死链。
	BlockedCount int         `json:"blockedCount"`
	CertCount    int         `json:"certWarningCount"`
	IgnoredCount int         `json:"ignoredCount"`
	Blocked      []LinkEntry `json:"blocked"`
	CertWarn     []LinkEntry `json:"certWarning"`
	Summary      string      `json:"summary"`
	// Text 给用户看的完整报告（markdown）；Lists 只是名单部分（补在模型回答后面用）
	Text  string `json:"text"`
	Lists string `json:"-"`
}

// LinkReason 检测结果 → 简短原因
func LinkReason(status int, errText string) string {
	e := strings.ToLower(errText)
	switch {
	case status == 0:
		switch {
		case strings.Contains(e, "no such host") || strings.Contains(e, "解析"):
			return "域名解析失败"
		case strings.Contains(e, "timeout") || strings.Contains(e, "deadline") || strings.Contains(e, "超时"):
			return "连接超时"
		case strings.Contains(e, "refused"):
			return "连接被拒绝"
		case strings.Contains(e, "reset"):
			return "连接被重置"
		case strings.Contains(e, "x509") || strings.Contains(e, "certificate") || strings.Contains(e, "tls"):
			return "证书警告（HTTPS 证书校验失败）"
		}
		return "打不开（连接失败）"
	case status == 404:
		return "404 页面不存在"
	case status == 410:
		return "410 已下线"
	case status >= 500:
		return fmt.Sprintf("服务器错误 %d", status)
	case status >= 400:
		return fmt.Sprintf("HTTP %d", status)
	}
	return fmt.Sprintf("HTTP %d", status)
}

func linkLine(i int, e LinkEntry) string {
	g := ""
	if e.Group != "" {
		g = "（" + e.Group + "）"
	}
	return fmt.Sprintf("%d. %s%s — %s", i+1, MdLink(e.Title, e.URL), g, e.Reason)
}

// renderLinkList 一类名单：最多 cap 个，剩下的写“另 M 个”（列出 + M = 总数）
func renderLinkList(head string, list []LinkEntry, cap int, more string) string {
	if len(list) == 0 {
		return ""
	}
	n := len(list)
	if n > cap {
		n = cap
	}
	lines := make([]string, 0, n+2)
	lines = append(lines, head)
	for i := 0; i < n; i++ {
		lines = append(lines, linkLine(i, list[i]))
	}
	if rest := len(list) - n; rest > 0 {
		lines = append(lines, fmt.Sprintf("另 %d 个%s", rest, more))
	}
	return strings.Join(lines, "\n")
}

// LinkLegend 报告末尾的分类说明（v3.4.1）
const LinkLegend = "分类说明：\n" +
	"- 死链：连续两轮检测都确认打不开（每轮用浏览器方式请求两次）。只有这几种情况才算：域名确实不存在且连不上；普通小站两次都返回 404/410；两次都连接被拒绝或超时。\n" +
	"- 疑似：只确认失败过一轮，或是 5xx、DNS 临时故障、连接被重置这类临时错误，下次检测会复测，不会因为临时错误升级成死链。\n" +
	"- 可能拦截探测（浏览器可打开）：大站风控、需要登录、地区限制、跳到验证页，服务器的探测被挡，但你在浏览器里一般能正常打开，不算死链。\n" +
	"- 证书警告：服务器这边 HTTPS 证书校验没过，常见原因是代理（Clash fake-ip / HTTPS 解密）或证书过期，不算死链。\n" +
	"不想再检测某个站，可以把它标记为「忽略检测」。"

// BuildLinkReport 生成完整报告文本。数量和名单同源，不可能对不上。
func BuildLinkReport(r *LinkReport, cap int) {
	if cap <= 0 {
		cap = LinkListCap
	}
	r.DeadCount, r.SuspectCount = len(r.Dead), len(r.Suspect)
	r.BlockedCount, r.CertCount = len(r.Blocked), len(r.CertWarn)
	extra := ""
	if r.BlockedCount > 0 {
		extra += fmt.Sprintf("，可能拦截探测 %d 个", r.BlockedCount)
	}
	if r.CertCount > 0 {
		extra += fmt.Sprintf("，证书警告 %d 个", r.CertCount)
	}
	if r.IgnoredCount > 0 {
		extra += fmt.Sprintf("，忽略检测 %d 个", r.IgnoredCount)
	}
	r.Summary = fmt.Sprintf("检测范围 %d 个网站导航站（不含网页收藏、局域网地址），已检测 %d 个；死链 %d 个，疑似 %d 个%s。",
		r.Total, r.Checked, r.DeadCount, r.SuspectCount, extra)
	var parts []string
	if s := renderLinkList(fmt.Sprintf("死链 %d 个（连续两轮确认打不开）：", r.DeadCount), r.Dead, cap, "死链没有逐个列出，可在命令面板「待整理」里查看"); s != "" {
		parts = append(parts, s)
	}
	if s := renderLinkList(fmt.Sprintf("疑似 %d 个（失败过一轮或临时错误，下次检测再确认）：", r.SuspectCount), r.Suspect, cap, "疑似没有逐个列出，下次检测后会更新"); s != "" {
		parts = append(parts, s)
	}
	if s := renderLinkList(fmt.Sprintf("可能拦截探测（浏览器可打开）%d 个，不算死链：", r.BlockedCount), r.Blocked, cap, "没有逐个列出"); s != "" {
		parts = append(parts, s)
	}
	if s := renderLinkList(fmt.Sprintf("证书警告 %d 个，不算死链：", r.CertCount), r.CertWarn, cap, "没有逐个列出"); s != "" {
		parts = append(parts, s)
	}
	r.Lists = strings.Join(parts, "\n\n")
	text := r.Summary
	if r.Lists != "" {
		text += "\n\n" + r.Lists
	} else if r.Checked > 0 {
		text += "\n\n目前没有发现打不开的站。"
	}
	if r.NotChecked > 0 {
		text += fmt.Sprintf("\n\n还有 %d 个站没检测过，后台每 30 分钟继续测一批，也可以在命令面板点“立即体检一批”。", r.NotChecked)
	}
	if r.Lists != "" {
		text += "\n\n" + LinkLegend
	}
	r.Text = text
}

// ListedNames 报告里逐个列出来的站名（用来检查模型回答有没有漏）
func (r *LinkReport) ListedNames(cap int) []string {
	if cap <= 0 {
		cap = LinkListCap
	}
	var out []string
	for _, l := range [][]LinkEntry{r.Dead, r.Suspect, r.Blocked, r.CertWarn} {
		for i, e := range l {
			if i >= cap {
				break
			}
			out = append(out, e.Title)
		}
	}
	return out
}

// MissingNames 模型回答里没提到的站名
func (r *LinkReport) MissingNames(reply string, cap int) []string {
	var miss []string
	low := strings.ToLower(reply)
	for _, n := range r.ListedNames(cap) {
		t := strings.ToLower(strings.TrimSpace(strings.NewReplacer("[", "【", "]", "】").Replace(n)))
		if t == "" {
			continue
		}
		if !strings.Contains(low, t) {
			miss = append(miss, n)
		}
	}
	return miss
}

// 死链检测意图：服务端直出
var (
	reLinkIntent = regexp.MustCompile(`(?i)(死链|坏链|失效(的)?(链接|网站|站)|链接(失效|检测|体检)|(检测|检查|测一下|测测|查一下|查查|看看)[^，。？?]{0,6}(链接|网址|死链)|(哪些|哪个|有没有)[^，。？?]{0,8}(打不开|访问不了|挂了|失效)|dead\s*links?|broken\s*links?)`)
	reLinkNeg    = regexp.MustCompile(`(删除|删掉|删了|清理|移除|移到|修复|替换)`)
)

// IsLinkCheckIntent “检测死链 / 哪些站打不开”这类只读问题（带删除/清理等写操作的交给模型走确认卡）
func IsLinkCheckIntent(text string) bool {
	t := strings.TrimSpace(text)
	if runeLen(t) > 40 {
		return false
	}
	return reLinkIntent.MatchString(t) && !reLinkNeg.MatchString(t)
}

var reListLink = regexp.MustCompile(`^\s*(?:[-*+]|\d{1,3}[.、)])\s+.*?\[([^\]\n]{1,200})\]\((https?://[^\s)]+)\)`)

// DedupeLinkLines 回答里重复的链接行只留第一次（QA r3 #5：同一个站在回答里出现两行）。
// 只看列表行（- / 1. 开头）里的第一个链接，按 标题 + 规范化网址 判重；正文段落不动。
func DedupeLinkLines(md string) string {
	lines := strings.Split(md, "\n")
	seen := map[string]bool{}
	out := lines[:0]
	for _, line := range lines {
		if m := reListLink.FindStringSubmatch(line); m != nil {
			k := strings.ToLower(strings.TrimSpace(m[1])) + "|" + NormalizeURLForDup(m[2])
			if seen[k] {
				continue
			}
			seen[k] = true
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

var reIDLine = regexp.MustCompile(`^\s*(?:[-*+]\s*)?#(\d+)\s+(\S.*?)\s*$`)

// CapIDListLines 模型回答里的「#编号 站名」名单护栏（2026-12-19 实测：纠正后模型逐条列
// 105 个缺描述站、id 一路编下去、同两个站名重复刷屏）。
// 规则：id 不存在或站名对不上 → 删行；同站名重复 → 只留第一次；整份回答最多列 20 行，
// 超出的收起并写明。服务端直出的回答不走这里（direct 已跳过）。
func CapIDListLines(md string, d *PanelData) string {
	const capLines = 20
	lines := strings.Split(md, "\n")
	seen := map[string]bool{}
	kept, dropped := 0, 0
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		m := reIDLine.FindStringSubmatch(line)
		if m == nil {
			out = append(out, line)
			continue
		}
		id, _ := strconv.Atoi(m[1])
		name := strings.TrimSpace(m[2])
		// 站名后面常跟（分组「X」#N）或描述：取第一个空格/括号前的主名核对
		main := name
		if i := strings.IndexAny(main, " （("); i > 0 {
			main = main[:i]
		}
		it, ok := d.ItemByID[id]
		if !ok || !strings.EqualFold(strings.TrimSpace(it.Title), main) {
			dropped++
			continue
		}
		k := strings.ToLower(main)
		if seen[k] || kept >= capLines {
			dropped++
			continue
		}
		seen[k] = true
		kept++
		out = append(out, line)
	}
	if dropped == 0 {
		return md
	}
	return strings.TrimSpace(strings.Join(out, "\n")) +
		fmt.Sprintf("\n\n（名单里另有 %d 条重复或对不上的，已收起；要处理缺描述直接说「补描述」，会出一张批量确认卡，不用逐条列。）", dropped)
}
