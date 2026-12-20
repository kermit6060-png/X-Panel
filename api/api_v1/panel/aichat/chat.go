package aichat

// 对话编排（对应 CF 版 aiChat/index.ts）。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"sun-panel/models"

	"gorm.io/gorm"
)

const (
	MaxSteps = 6
	// DefaultTurnBudget 一轮总时长预算：超过就不再给工具，让模型用已有信息收尾
	DefaultTurnBudget = 30 * time.Second
	// ReclaimAfterMs claim 后超过这么久没回报结果，允许再次确认（会重新校验）
	ReclaimAfterMs = 20 * 1000
	// HistoryMessages 带进模型的历史条数（原来 16 条：长清单回答原样带上，跟进问题慢到超时）
	HistoryMessages = 10
	// ToolResultRunes 单个工具结果给模型的上限
	ToolResultRunes = 6000
)

// 时间参数用 var 是为了测试能调小；线上不要改。
var (
	// TurnGrace 预算用完后留给收尾回答的时间；budget+grace 是一轮的硬上限（55 秒，SSE 有 8 秒心跳）
	TurnGrace = 25 * time.Second
	// 单次模型调用时限的上下界
	MaxCallTimeout = 25 * time.Second
	MinCallTimeout = 8 * time.Second
	// ModelIdleTimeout 流式输出开始后中途停住这么久就判定卡死（QA r2 #1）
	ModelIdleTimeout = 20 * time.Second
	// RetryMinLeft 单次调用一个字都没出就超时时，剩余时间够这么多才精简上下文重试一次
	RetryMinLeft = 10 * time.Second
	// FinalReserve 第二步起剩余时间不足这么多时，下一次调用直接收尾（不再给工具），避免三连调用拖到硬上限
	FinalReserve = 12 * time.Second
)

// 限流：主人 30 次/分钟，访客 8 次/分钟（按 actor）
var (
	LimitOwner = [2]int{30, 60}
	LimitGuest = [2]int{8, 60}
)

type Service struct {
	DB         *gorm.DB
	TurnBudget time.Duration
}

type TurnInput struct {
	Who       Identity
	Message   string
	SessionID string
	Debug     bool
	Chat      AIConfig // 对话模型（Chat* 覆盖后的配置）
	Base      AIConfig // 主配置（向量模型用）
}

type PublicChange struct {
	Index int `json:"index"`
	Change
	Text string `json:"text"`
}

type PublicProposal struct {
	ID      string         `json:"id"`
	Summary string         `json:"summary"`
	Status  string         `json:"status"`
	Changes []PublicChange `json:"changes"`
}

type TurnDebug struct {
	Tools  []TraceEntry `json:"tools"`
	Models []string     `json:"models"`
	Error  string       `json:"error,omitempty"`
}

type TurnResult struct {
	SessionID string          `json:"sessionId"`
	Reply     string          `json:"reply"`
	Sites     []SiteRef       `json:"sites"`
	Hits      []SiteRef       `json:"hits"`
	Proposal  *PublicProposal `json:"proposal"`
	// LinkReport 本轮做了死链检测时的完整结构化结果（全部条目，不截断；QA r3 #1）
	LinkReport *LinkReport `json:"linkReport,omitempty"`
	Debug      *TurnDebug  `json:"debug,omitempty"`
}

var reLinkInReply = regexp.MustCompile(`\]\(\s*(https?://[^\s)]+)\s*\)`)

func normURL(u string) string { return strings.TrimRight(strings.ToLower(strings.TrimSpace(u)), "/") }

// PickSites 回答里提到、但正文没有给链接的站才做成卡片，按出现顺序。正文已有 [站名](网址) 的不再重复出卡。
func PickSites(reply string, seen map[int]SiteRef, order []int) []SiteRef {
	lower := strings.ToLower(reply)
	linked := map[string]bool{}
	for _, m := range reLinkInReply.FindAllStringSubmatch(reply, -1) {
		linked[normURL(m[1])] = true
	}
	type pk struct {
		s   SiteRef
		pos int
	}
	var picked []pk
	got := map[int]bool{}
	for _, id := range order {
		s := seen[id]
		if s.URL != "" && linked[normURL(s.URL)] {
			continue
		}
		pos := -1
		if s.URL != "" {
			pos = strings.Index(lower, normURL(s.URL))
		}
		if pos < 0 && runeLen(s.Title) >= 2 {
			pos = indexWord(lower, strings.ToLower(s.Title))
		}
		if pos >= 0 && !got[s.ID] {
			got[s.ID] = true
			picked = append(picked, pk{s, pos})
		}
	}
	sort.SliceStable(picked, func(i, j int) bool { return picked[i].pos < picked[j].pos })
	out := []SiteRef{}
	for i, p := range picked {
		if i >= 8 {
			break
		}
		out = append(out, p.s)
	}
	return out
}

// indexWord 标题在回答里的位置；英文/数字开头或结尾的标题按词边界匹配（「Muse」不再命中「museum」，
// 「IP」不再命中「IP-Score」以外的任意字母串）。2026-12-20：死链追问底部出了无关的 TradingView/Muse 卡片。
func indexWord(hay, needle string) int {
	if needle == "" {
		return -1
	}
	isW := func(b byte) bool { return b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b >= 'A' && b <= 'Z' }
	from := 0
	for {
		i := strings.Index(hay[from:], needle)
		if i < 0 {
			return -1
		}
		i += from
		j := i + len(needle)
		okL := !isW(needle[0]) || i == 0 || !isW(hay[i-1])
		okR := !isW(needle[len(needle)-1]) || j >= len(hay) || !isW(hay[j])
		if okL && okR {
			return i
		}
		from = i + 1
	}
}

var (
	reBadLink  = regexp.MustCompile(`\[([^\]\n]{1,200})\]\s*[(（]\s*(https?://[^\s)）]+)\s*[)）]`)
	reHRule    = regexp.MustCompile(`(?m)^[ \t]*(?:-{3,}|\*{3,}|_{3,})[ \t]*$`)
	reManyNL   = regexp.MustCompile(`\n{3,}`)
	reNoteMark = regexp.MustCompile(`(?s)〔备注[:：].*?〕`)
)

// TidyReply 收尾清洗：修模型写坏的链接（括号里有空格、全角括号）、去掉分隔线和落单的 **
func TidyReply(md string) string {
	s := reBadLink.ReplaceAllString(md, "[$1]($2)")
	s = CloseDanglingLinks(s)
	s = reHRule.ReplaceAllString(s, "")
	s = reManyNL.ReplaceAllString(s, "\n\n")
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if strings.Count(line, "**")%2 == 1 {
			k := strings.LastIndex(line, "**")
			lines[i] = line[:k] + line[k+2:]
		}
	}
	s = strings.Join(lines, "\n")
	s = reManyNL.ReplaceAllString(s, "\n\n")
	return strings.TrimSpace(s)
}

// MdLink markdown 链接安全化：标题里的方括号换全角，网址里的括号和空格转义
func MdLink(title, u string) string {
	t := strings.NewReplacer("[", "【", "]", "】").Replace(title)
	t = strings.TrimSpace(reSpaces.ReplaceAllString(t, " "))
	if t == "" {
		// v3.5 #6：没有标题的站不能渲染成空链接（前端只剩“（分组）”）：用域名兜底
		t = strings.NewReplacer("[", "【", "]", "】").Replace(displayTitle("", u))
	}
	uu := strings.TrimSpace(u)
	uu = strings.NewReplacer("(", "%28", ")", "%29").Replace(uu)
	uu = reSpaceOne.ReplaceAllString(uu, "%20")
	return "[" + t + "](" + uu + ")"
}

var reSpaceOne = regexp.MustCompile(`\s`)

func shortDesc(t string) string {
	x := []rune(strings.TrimSpace(reSpaces.ReplaceAllString(t, " ")))
	if len(x) > 18 {
		return string(x[:18]) + "…"
	}
	return string(x)
}

// RenderList 列举类问题的确定性回答：数据已经查全，不用让模型一个字一个字地抄
func RenderList(topic string, sites, maybe []TopicRow) string {
	lines := make([]string, len(sites))
	for i, s := range sites {
		d := ""
		if s.Description != "" {
			d = " " + shortDesc(s.Description)
		}
		lines[i] = fmt.Sprintf("- %s%s（%s）", MdLink(s.Title, s.URL), d, s.Group)
	}
	extra := ""
	if len(maybe) > 0 {
		ls := make([]string, len(maybe))
		for i, m := range maybe {
			ls[i] = MdLink(m.Title, m.URL)
		}
		extra = "\n\n可能也算：" + strings.Join(ls, "、")
	}
	return fmt.Sprintf("收藏里的%s类网站有 %d 个：\n\n%s%s", topic, len(sites), strings.Join(lines, "\n"), extra)
}

// RenderNews 新闻的确定性回答：标题链接 + 来源 + 时间，不经过模型（模型抄长网址会截断，还慢）
func RenderNews(userText string, rows []NewsRow) string {
	topic := NewsQuery(userText)
	head := "最近 3 天的新闻，最新在前："
	if topic != "" {
		head = "「" + topic + "」相关" + head
	}
	if len(rows) > 8 {
		rows = rows[:8]
	}
	lines := make([]string, len(rows))
	for i, r := range rows {
		var meta []string
		if r.Source != "" {
			meta = append(meta, r.Source)
		}
		if r.Date != "" {
			meta = append(meta, r.Date)
		}
		m := ""
		if len(meta) > 0 {
			m = "  " + strings.Join(meta, " · ")
		}
		lines[i] = fmt.Sprintf("%d. %s%s", i+1, MdLink(r.Title, r.URL), m)
	}
	return head + "\n\n" + strings.Join(lines, "\n")
}

var (
	reErrSub     = regexp.MustCompile(`(?i)too many subrequests`)
	reErrTimeout = regexp.MustCompile(`(?i)timeout|timed out|aborted|deadline exceeded`)
	reErr429     = regexp.MustCompile(`(?i)\b429\b|rate limit|too many requests`)
	reErr5xx     = regexp.MustCompile(`(?i)\b5\d\d\b|internal error|bad gateway|unavailable`)
	reErrQuota   = regexp.MustCompile(`(?i)neurons|quota|daily limit`)
	reHasCJK     = regexp.MustCompile(`[\x{4e00}-\x{9fa5}]`)
)

// FriendlyErr 错误 → 给用户看的话。模型服务报错（ProviderError）用固定中文说明，原始报错只在服务端日志里（QA r3 #2）。
func FriendlyErr(err error) string {
	if err == nil {
		return ""
	}
	var pe *ProviderError
	if errors.As(err, &pe) {
		return pe.Error()
	}
	var uf ErrUserFacing
	if errors.As(err, &uf) {
		return uf.Msg
	}
	return FriendlyError(err.Error())
}

// reErrAuth 认证/权限类报错（密钥无效等），不论来源，一律不把原文给用户
var reErrAuth = regexp.MustCompile(`(?i)\b40[13]\b|invalid api key|api[_ ]?key|authentication|unauthori[sz]ed|forbidden|permission denied`)

// FriendlyError 把底层错误翻成人话，不把英文报错直接甩给用户
func FriendlyError(msg string) string {
	switch {
	case reErrAuth.MatchString(msg):
		return MsgModelConfig
	case reErrSub.MatchString(msg):
		return "这一轮要访问的网址太多了，剩下的由后台继续检测，稍后再问一次。"
	case reErrTimeout.MatchString(msg):
		return "AI 响应超时了，再发一次通常就好。"
	case reErr429.MatchString(msg):
		return "AI 服务这会儿太忙，过一分钟再试。"
	case reErr5xx.MatchString(msg):
		return "AI 服务暂时出错了，再发一次试试。"
	case reErrQuota.MatchString(msg):
		return "今天的免费 AI 额度用完了，明天自动恢复。"
	case reHasCJK.MatchString(msg) && runeLen(msg) < 80:
		return msg
	}
	return "AI 调用失败了，再发一次试试。"
}

func publicProposal(p *Proposal) *PublicProposal {
	if p == nil {
		return nil
	}
	out := &PublicProposal{ID: p.ID, Summary: p.Summary, Status: p.Status, Changes: make([]PublicChange, len(p.Changes))}
	for i, c := range p.Changes {
		out.Changes[i] = PublicChange{Index: i, Change: c, Text: DescribeChange(c)}
	}
	return out
}

var weekdays = []string{"星期日", "星期一", "星期二", "星期三", "星期四", "星期五", "星期六"}

func todayCN() string {
	t := time.Now().In(cst)
	return fmt.Sprintf("%d年%d月%d日%s", t.Year(), int(t.Month()), t.Day(), weekdays[t.Weekday()])
}

// ErrUserFacing 直接给用户看的错误（不经 FriendlyError 改写）
type ErrUserFacing struct{ Msg string }

func (e ErrUserFacing) Error() string { return e.Msg }

// Turn 一轮对话。emit 推送 SSE 事件（非流式时传空函数）。返回 error 时前端显示错误。
func (s *Service) Turn(ctx context.Context, in TurnInput, emit func(event string, data any)) (*TurnResult, error) {
	if emit == nil {
		emit = func(string, any) {}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	db := s.DB
	userText := runeSlice(strings.TrimSpace(in.Message), 2000)
	if userText == "" {
		return nil, errors.New("消息为空")
	}
	actor := in.Who.Actor()
	guest := in.Who.Guest
	lim := LimitOwner
	if guest {
		lim = LimitGuest
	}
	if RateLimited(db, actor, lim[0], lim[1]) {
		return nil, errors.New("问得太快了，歇一分钟再来")
	}
	// v3.4 时限：硬上限 HardTurnBudget（默认 45 秒，XPANEL_AI_TURN_BUDGET）；超过 hard-SoftReserve 不再给工具。
	// 单次模型调用 MaxCallTimeout（默认 25 秒，XPANEL_AI_CALL_TIMEOUT）。Service.TurnBudget 非 0 时按旧口径（软预算 + TurnGrace）。
	hardStop := HardTurnBudget
	budget := hardStop - SoftReserve
	if budget < 5*time.Second {
		budget = hardStop / 2
	}
	if s.TurnBudget > 0 {
		budget = s.TurnBudget
		hardStop = budget + TurnGrace
	}
	started := time.Now()
	data, err := LoadPanel(db, in.Who.UserID, guest)
	if err != nil {
		return nil, errors.New("读取面板数据失败")
	}
	var prefs []Pref
	if !guest {
		prefs = ListPrefs(db, in.Who.UserID)
	}
	sessionID, err := EnsureSession(db, in.SessionID, in.Who.UserID, actor)
	if err != nil {
		return nil, errors.New("创建会话失败")
	}
	history := LoadHistory(db, sessionID, HistoryMessages)
	// v3.5 #2：整轮硬时限（XPANEL_AI_TURN_BUDGET，默认 45 秒）覆盖模型调用、重试、工具（含链接检测、向量检索、新闻）。
	// 用户点停止仍按 ctx 判断；bctx 到点只代表“时间用完”，用已有内容收尾 + 确定性兜底。
	// v3.6（提速）：截止时间从本轮开始算（started+hardStop），读库的时间也算在内。
	bctx, bcancel := context.WithDeadline(ctx, started.Add(hardStop))
	defer bcancel()
	// v3.6（提速）：单次调用模式（XPANEL_AI_SINGLE_CALL=0 退回旧的多轮工具模式，仅排障）
	fast := SingleCallEnabled
	// v3.5 对话理解：错别字/繁体 → 纠正/继续/回到某类别 → 指代。原话照常存库，intentText 只用于识别。
	normText := NormalizeTypos(userText)
	conv := LoadConvState(db, sessionID)
	listed, recent, foreignList := LastListedFull(db, sessionID)
	intentText := normText
	excludeTopic := ""
	rewritten := false
	preReply, preTrace := "", ""
	supersedeID := ""
	// r7：「不对，我说的是 B」只给了站名、上一张卡是待确认的删除/移动 → 按同样的操作换成 B，旧卡作废
	r7Rest, r7Split := SplitCorrection(normText)
	r7Cmd := ""
	if r7Split && !guest {
		if cmd, oldID := RetargetLastProposal(db, sessionID, in.Who.UserID, data, r7Rest); cmd != "" {
			r7Cmd, supersedeID = cmd, oldID
		}
	}
	if r7Cmd != "" {
		intentText, rewritten = r7Cmd, true
	} else if IsContinue(normText) {
		if conv.Pending != "" {
			intentText, rewritten = conv.Pending, true
		} else {
			preReply, preTrace = "上一条已经答完了。想接着聊哪部分？可以直接说，比如「第一个是做什么的」「再列一下视频网站」。", "pre:continue"
		}
	} else if c, ok := ParseCorrection(normText); ok {
		if c.Bare {
			preReply, preTrace = "好，哪里不对？告诉我你要的是什么（比如「我是说音乐网站」），我按新的说法重新来。面板没有改动。", "pre:correction"
		} else {
			intentText, excludeTopic = c.Rewrite(conv.LastIntent)
			rewritten = true
		}
	} else if r7Split {
		// r7：「算了，删除 A」——去掉纠正开头，后半句当作新的请求
		intentText, rewritten = r7Rest, true
	}
	if key, rest, ok := ParseTopicReturn(intentText); ok {
		if l := conv.TopicLists[key]; len(l) > 0 {
			listed, recent = l, l
		}
		if rest == "" {
			rest = "有哪些" + key + "网站"
		}
		intentText, rewritten = rest, true
	}
	// 「刚才那个」：上一条回答没提到站时，往回看 4 条里最近只提到一个站的那条（v3.5 #16）
	if len(recent) == 0 && len(conv.LastSingle) == 1 {
		recent = conv.LastSingle
	}
	workText, refs, refAmb := ResolveRefsCtx(intentText, listed, recent)
	// v3.5 #34：英文指代（the second one / the last one / it）
	if len(refs) == 0 {
		if w2, r2, amb2 := ResolveEnglishRefs(workText, listed, recent); len(r2) > 0 {
			workText, refs, refAmb = w2, r2, false
		} else if amb2 {
			refAmb = true
		}
	}
	// v3.5 #12：用户没表达写意图（只说站名、问问题）时，模型拿不到 propose_changes；服务端直出的写操作不受影响
	writeIntent := HasWriteIntent(intentText) || conv.PendingDup != nil || conv.PendingAdd != nil
	tools := ToolDefs(guest)
	allowed := map[string]bool{}
	for _, t := range tools {
		allowed[t.Function.Name] = true
	}
	modelTools := tools
	maxSteps := MaxSteps
	if fast {
		// v3.6（提速）：交给模型的工具精简成 补查 / 联网 / 抓网页 / 出卡 / 记偏好（allowed 仍是全集，服务端直出要用）
		modelTools = FastToolDefs(guest)
		maxSteps = FastMaxSteps
	}
	modelAllowed := allowed
	if !writeIntent {
		// v3.5 #12：没写动词 → 模型拿不到出卡工具（单次调用模式同样适用）
		modelTools = withoutTool(modelTools, "propose_changes")
		modelAllowed = map[string]bool{}
		for k, v := range allowed {
			if k != "propose_changes" {
				modelAllowed[k] = v
			}
		}
	}
	tc := &ToolCtx{Ctx: bctx, DB: db, UserID: in.Who.UserID, Guest: guest, SessionID: sessionID, Data: data,
		Search: NewSiteSearch(bctx, db, in.Who.UserID, in.Base, data), Seen: map[int]SiteRef{}, Allowed: allowed, UserText: workText,
		NewsProxy: in.Chat.NewsProxy}
	tc.Search.EmbedTimeout = EmbedTimeoutTurn
	for _, r := range refs {
		if it, ok := data.ItemByID[r.ID]; ok {
			tc.see(data.ToRef(it))
		}
	}
	ns := data.NavStats()
	pgs := make([]PromptGroup, len(data.Groups))
	for i, g := range data.Groups {
		pgs[i] = PromptGroup{ID: g.ID, Title: g.Title, Count: data.CountInGroup(g.ID), Webpage: g.GroupType == "webpage"}
	}
	messages := []ChatMsg{{Role: "system", Content: BuildSystemPrompt(PromptInput{Guest: guest, Today: todayCN(), Prefs: prefs,
		Total: ns.Sites, GroupCount: ns.Groups, Bookmarks: ns.Bookmarks, Groups: pgs, Fast: fast})}}
	messages = append(messages, history...)
	modelUser := userText
	if rewritten {
		modelUser = intentText + "\n（系统：用户原话是「" + userText + "」，服务端已按上下文把它理解为上面这句（纠正/继续/回到之前的话题），按这句回答。）"
	}
	if hint := RefHint(refs, refAmb, listed); hint != "" {
		modelUser += "\n" + hint
	} else if foreignList {
		// r7：上一轮列的是新闻/联网结果，「第二个」不是面板站，不能删改面板
		if hint := ForeignRefHint(intentText); hint != "" {
			modelUser += "\n" + hint
		}
	}
	if !writeIntent && !guest {
		modelUser += "\n（系统：用户这句话没有要求修改面板，只回答问题，不要提议移动、删除或添加。）"
	}
	if notes := LongAskPrefetch(tc, userText); len(notes) > 0 {
		modelUser += "\n（系统：" + strings.Join(notes, "；") + "）"
	}
	turnStart := len(messages) // 本轮用户消息的位置（重试时精简上下文用）
	emit("session", J{"sessionId": sessionID})

	var trace []TraceEntry
	reply := ""
	errMsg := ""
	direct := false
	var used []string
	metaTopic := ""
	var pendDup *PendingDup
	var pendAdd *PendingAdd
	usedFallback := false
	multiPrefix, multiRest := "", ""
	finish := func(name, r string) {
		reply = r
		trace = append(trace, TraceEntry{Name: name, OK: true})
		direct = true
		emit("delta", J{"text": r})
	}
	if preReply != "" {
		finish(preTrace, preReply)
	}
	if !direct && IsStopOnly(normText) {
		finish("pre:stop", "好，先停在这里。面板没有改动，你想好了再告诉我下一步。")
	}
	// v3.5 #34：「好的确认」「确定」：文字确认不执行任何改动，提示去点卡片按钮；绝不拿这句话去搜索
	if !direct && IsConfirmPhrase(normText) {
		finish("pre:confirm_text", ConfirmPhraseReply(!guest && PendingProposalOf(db, conv, in.Who.UserID)))
	}
	// 「好」「嗯」「可以」：没上下文时不掉进模型；「好」不等于确认执行（写操作只能点确认卡）
	if !direct && conv.PendingDup == nil && conv.PendingAdd == nil && IsShortAffirm(normText) && !IsContinue(normText) {
		finish("pre:short_affirm", "好。提醒一句：要改面板得点确认卡上的确认，我才执行；你也可以直接说下一步，比如「帮我整理」或「健康报告」。")
	}
	// 上一轮在等用户选择（网址已收藏 / 没说分组）
	if !direct && (conv.PendingDup != nil || conv.PendingAdd != nil) {
		if r, ok := RunPendingFollowUp(tc, intentText, conv); ok {
			emit("progress", J{"text": toolLabel("propose_changes"), "tool": "propose_changes"})
			finish("pre:pending_choice", r.Reply)
		}
	}
	// 「刚才那个删掉」但上一轮提到了好几个：列出候选，不交给模型猜
	if !direct && refAmb && len(refs) == 0 && HasWriteIntent(intentText) && len(recent) > 1 {
		finish("pre:ref_ambiguous", AmbiguousRefReply(recent))
	}
	if !direct && IsUselessDeleteIntent(intentText) {
		finish("pre:useless", UselessDeleteReply(data))
	}
	if !direct && IsFunIntent(intentText) {
		finish("pre:fun", FunList(data, guest))
	}
	// 单站添加：「添加 NAME URL 到 GROUP」（网址已收藏/没说分组时先问）
	if !direct {
		if r, ok := RunDirectAddOne(tc, workText); ok {
			emit("progress", J{"text": toolLabel("propose_changes"), "tool": "propose_changes"})
			pendDup, pendAdd = r.PendingDup, r.PendingAdd
			finish("pre:direct_add_one", r.Reply)
		}
	}
	// 补描述 / 改描述
	if !direct {
		if r, ok := RunDirectDescribe(tc, workText); ok {
			emit("progress", J{"text": toolLabel("propose_changes"), "tool": "propose_changes"})
			finish("pre:direct_describe", r)
		}
	}
	if !direct {
		if r, ok := RecommendFromList(data, intentText, listed); ok {
			finish("pre:recommend", r)
		}
	}

	// 「第一个是做什么的」：指代解析成单个站、站有描述 → 直接回答（v3.4）
	if !direct {
		if r, ok := AnswerWhatIs(workText, refs, data); ok {
			finish("pre:what_is", r)
		} else if r, ok := AnswerWhichGroup(workText, refs, data); ok {
			// 2026-12-21 实测：「它在哪个分组」整句复读上一轮介绍
			finish("pre:which_group", r)
		} else if len(refs) == 1 && IsEnglishWhatIs(workText) {
			// v3.5 #34：「what about the second one?」用库里存的信息直接回答
			if it, ok := data.ItemByID[refs[0].ID]; ok {
				finish("pre:what_is_en", siteAnswer(data, it))
			}
		}
	}

	// 「帮我整理」「都弄」「太乱了」：服务端算好候选改动直接出确认卡，0 次模型调用（QA r2 #1；v3.5 #19）
	if !direct && (IsOrganizeIntent(intentText) || IsDoAllIntent(intentText) || IsMessyIntent(intentText)) {
		emit("progress", J{"text": toolLabel("propose_changes"), "tool": "propose_changes"})
		t0 := time.Now()
		reply = RunOrganize(tc)
		trace = append(trace, TraceEntry{Name: "pre:organize", OK: tc.Proposal != nil, Ms: time.Since(t0).Milliseconds()})
		direct = true
		emit("delta", J{"text": reply})
	}

	// 「查重」：重复网址直接出删除确认卡（v3.4）
	if !direct && IsDedupeIntent(intentText) {
		emit("progress", J{"text": toolLabel("propose_changes"), "tool": "propose_changes"})
		reply = RunDedupe(tc)
		trace = append(trace, TraceEntry{Name: "pre:dedupe", OK: tc.Proposal != nil})
		direct = true
		emit("delta", J{"text": reply})
	}
	// 「添加 A 网址、B 网址 到 X」：网址齐全、分组能对上时直接出卡（v3.4：批量添加不再等模型逐个抓网页）
	if !direct {
		if r, ok := RunDirectAdd(tc, workText); ok {
			emit("progress", J{"text": toolLabel("propose_changes"), "tool": "propose_changes"})
			reply = r
			trace = append(trace, TraceEntry{Name: "pre:direct_add", OK: tc.Proposal != nil})
			direct = true
			emit("delta", J{"text": reply})
		}
	}
	// 「删除 X」「把 X 移到 Y」「刚才那个删掉」：站名、分组名唯一对上时服务端直接出卡，0 次模型调用（QA r4 D-9a；v3.5 #16）
	if !direct {
		if r, ok := RunDirectWrite(tc, workText); ok {
			emit("progress", J{"text": toolLabel("propose_changes"), "tool": "propose_changes"})
			reply = r
			trace = append(trace, TraceEntry{Name: "pre:direct_write", OK: tc.Proposal != nil})
			direct = true
			if supersedeID != "" && tc.Proposal != nil {
				if ok, _ := SetProposalStatusGuarded(db, supersedeID, in.Who.UserID, "cancelled", nil, "pending"); ok {
					reply += "\n\n上一张确认卡已作废，以这张为准。"
					emit("proposal_cancelled", J{"id": supersedeID})
				}
			}
			emit("delta", J{"text": reply})
		}
	}
	// v3.6（提速）：「把 X 移到 Y」X 对不上唯一的站 → 列近似候选问用户 / 直说没有（不交给模型去猜）
	if !direct && !guest && allowed["propose_changes"] {
		if r, ok := DirectMoveAsk(data, workText); ok {
			finish("pre:move_ask", r)
		}
	}
	// 「我的面板有几个站」：统一口径直出，只列真实存在的分组（QA r4 D3）；v3.6：繁体/错别字先归一化
	if !direct && (IsCountOnly(intentText) || IsCountOnly(NormalizeIntentText(intentText))) {
		finish("pre:count", RenderCount(data, guest))
	}

	// 2026-12-20：死链报告后的追问（「很多是好的啊」「有外网就可以打开啊」）：按库里的检测记录直出，
	// 说明探测网络和用户浏览器不同，给「忽略检测」确认卡；不交模型（模型会再调 check_links 复读整份报告、编“均能正常访问”）
	if !direct && !guest && allowed["check_links"] && conv.LastTopic == TopicLinkCheck && IsLinkDispute(intentText) {
		emit("progress", J{"text": "正在核对检测记录"})
		tc.Probed = true // 追问不重新探测：同一台服务器、同一条代理，结果不会变
		t0 := time.Now()
		reply = LinkFollowUp(tc, userText)
		trace = append(trace, TraceEntry{Name: "pre:link_followup", OK: true, Ms: time.Since(t0).Milliseconds()})
		metaTopic = TopicLinkCheck
		direct = true
		emit("delta", J{"text": reply})
	}

	// 「检测死链 / 哪些站打不开」：服务端直出完整报告，0 次模型调用（QA r3 #1：模型只列 4 个就写“等”）
	if !direct && !guest && allowed["check_links"] && IsLinkCheckIntent(intentText) {
		emit("progress", J{"text": toolLabel("check_links"), "tool": "check_links"})
		t0 := time.Now()
		result := RunTool(tc, "check_links", "{}")
		okv, _ := result["ok"].(bool)
		trace = append(trace, TraceEntry{Name: "pre:check_links", Args: "{}", OK: okv, Ms: time.Since(t0).Milliseconds()})
		if okv && tc.LinkReport != nil {
			reply = tc.LinkReport.Text
			metaTopic = TopicLinkCheck
		} else {
			reply = "这次链接检测没跑完（" + strings.TrimSpace(str(result["error"])) + "）。后台管家每 30 分钟会接着检测，稍后再说「检测死链」看结果。"
		}
		direct = true
		emit("delta", J{"text": reply})
	}

	// 「健康报告」：纯服务端（v3.5 #4：不论模型快慢，几百毫秒内出结果）
	if !direct && IsHealthIntent(intentText) {
		if guest {
			finish("pre:health", "访客看不到面板体检结果，登录后再试。")
		} else {
			finish("pre:health", HealthReport(db, in.Who.UserID, data))
		}
	}

	// 多意图连写（v3.5 #14）：能服务端回答的几段直接答，剩下的交给模型（同一轮预算内）；部分回答也算
	if !direct && !reWriteIntent.MatchString(intentText) {
		if parts := SplitIntents(intentText); len(parts) >= 2 {
			answered, rest, key := AnswerMulti(tc, parts)
			n := len(answered)
			if n >= 2 || (n >= 1 && reMultiConnective.MatchString(intentText)) {
				trace = append(trace, TraceEntry{Name: "pre:multi", Args: fmt.Sprintf("%d/%d", n, len(parts)), OK: true})
				if key != "" {
					metaTopic = key
				}
				head := strings.Join(answered, "\n\n")
				if len(rest) == 0 {
					finish("pre:multi_all", head)
				} else {
					reply = head + "\n\n"
					emit("delta", J{"text": reply})
					multiPrefix = reply
					multiRest = strings.Join(rest, "；")
					modelUser = multiRest + "\n（系统：用户这句话里的其他部分服务端已经回答了，你只回答这部分：" + multiRest + "）"
				}
			}
		}
	}

	// v3.6（提速）：「X 分组有几个站」→ 只答数量；「X 分组有哪些」分组名错一个字唯一近似时列出并说明按哪个理解、
	// 多个接近时问。排在 v3.5 的 GroupListDirect 前面（它不区分“几个/哪些”、也不说明近似），对不上的再交给它。
	if !direct && multiPrefix == "" && len(refs) == 0 && !refAmb && !(foreignList && refWords(intentText)) {
		for _, f := range []struct {
			name string
			fn   func(*PanelData, string) (string, bool)
		}{{"pre:group_count", DirectGroupCount}, {"pre:group_list", DirectGroupList}} {
			if r, ok := f.fn(data, intentText); ok {
				finish(f.name, r)
				break
			}
		}
	}
	// 「shipin 分组有哪些网站」「視頻分组里有什么」：分组名（含拼音/繁简/同义）唯一对上 → 列出该组（v3.5 #11）
	if !direct && multiPrefix == "" {
		if r, ok := GroupListDirect(data, intentText); ok {
			finish("pre:group_list", r)
		}
	}
	// 「Photopea 是啥」：收藏里有、有描述 → 直接用描述回答（v3.5 #21）
	if !direct && multiPrefix == "" {
		if r, _, ok := AnswerWhatIsName(data, workText); ok {
			finish("pre:what_is_name", r)
		}
	}
	// 只说站名（「哔哩哔哩」）：回答在哪、是什么，绝不出写操作卡（v3.5 #12）
	if !direct && multiPrefix == "" {
		if r, ok := AnswerBareName(data, workText); ok {
			finish("pre:bare_name", r)
		}
	}

	// v3.6（提速）：按名字找站（「打开 X」「X 的网址」「X 在哪个分组」）—— 排在 v3.5 的站名直出之后；
	// 有指代或上一轮是新闻/联网结果时不走这里，保留 r7 的保护。
	if !direct && multiPrefix == "" && len(refs) == 0 && !refAmb && !(foreignList && refWords(intentText)) {
		for _, f := range []struct {
			name string
			fn   func(*PanelData, string) (string, bool)
		}{{"pre:find_site", DirectFindSite}} {
			if r, ok := f.fn(data, intentText); ok {
				finish(f.name, r)
				break
			}
		}
	}

	messages = append(messages, ChatMsg{Role: "user", Content: modelUser})

	// 意图预取：列举类、新闻类问题服务端先查，省掉模型“决定调工具”那一轮
	var intent *Intent
	enList := false
	if !direct && multiPrefix == "" {
		// v3.5 #34：英文列举（list my AI tools / show my video sites）
		if key, ok := EnglishListTopic(intentText); ok {
			intent, enList = &Intent{Kind: "list", Topic: key}, true
		} else {
			intent = DetectIntent(intentText)
		}
	}
	if intent != nil && !direct {
		name := "web_search"
		args := J{"query": intent.Query, "news": true}
		if intent.Kind == "list" {
			name = "list_by_topic"
			args = J{"topic": intent.Topic}
			if tp := TopicOf(intent.Topic); tp != nil {
				metaTopic = tp.Key
			}
		}
		if allowed[name] {
			emit("progress", J{"text": toolLabel(name), "tool": name})
			t0 := time.Now()
			argStr := toJSON(args)
			result := RunTool(tc, name, argStr)
			okv, _ := result["ok"].(bool)
			trace = append(trace, TraceEntry{Name: "pre:" + name, Args: argStr, OK: okv, Ms: time.Since(t0).Milliseconds()})
			wantsAll := reWantsAll.MatchString(intentText)
			simple := IsSimpleList(intentText) || enList
			sites, _ := result["sites"].([]TopicRow)
			maybe, _ := result["maybe"].([]TopicRow)
			if excludeTopic != "" {
				sites = excludeTopicRows(sites, excludeTopic, metaTopic)
				maybe = excludeTopicRows(maybe, excludeTopic, metaTopic)
			}
			if intent.Kind == "list" && okv && len(sites) > 0 && (wantsAll || simple) {
				// 确定的全列；“可能”的只挂语义明显接近、且不属于别的类的，最多 3 个
				reply = RenderList(intent.Topic, sites, PickMaybe(intent.Topic, sites, maybe))
				direct = true
				emit("delta", J{"text": reply})
			} else if intent.Kind == "list" && okv && len(sites) == 0 && simple {
				// v3.4：收藏里没有这一类 → 直接说，不等模型（要推荐再说一句，我联网找）
				reply = RenderListEmpty(intent.Topic, maybe)
				direct = true
				emit("delta", J{"text": reply})
			} else if intent.Kind == "news" {
				// 新闻一律服务端直出：0 次模型调用，链接完整不会被截断
				reply = newsReply(result, intentText, guest)
				direct = true
				emit("delta", J{"text": reply})
			} else {
				id := fmt.Sprintf("pre_%s", strings.ToLower(fmt.Sprintf("%x", time.Now().UnixMilli())))
				messages = append(messages,
					ChatMsg{Role: "assistant", ToolCalls: []ToolCall{{ID: id, Type: "function", Function: ToolCallFunc{Name: name, Arguments: argStr}}}},
					ChatMsg{Role: "tool", ToolCallID: id, Name: name, Content: runeSlice(toJSON(result), ToolResultRunes)})
			}
		}
	}

	// v3.6（提速）：服务端预选候选站（检索前 12 + 上一轮列出的站），写进本轮用户消息，模型一次答完
	if fast && !direct {
		pre := PreselectSites(tc, workText, listed, recent, refs)
		for _, sr := range pre.All() {
			tc.see(sr)
		}
		messages[turnStart].Content += "\n" + CandidateBlock(pre, data, len(data.Items))
		trace = append(trace, TraceEntry{Name: "pre:preselect", Args: fmt.Sprintf("prev=%d hits=%d", len(pre.Prev), len(pre.Hits)), OK: true})
	}

	onDelta := func(t string) { emit("delta", J{"text": t}) }
	// callTimeout 单次模型调用的时限：不超过一轮硬上限的剩余时间（QA #7：写请求挂 60~80 秒后 Failed to fetch）
	callTimeout := func() time.Duration {
		left := hardStop - time.Since(started)
		if left > MaxCallTimeout {
			left = MaxCallTimeout
		}
		if left < MinCallTimeout {
			left = MinCallTimeout
		}
		return left
	}
	// callModel 调一次模型；正文里的工具调用文本不推给前端，并尝试解析成真正的工具调用（QA #4）
	// 超时处理（QA r2 #1）：已经输出了一部分文字 → 保留并标注没写完；一个字都没出 → 剩余时间够就精简上下文重试一次。
	retried := false
	busyRetried := false
	truncated := false
	// v3.6（提速）：主模型失败（429/5xx/超时/连续两次空回）时，provider=workers-ai 才换同账号的 Gemma 兜底一次；
	// 家里网关等其它 provider 沿用原来的“精简重试 / 忙时重试”。
	fbCfg, fbOK := FallbackConfig(in.Chat)
	fbUsed := false
	left := func() time.Duration { return hardStop - time.Since(started) }
	// attempt 调一次模型；超时但已经输出了一部分文字 → 当作结果保留（partial=true）
	attempt := func(cfg AIConfig, req ChatRequest) (*ChatResult, bool, error) {
		req.Timeout = callTimeout()
		req.IdleTimeout = ModelIdleTimeout
		g := NewStreamGuard(onDelta)
		res, err := Chat(bctx, cfg, req, g.Write)
		g.Flush()
		if te, isTO := IsTimeout(err); isTO && te.Partial != nil {
			part := te.Partial.Content
			if k := markerIndex(part); k >= 0 {
				part = part[:k]
			}
			if strings.TrimSpace(part) != "" {
				truncated = true
				return &ChatResult{Content: part, FinishReason: "timeout"}, true, nil
			}
		}
		return res, false, err
	}
	callModel := func(req ChatRequest) (*ChatResult, error) {
		res, partial, err := attempt(in.Chat, req)
		if partial {
			return res, nil
		}
		// 空回（没文字也没工具调用）= 失败：同模型再要一次（GLM/Gemma 偶发）
		if err == nil && IsEmptyResult(res) {
			if ctx.Err() == nil && left() >= EmptyRetryMinLeft {
				used = append(used, "model:empty-retry")
				res, partial, err = attempt(in.Chat, req)
				if partial {
					return res, nil
				}
			}
			if err == nil && IsEmptyResult(res) {
				err = ErrEmptyReply
			}
		}
		_, isTO := IsTimeout(err)
		if err != nil && fbOK && !fbUsed && (isTO || IsBusyErr(err) || errors.Is(err, ErrEmptyReply)) && ctx.Err() == nil && left() >= FallbackMinLeft {
			// workers-ai：换 Gemma 兜底一次（超时的话顺便精简上下文）
			fbUsed = true
			used = append(used, "model:fallback-gemma")
			emit("progress", J{"text": "主模型这会儿不顺，换备用模型再试一次"})
			if isTO {
				req.Messages = compactForRetry(req.Messages, turnStart)
			}
			res, partial, err = attempt(fbCfg, req)
			if partial {
				return res, nil
			}
			if err == nil && IsEmptyResult(res) {
				err = ErrEmptyReply
			}
		} else if err != nil && !fbOK {
			if _, isTO := IsTimeout(err); isTO && !retried && ctx.Err() == nil && bctx.Err() == nil && left() >= RetryMinLeft {
				retried = true
				used = append(used, "model:retry")
				emit("progress", J{"text": "模型有点慢，精简后再试一次"})
				req.Messages = compactForRetry(req.Messages, turnStart)
				res, partial, err = attempt(in.Chat, req)
				if partial {
					return res, nil
				}
			}
			// v3.4：模型服务 429 / 5xx（Workers AI “太忙”）→ 短暂等待后重试一次
			if err != nil && IsBusyErr(err) && !busyRetried && ctx.Err() == nil && bctx.Err() == nil && left() >= RetryBusyMinLeft {
				busyRetried = true
				used = append(used, "model:busy-retry")
				emit("progress", J{"text": "模型服务有点忙，稍等重试一次"})
				if sleepCtx(bctx, RetryBackoff) {
					res, partial, err = attempt(in.Chat, req)
					if partial {
						return res, nil
					}
				}
			}
			if err == nil && IsEmptyResult(res) {
				err = ErrEmptyReply
			}
		}
		if err != nil {
			return nil, err
		}
		if len(res.ToolCalls) == 0 && markerIndex(res.Content) >= 0 {
			calls, rest := ParseTextToolCalls(res.Content, modelAllowed)
			if len(req.Tools) == 0 {
				calls = nil // 收尾轮不给工具，解析出来也不执行
			}
			res.Content = rest
			res.ToolCalls = calls
		}
		return res, nil
	}
	func() {
		for step := 0; step < maxSteps && !direct; step++ {
			if ctx.Err() != nil {
				return // 用户点了停止 / 连接断开：不再调模型和工具
			}
			if bctx.Err() != nil || time.Since(started) > hardStop {
				errMsg = "这次处理太久了，先停在这里"
				return
			}
			overBudget := time.Since(started) > budget
			// 第二步起剩余时间不够“工具 + 再答一次”，这一步就直接收尾
			last := step == maxSteps-1 || overBudget || (step > 0 && hardStop-time.Since(started) < FinalReserve)
			// v3.6 单次调用模式的收尾轮：用户要改面板（有写动词）、这一轮还没出卡时，只给 propose_changes（查完再出卡，不多一轮）
			finalCard := fast && last && step > 0 && writeIntent && !guest && allowed["propose_changes"] && tc.Proposal == nil && !tc.TaintBlocked && reWriteVerbs.MatchString(workText)
			if last && step > 0 {
				if finalCard {
					messages = append(messages, ChatMsg{Role: "user", Content: "（系统：请用已经查到的信息直接回答用户；要修改面板就现在调用 propose_changes，不要调用其它工具。）"})
				} else {
					messages = append(messages, ChatMsg{Role: "user", Content: "（系统：时间不多了，请用已经查到的信息直接回答用户，不要再调用工具。）"})
				}
			}
			req := ChatRequest{Messages: messages}
			if !last {
				req.Tools = modelTools
			} else if finalCard {
				req.Tools = onlyTool(tools, "propose_changes")
			}
			used = append(used, "model")
			res, err := callModel(req)
			if err != nil {
				errMsg = FriendlyErr(err)
				return
			}
			if len(res.ToolCalls) == 0 {
				reply += res.Content
				if !fast && strings.TrimSpace(reply) == "" && !last && time.Since(started) < hardStop {
					// 模型偶尔空回（Workers AI 已知问题），不带工具再要一次答案
					messages = append(messages, ChatMsg{Role: "user", Content: "（系统：请根据以上信息直接回答用户，不要输出工具调用。）"})
					used = append(used, "model")
					again, err := callModel(ChatRequest{Messages: messages})
					if err != nil {
						errMsg = FriendlyErr(err)
						return
					}
					reply = again.Content
				}
				return
			}
			// 中间轮模型说的话（如“我查一下”）也保留，用户已经在流里看到了
			if strings.TrimSpace(res.Content) != "" {
				reply += strings.TrimSpace(res.Content) + "\n\n"
				emit("delta", J{"text": "\n\n"})
			}
			messages = append(messages, ChatMsg{Role: "assistant", Content: res.Content, ToolCalls: res.ToolCalls})
			// 读外部内容的工具先跑，污染标记先于写操作生效（QA r2 #2）
			for _, call := range OrderToolCalls(res.ToolCalls) {
				if ctx.Err() != nil {
					return // 停止：工具之间也检查，剩下的工具不再跑
				}
				if bctx.Err() != nil {
					errMsg = "这次处理太久了，先停在这里"
					return
				}
				emit("progress", J{"text": toolLabel(call.Function.Name), "tool": call.Function.Name})
				t0 := time.Now()
				var result J
				if call.Function.Name == "propose_changes" && !writeIntent {
					// v3.5 #12：用户没要求修改，模型自作主张的写操作一律不出卡（注册层已不给，这里再挡一次）
					result = failJ("用户这句话没有要求修改面板，不要提议修改；只回答问题。")
				} else {
					result = RunTool(tc, call.Function.Name, call.Function.Arguments)
				}
				okv, _ := result["ok"].(bool)
				trace = append(trace, TraceEntry{Name: call.Function.Name, Args: runeSlice(call.Function.Arguments, 500), OK: okv, Ms: time.Since(t0).Milliseconds()})
				messages = append(messages, ChatMsg{Role: "tool", ToolCallID: call.ID, Name: call.Function.Name, Content: runeSlice(toJSON(result), ToolResultRunes)})
			}
		}
	}()

	// v3.6（提速）：收尾轮模型只调了 propose_changes、没写一个字 → 服务端按卡片内容补一句
	if !direct && tc.Proposal != nil && strings.TrimSpace(strings.TrimPrefix(reply, multiPrefix)) == "" {
		var lines []string
		for _, c := range tc.Proposal.Changes {
			lines = append(lines, "- "+DescribeChange(c))
		}
		add := "确认卡在下面，可以逐条取消，点确认才会执行：\n\n" + strings.Join(lines, "\n")
		reply += add
		emit("delta", J{"text": add})
	}

	// 幻觉确认卡（QA r2 #4）：回答说“确认卡已展示”，这一轮却没有生成提议。剩余时间够就只给 propose_changes 再要一次；
	// 还是没有就删掉那句话并更正，绝不让用户以为有卡。
	// 让用户“回一句确认删除”/“没法弹出确认卡”同样按幻觉确认卡处理：写操作只能走确认卡（QA r4 D-9a）
	stopped := ctx.Err() != nil && !direct
	textConfirm := !direct && AsksTextConfirm(reply)
	if !stopped && tc.Proposal == nil && (ClaimsCard(reply) || textConfirm) {
		if !guest && writeIntent && allowed["propose_changes"] && !tc.TaintBlocked && bctx.Err() == nil && hardStop-time.Since(started) >= RetryMinLeft {
			used = append(used, "model:card-retry")
			emit("progress", J{"text": toolLabel("propose_changes"), "tool": "propose_changes"})
			fixMsgs := append(append([]ChatMsg{}, messages...),
				ChatMsg{Role: "assistant", Content: reply},
				ChatMsg{Role: "user", Content: "（系统：这一轮没有调用 propose_changes，用户看不到任何确认卡；也绝不能让用户用文字回复“确认”来执行，文字确认不会生效。如果确实要修改面板，现在调用 propose_changes（目标分组同时写 group_id 和 group_name）；否则不要调用任何工具。）"})
			res, err := Chat(bctx, in.Chat, ChatRequest{Messages: fixMsgs, Tools: onlyTool(tools, "propose_changes"), Timeout: callTimeout(), IdleTimeout: ModelIdleTimeout}, nil)
			if err == nil {
				calls := res.ToolCalls
				if len(calls) == 0 && markerIndex(res.Content) >= 0 {
					calls, _ = ParseTextToolCalls(res.Content, map[string]bool{"propose_changes": true})
				}
				for _, call := range calls {
					if call.Function.Name != "propose_changes" {
						continue
					}
					t0 := time.Now()
					result := RunTool(tc, call.Function.Name, call.Function.Arguments)
					okv, _ := result["ok"].(bool)
					trace = append(trace, TraceEntry{Name: "card-retry:propose_changes", Args: runeSlice(call.Function.Arguments, 500), OK: okv, Ms: time.Since(t0).Milliseconds()})
					break
				}
			}
		}
		if tc.Proposal == nil {
			fix := "（注意：这次没有生成确认卡，面板没有任何改动。请再说一次要怎么改，我重新出卡。）"
			if guest {
				fix = "（访客不能修改面板，没有生成确认卡。）"
			} else if tc.TaintBlocked {
				fix = ""
			} else if !writeIntent && !textConfirm {
				// 2026-12-20：用户这句没要改面板（例如死链报告后的追问），回答里只是出现了“卡片如下”一类字样：
				// 只删那句，不拼“请再说一次要怎么改”这种和问题无关的提示
				fix = ""
			}
			reply = StripTextConfirm(StripCardClaims(reply))
			if fix != "" {
				reply = strings.TrimSpace(reply + "\n\n" + fix)
				emit("delta", J{"text": "\n\n" + fix})
			}
		}
	}
	if !direct {
		// 模型编 id / 重复列站刷屏护栏（2026-12-19 实测，合并时恢复）
		reply = CapIDListLines(reply, tc.Data)
		// 2026-12-21 实测：回答露出内部编号「（#129）」「（#7）」
		reply = StripInternalIDs(reply)
		// 模型回答里重复的链接行只留一行（QA r3 #5）
		reply = DedupeLinkLines(reply)
		// 2026-12-20：没检测却说“均能正常访问 / 浏览器打开没问题”的句子删掉（模型没有浏览器，也没测那些站）
		if r2, n := StripUntestedClaims(reply); n > 0 {
			reply = r2
			trace = append(trace, TraceEntry{Name: "guard:untested_claim", Args: fmt.Sprint(n), OK: true})
		}
		// 2026-12-20：“已删除/已添加/已补好”类完成说法——模型从不执行写操作，写操作只能经确认卡（假成功 #9）
		if writeIntent || tc.Proposal != nil {
			if r2, n := StripDoneClaims(reply); n > 0 {
				note := "（面板没有改动：要改的话我出确认卡，你点确认后才会执行。）"
				if tc.Proposal != nil {
					note = "（还没执行：确认卡在下面，点确认后才会改。）"
				}
				reply = strings.TrimSpace(r2 + "\n\n" + note)
				trace = append(trace, TraceEntry{Name: "guard:done_claim", Args: fmt.Sprint(n), OK: true})
			}
		}
		if tc.LinkReport != nil && metaTopic == "" {
			metaTopic = TopicLinkCheck
		}
		// 模型调了 check_links 却没把名单写全：服务端补上完整名单（QA r3 #1）。
		// 2026-12-20：只在本轮就是检测请求、或上一轮不是死链报告时补；追问轮再贴一遍整份报告就是“复读”
		if lr := tc.LinkReport; lr != nil && lr.Lists != "" && (conv.LastTopic != TopicLinkCheck || IsLinkCheckIntent(intentText)) && len(lr.MissingNames(reply, LinkListCap)) > 0 {
			add := "完整检测结果：" + lr.Summary + "\n\n" + lr.Lists
			reply = strings.TrimSpace(reply + "\n\n" + add)
			emit("delta", J{"text": "\n\n" + add})
		}
	}
	// 被污染的一轮拒绝了写操作：明确告诉用户（QA r2 #2）
	if tc.TaintBlocked {
		note := "（为安全起见：这一轮读取过外部网页或搜索结果，删除、移动、修改不会在同一轮生成确认卡。请单独再发一条消息说要改什么，我再出卡。）"
		reply = strings.TrimSpace(reply + "\n\n" + note)
		emit("delta", J{"text": "\n\n" + note})
	}
	if stopped {
		// v3.4：停止时保留已生成的部分（不当成超时），并记一笔
		errMsg = ""
		truncated = false
	}
	if truncated && errMsg == "" {
		errMsg = "模型响应超时，回答没写完，可以说“继续”"
	}
	// v3.4：模型一个字都没给（超时/太忙/出错）→ 确定性兜底，不再只回“这次没答完”
	if !stopped && !direct && strings.TrimSpace(reply) == "" && errMsg != "" {
		reply = DeterministicFallback(tc, workText, errMsg)
		trace = append(trace, TraceEntry{Name: "fallback", OK: true})
		emit("delta", J{"text": reply})
		errMsg = ""
		usedFallback = true
	}
	// 多意图：服务端答完的部分已经发出，模型那部分没给任何内容 → 对剩下的部分也给确定性兜底
	if !stopped && !direct && multiPrefix != "" && strings.TrimSpace(strings.TrimPrefix(reply, multiPrefix)) == "" && errMsg != "" {
		fb := DeterministicFallback(tc, multiRest, errMsg)
		reply = multiPrefix + fb
		trace = append(trace, TraceEntry{Name: "fallback:multi", OK: true})
		emit("delta", J{"text": fb})
		errMsg = ""
		usedFallback = true
	}
	// v3.5 #15：没答完（超时截断 / 兜底 / 出错）→ 记下这一轮的问题，「继续」按它重跑
	pending := ""
	if !stopped && !direct && (truncated || usedFallback || errMsg != "") {
		pending = intentText
		if multiRest != "" {
			pending = multiRest
		}
	}

	reply = TidyReply(reNoteMark.ReplaceAllString(reply, ""))
	if stopped {
		reply = strings.TrimSpace(reply + "\n\n（已停止）")
	}
	if reply == "" {
		if errMsg != "" {
			reply = "这次没答完：" + errMsg
		} else {
			reply = "这次没整理出答案，换个说法试试？"
		}
	} else if errMsg != "" {
		reply += "\n\n（后半段没完成：" + errMsg + "）"
	}
	sites := PickSites(reply, tc.Seen, tc.SeenOrder)
	proposal := publicProposal(tc.Proposal)
	if len(sites) > 0 {
		emit("sites", J{"sites": sites})
	}
	if proposal != nil {
		emit("proposal", proposal)
	}
	meta := TurnMeta{}
	for _, st := range sites {
		meta.Sites = append(meta.Sites, MetaSite{ID: st.ID, Title: st.Title})
	}
	if tc.Proposal != nil {
		meta.ProposalID = tc.Proposal.ID
	}
	meta.Listed = ComputeListed(reply, data, tc.Seen, tc.SeenOrder)
	if fl := CountForeignLinks(reply, data); fl >= 1 && fl > len(meta.Listed) {
		meta.ForeignList = true
	}
	meta.Stopped = stopped
	meta.Intent = runeSlice(intentText, 300)
	meta.Topic = metaTopic
	meta.Pending = runeSlice(pending, 300)
	meta.PendingDup, meta.PendingAdd = pendDup, pendAdd
	_ = SaveTurn(db, sessionID, userText, reply, meta)
	usedTrace := append(trace, TraceEntry{Name: "_models", Args: strings.Join(used, ","), OK: errMsg == ""})
	WriteTrace(db, actor, in.Who.UserID, sessionID, userText, usedTrace, reply, time.Since(started).Milliseconds(), errMsg)
	out := &TurnResult{SessionID: sessionID, Reply: reply, Sites: sites, Hits: sites, Proposal: proposal, LinkReport: tc.LinkReport}
	if in.Debug && !guest {
		if trace == nil {
			trace = []TraceEntry{}
		}
		if used == nil {
			used = []string{}
		}
		out.Debug = &TurnDebug{Tools: trace, Models: used, Error: errMsg}
	}
	return out, nil
}

// ---------------- 确认卡 ----------------

type ClaimResult struct {
	Changes  []PublicChange `json:"changes"`
	Rejected []Rejected     `json:"rejected"`
	// 服务端已执行的条目（claim 带 execute:true 时，QA r4 D-5a）；前端只执行不在这里的条目（新建分组、批量补描述）
	Executed []ExecItem `json:"executed,omitempty"`
	// 服务端执行后卡片的状态（done/partial/failed；还有前端条目时为 executing）
	Status string `json:"status,omitempty"`
}

// Claim 确认前复核：数据可能在出卡后变了（站被删、分组改了），只放行仍然有效的条目。访客一律拒绝。
func (s *Service) Claim(who Identity, id string, indexes []int, hasIndexes bool) (*ClaimResult, error) {
	return s.ClaimExec(who, id, indexes, hasIndexes, false)
}

// ClaimExec execute=true：添加/删除/移动/修改由服务端在一个事务里执行（QA r4 D-5a），前端只负责其余条目。
func (s *Service) ClaimExec(who Identity, id string, indexes []int, hasIndexes bool, execute bool) (*ClaimResult, error) {
	if who.Guest {
		return nil, ErrUserFacing{"访客不能修改面板"}
	}
	p := GetProposal(s.DB, id, who.UserID)
	if p == nil {
		return nil, ErrUserFacing{"确认卡不存在"}
	}
	// executing = 上次 claim 后前端没回报结果（执行失败、刷新、断网）。先按数据库核对：全部已生效就由服务端记 done（QA r3 #4）。
	// 超过 ReclaimAfterMs 仍有没生效的，允许再次确认：下面会用最新数据重新校验，已生效的条目会被拒
	// （已存在/已在该组/没有实际改动/站已删），不会重复写入。（QA #2、#6）
	p = ReconcileProposal(s.DB, p, who.UserID)
	if p.Status != "pending" && !ProposalRetryable(p) {
		return nil, ErrUserFacing{ErrClaimLost{Status: p.Status}.Error()}
	}
	pick := map[int]bool{}
	for _, i := range indexes {
		pick[i] = true
	}
	type ch struct {
		c Change
		i int
	}
	var chosen []ch
	for i, c := range p.Changes {
		if !hasIndexes || pick[i] {
			chosen = append(chosen, ch{c, i})
		}
	}
	if len(chosen) == 0 {
		return nil, ErrUserFacing{"没有选中任何条目"}
	}
	data, err := LoadPanel(s.DB, who.UserID, false)
	if err != nil {
		return nil, ErrUserFacing{"读取面板数据失败"}
	}
	// 原子抢占（QA r2 #8）：两个标签页同时点确认，只有一个能拿到 executing，另一个得到明确提示
	if err := ClaimProposal(s.DB, p.ID, who.UserID, ReclaimAfterMs); err != nil {
		var lost ErrClaimLost
		if errors.As(err, &lost) {
			return nil, ErrUserFacing{lost.Error()}
		}
		return nil, ErrUserFacing{"确认失败，请稍后再试"}
	}
	raw := make([]any, len(chosen))
	for k, x := range chosen {
		raw[k] = changeToMap(x.c)
	}
	accepted, rejected := ValidateChanges(raw, ValidateCtx{Data: data})
	rejIdx := map[int]bool{}
	for _, r := range rejected {
		rejIdx[r.Index] = true
	}
	var okIdx []int
	for k, x := range chosen {
		if !rejIdx[k] {
			okIdx = append(okIdx, x.i)
		}
	}
	out := &ClaimResult{Changes: make([]PublicChange, len(accepted)), Rejected: make([]Rejected, len(rejected))}
	for k, c := range accepted {
		text := DescribeChange(c)
		out.Changes[k] = PublicChange{Index: okIdx[k], Change: completeEdit(c, data), Text: text}
	}
	for k, r := range rejected {
		idx := -1
		reason := r.Reason
		if r.Index >= 0 && r.Index < len(chosen) {
			idx = chosen[r.Index].i
			// 重新确认时站已经删掉了（上次其实执行成功、只是结果没回报到）：说清楚，别只说“找不到”（QA r3 #4）
			if c := chosen[r.Index].c; c.Op == "delete" && isSoftDeleted(s.DB, who.UserID, c.ItemID) {
				reason = fmt.Sprintf("《%s》已经删除过了（在回收站里，30 天内可恢复），不会重复执行", deref(c.Title))
			}
		}
		out.Rejected[k] = Rejected{Index: idx, Reason: reason}
	}
	if execute && len(accepted) > 0 {
		var rejRes []ResultItem
		for _, r := range out.Rejected {
			rejRes = append(rejRes, ResultItem{Index: r.Index, OK: false, Error: runeSlice(r.Reason, 120), Server: true})
		}
		executed, err := ExecuteChanges(s.DB, who.UserID, out.Changes)
		if err != nil {
			msg := "执行失败，面板没有任何变化"
			if errors.Is(err, ErrForeignChange) {
				msg = ErrForeignChange.Error()
			}
			res := append([]ResultItem{}, rejRes...)
			for _, pc := range out.Changes {
				res = append(res, ResultItem{Index: pc.Index, OK: false, Error: msg, Server: true})
			}
			_, _ = SetProposalStatusGuarded(s.DB, p.ID, who.UserID, "failed", res, "executing")
			return nil, ErrUserFacing{msg}
		}
		// 执行后逐条回读数据库核对（2026-12-20 统一机制）：每一种操作都按它该有的结果核对，
		// 核对不了（读库失败、不认识的操作）也算 ✗——只有确实生效才 ✓。
		{
			after, _ := LoadPanel(s.DB, who.UserID, false)
			ignored := IgnoredLinkIDs(s.DB, who.UserID)
			byIdx := map[int]Change{}
			for _, pc := range out.Changes {
				byIdx[pc.Index] = pc.Change
			}
			for i := range executed {
				if !executed[i].OK {
					continue
				}
				if why := VerifyExec(after, ignored, byIdx[executed[i].Index], executed[i]); why != "" {
					executed[i].OK = false
					executed[i].Error = why
				}
			}
		}
		// 每条选中的服务端条目都必须有结果；缺的记为失败（绝不把没执行的算成功）
		{
			have := map[int]bool{}
			for _, x := range executed {
				have[x.Index] = true
			}
			for _, pc := range out.Changes {
				if !FrontExecOps[pc.Op] && !have[pc.Index] {
					executed = append(executed, ExecItem{Index: pc.Index, Op: pc.Op, OK: false, Error: "服务端没有执行这一条"})
				}
			}
		}
		out.Executed = executed
		// v3.5 #5：新站的标题（域名占位）/描述由服务端后台补抓，确认本身只写库、立即返回
		if jobs := backfillJobs(executed, out.Changes); len(jobs) > 0 {
			db, uid := s.DB, who.UserID
			AsyncBackfill(func() { RunBackfill(db, uid, jobs) })
		}
		res := append([]ResultItem{}, rejRes...)
		for _, x := range executed {
			res = append(res, ResultItem{Index: x.Index, OK: x.OK, Error: x.Error, ItemID: x.ItemID, GroupID: x.GroupID, Server: true})
		}
		frontLeft := len(executed) < len(out.Changes)
		if frontLeft {
			// 还有新建分组 / 批量补描述要前端做：先记下服务端这部分结果，状态保持执行中，等 /result 收尾
			b, _ := json.Marshal(res)
			s.DB.Model(&models.AiProposal{}).Where("id = ? AND user_id = ?", p.ID, who.UserID).Update("results", string(b))
			out.Status = "executing"
		} else {
			out.Status = statusOf(res)
			_, _ = SetProposalStatusGuarded(s.DB, p.ID, who.UserID, out.Status, res, "executing")
		}
		return out, nil
	}
	// 重新确认后一条可执行的都没有：说明能生效的都生效了，服务端直接收尾，卡不会停在“执行中”
	if len(accepted) == 0 {
		final := ReconcileProposal(s.DB, GetProposal(s.DB, p.ID, who.UserID), who.UserID)
		if final != nil && final.Status == "executing" {
			res := make([]ResultItem, len(out.Rejected))
			for k, r := range out.Rejected {
				res[k] = ResultItem{Index: r.Index, OK: false, Error: runeSlice(r.Reason, 120)}
			}
			_, _ = SetProposalStatusGuarded(s.DB, p.ID, who.UserID, "failed", res, "executing")
		}
	}
	return out, nil
}

type ResultItem struct {
	Index  int    `json:"index"`
	OK     bool   `json:"ok"`
	Error  string `json:"error,omitempty"`
	Undone bool   `json:"undone"`
	ItemID int    `json:"itemId,omitempty"` // 服务端执行时新建 / 操作的站 id（撤销用）
	// GroupID 新建分组的 id（撤销用）
	GroupID int `json:"groupId,omitempty"`
	// Server 服务端执行并回读核对过的条目；前端回报不能覆盖
	Server bool `json:"server,omitempty"`
	// UndoError 撤销没成功的原因（撤销接口逐条回读核对）
	UndoError string `json:"undoError,omitempty"`
}

// Result 前端执行完回报结果（含撤销），模型下一轮从〔备注〕里知道发生了什么。
// 删除成功且未撤销的条目记进回收站（站本身已被 itemIcon/deletes 软删），30 天内可从 smart/trash 恢复。
func (s *Service) Result(who Identity, id string, cancelled bool, results []ResultItem) error {
	if who.Guest {
		return ErrUserFacing{"访客不能修改面板"}
	}
	p := GetProposal(s.DB, id, who.UserID)
	if p == nil {
		return ErrUserFacing{"确认卡不存在"}
	}
	if cancelled {
		// 取消只能从“待确认/执行中”变过去；已经执行完的卡不会被迟到的取消改掉（QA r3 #4）
		_, err := SetProposalStatusGuarded(s.DB, p.ID, who.UserID, "cancelled", nil, "pending", "executing")
		return err
	}
	if p.Status == "cancelled" {
		return nil // 已取消的卡不再接受执行结果
	}
	if len(results) == 0 {
		// 空回报：以数据库为准收尾（全部生效 → done；否则保持执行中，20 秒后可重新确认）
		ReconcileProposal(s.DB, p, who.UserID)
		return nil
	}
	if len(results) > 40 {
		results = results[:40]
	}
	data, _ := LoadPanel(s.DB, who.UserID, false)
	if data == nil {
		return ErrUserFacing{"读取面板数据失败，结果没有记录，请稍后再试"}
	}
	okN := 0
	for i := range results {
		results[i].Error = runeSlice(results[i].Error, 120)
		r := results[i]
		if r.Index < 0 || r.Index >= len(p.Changes) {
			results[i].OK = false
			results[i].Error = "卡片里没有这一条"
		} else {
			c := p.Changes[r.Index]
			// 以数据库为准（2026-12-20 统一）：前端报“成功”的任何一条，都按数据库核对；没生效、或服务端核对不了，都记 ✗。
			// 原来只核对删除/移动——补图标、批量补描述、新建分组前端报什么就记什么（假成功 #7）。
			if r.OK {
				switch changeApplied(s.DB, who.UserID, data, c) {
				case appliedYes:
				case appliedNo:
					results[i].OK = false
					results[i].Error = "服务端核对：改动没有生效"
					if c.Op == "batch_fill" {
						results[i].Error = fmt.Sprintf("服务端核对：还有 %d 个站没有描述", len(data.ComputeHealth().NoDescription))
					}
				default:
					results[i].OK = false
					results[i].Error = "服务端核对不了这一条，按未生效处理"
				}
			}
			// 撤销只认服务端撤销接口核对过的记录，前端自称“已撤销”不算
			results[i].Undone = false
			r.Undone = false
			if c.Op == "delete" {
				ti := TrashItem{ID: c.ItemID, Title: deref(c.Title)}
				if c.Snapshot != nil {
					ti.URL = c.Snapshot.URL
				}
				if results[i].OK && !r.Undone && isSoftDeleted(s.DB, who.UserID, c.ItemID) {
					// 只在站确实已软删时记（防止伪造回报把未删的站塞进回收站）
					_ = RecordTrash(s.DB, who.UserID, ti, "AI 删除")
				} else if r.Undone {
					removeTrashIfAlive(s.DB, who.UserID, c.ItemID)
				}
			}
		}
		if results[i].OK {
			okN++
		}
	}
	// 服务端已执行过的条目（claim execute）和前端回报合并：前端只补新建分组/批量补描述，或标记撤销
	if prev := storedResults(s.DB, p.ID, who.UserID); len(prev) > 0 {
		results = mergeResults(prev, results)
	}
	_ = okN
	status := statusOf(results)
	// 回报可以更新执行中/已完成的卡（例如事后撤销），但永远不会把卡改回 pending，也不覆盖已取消
	_, err := SetProposalStatusGuarded(s.DB, p.ID, who.UserID, status, results, "pending", "executing", "done", "partial", "failed")
	return err
}

// ---------------- brief / session ----------------

type BriefResult struct {
	Total         int    `json:"total"`
	Bookmarks     int    `json:"bookmarks"`
	Duplicates    int    `json:"duplicates"`
	NoDescription int    `json:"noDescription"`
	NoIcon        int    `json:"noIcon"`
	Role          int    `json:"role"`
	Username      string `json:"username"`
	Groups        int    `json:"groups"`
	PrivateGroups int    `json:"privateGroups"`
	Guest         bool   `json:"guest"`
}

// Brief 口径：只算网站导航；体检数字只给主人。
func (s *Service) Brief(who Identity) (*BriefResult, error) {
	data, err := LoadPanel(s.DB, who.UserID, who.Guest)
	if err != nil {
		return nil, err
	}
	ns := data.NavStats()
	out := &BriefResult{Total: ns.Sites, Bookmarks: ns.Bookmarks, Groups: ns.Groups, Role: who.Role, Guest: who.Guest}
	if out.Role == 0 {
		out.Role = 2
	}
	for _, g := range data.Groups {
		if g.IsPrivate {
			out.PrivateGroups++
		}
	}
	if !who.Guest {
		h := data.ComputeHealth()
		out.Duplicates, out.NoDescription, out.NoIcon = len(h.DuplicateGroups), len(h.NoDescription), len(h.NoIcon)
		out.Username = who.Username
	}
	return out, nil
}

// completeEdit edit 只带改动字段；执行时前端要提交整条站点记录（标题、网址、描述、分组、图标），
// 缺字段会被原有 itemIcon/edit 拒掉或清空（QA #2：改名确认后一直 loading、不生效）。
// 这里用当前数据把没改的字段补齐，并带上原分组 id，前端可以直接整条提交。
func completeEdit(c Change, d *PanelData) Change {
	if c.Op != "edit" || d == nil {
		return c
	}
	it, ok := d.ItemByID[c.ItemID]
	if !ok {
		return c
	}
	if c.Title == nil {
		c.Title = strp(it.Title)
	}
	if c.URL == nil {
		c.URL = strp(it.URL)
	}
	if c.Description == nil {
		c.Description = strp(it.Description)
	}
	if c.GroupID == 0 {
		c.GroupID = it.GID
		c.GroupName = d.GroupNames[it.GID]
	}
	return c
}

// ---------------- QA r2 辅助 ----------------

var (
	reCardClaim = regexp.MustCompile(`(确认卡|卡片)[^。！\n]{0,12}(已|展示|生成|下方|下面|如下|准备好|出好)|(已|已经)[^。！\n]{0,10}(生成|展示|准备|创建|发出|出)[^。！\n]{0,6}(确认卡|卡片)|点(击)?[^。！\n]{0,6}「?确认」?[^。！\n]{0,6}(即可|就会|后执行|后就)`)
	reCardNeg   = regexp.MustCompile(`(没有|没|未|不能|无法|失败|不会|被拒)`)
	reSentence  = regexp.MustCompile(`[^。！？!?\n]*[。！？!?]?`)
)

func claimSentence(sn string) bool {
	return reCardClaim.MatchString(sn) && !reCardNeg.MatchString(sn)
}

// ClaimsCard 回答里有没有“确认卡已展示 / 点确认即可”这类说法（且不是在说没出卡）
func ClaimsCard(reply string) bool {
	for _, sn := range reSentence.FindAllString(reply, -1) {
		if claimSentence(sn) {
			return true
		}
	}
	return false
}

// StripCardClaims 去掉声称有确认卡的句子
func StripCardClaims(reply string) string {
	var b strings.Builder
	for _, line := range strings.Split(reply, "\n") {
		kept := ""
		for _, sn := range reSentence.FindAllString(line, -1) {
			if !claimSentence(sn) {
				kept += sn
			}
		}
		if strings.TrimSpace(kept) == "" && strings.TrimSpace(line) != "" {
			continue
		}
		b.WriteString(kept)
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String())
}

func onlyTool(all []ToolDef, name string) []ToolDef {
	for _, t := range all {
		if t.Function.Name == name {
			return []ToolDef{t}
		}
	}
	return nil
}

// compactForRetry 重试时的精简上下文：系统提示 + 本轮之前最近 2 条历史 + 本轮全部（工具结果截到 2500 字）
func compactForRetry(msgs []ChatMsg, turnStart int) []ChatMsg {
	if turnStart <= 0 || turnStart > len(msgs) {
		return msgs
	}
	out := []ChatMsg{msgs[0]}
	from := turnStart - 2
	if from < 1 {
		from = 1
	}
	for _, m := range msgs[from:turnStart] {
		m.Content = runeSlice(m.Content, 600)
		out = append(out, m)
	}
	for _, m := range msgs[turnStart:] {
		if m.Role == "tool" {
			m.Content = runeSlice(m.Content, 2500)
		}
		out = append(out, m)
	}
	return out
}
