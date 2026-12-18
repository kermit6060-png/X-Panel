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
			pos = strings.Index(lower, strings.ToLower(s.Title))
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

var (
	reBadLink  = regexp.MustCompile(`\[([^\]\n]{1,200})\]\s*[(（]\s*(https?://[^\s)）]+)\s*[)）]`)
	reHRule    = regexp.MustCompile(`(?m)^[ \t]*(?:-{3,}|\*{3,}|_{3,})[ \t]*$`)
	reManyNL   = regexp.MustCompile(`\n{3,}`)
	reNoteMark = regexp.MustCompile(`(?s)〔备注[:：].*?〕`)
)

// TidyReply 收尾清洗：修模型写坏的链接（括号里有空格、全角括号）、去掉分隔线和落单的 **
func TidyReply(md string) string {
	s := reBadLink.ReplaceAllString(md, "[$1]($2)")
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
	// v3.4 指代：「第一个」「它」「这些」按上一轮列出的站由服务端解析；workText 给服务端直出逻辑用，原话照常存库
	// v3.4.1 纠正：「不对，我说的是 B」「算了，删除 A」——去掉纠正开头，后半句当新请求；只给了站名时沿用上一张卡的操作
	intentText := userText
	supersedeID := ""
	if rest, ok := SplitCorrection(userText); ok {
		intentText = rest
		if cmd, oldID := RetargetLastProposal(db, sessionID, in.Who.UserID, data, rest); cmd != "" && !guest {
			intentText, supersedeID = cmd, oldID
		}
	}
	listed, recent, foreignList := LastListedFull(db, sessionID)
	workText, refs, refAmb := ResolveRefsCtx(intentText, listed, recent)
	tools := ToolDefs(guest)
	allowed := map[string]bool{}
	for _, t := range tools {
		allowed[t.Function.Name] = true
	}
	tc := &ToolCtx{Ctx: ctx, DB: db, UserID: in.Who.UserID, Guest: guest, SessionID: sessionID, Data: data,
		Search: NewSiteSearch(ctx, db, in.Who.UserID, in.Base, data), Seen: map[int]SiteRef{}, Allowed: allowed, UserText: workText,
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
		pgs[i] = PromptGroup{Title: g.Title, Count: data.CountInGroup(g.ID), Webpage: g.GroupType == "webpage"}
	}
	messages := []ChatMsg{{Role: "system", Content: BuildSystemPrompt(PromptInput{Guest: guest, Today: todayCN(), Prefs: prefs,
		Total: ns.Sites, GroupCount: ns.Groups, Bookmarks: ns.Bookmarks, Groups: pgs})}}
	messages = append(messages, history...)
	modelUser := userText
	if hint := RefHint(refs, refAmb, listed); hint != "" {
		modelUser += "\n" + hint
	} else if foreignList {
		if hint := ForeignRefHint(intentText); hint != "" {
			modelUser += "\n" + hint
		}
	}
	if notes := LongAskPrefetch(tc, intentText); len(notes) > 0 {
		modelUser += "\n（系统：" + strings.Join(notes, "；") + "）"
	}
	messages = append(messages, ChatMsg{Role: "user", Content: modelUser})
	turnStart := len(messages) - 1 // 本轮用户消息的位置（重试时精简上下文用）
	emit("session", J{"sessionId": sessionID})

	var trace []TraceEntry
	reply := ""
	errMsg := ""
	direct := false
	var used []string

	// 「第一个是做什么的」：指代解析成单个站、站有描述 → 直接回答（v3.4）
	if r, ok := AnswerWhatIs(workText, refs, data); ok {
		reply = r
		trace = append(trace, TraceEntry{Name: "pre:what_is", OK: true})
		direct = true
		emit("delta", J{"text": reply})
	}

	// 「帮我整理」「都弄」：服务端算好候选改动直接出确认卡，0 次模型调用（QA r2 #1：原来 2/2 超时、从不出卡）
	if !direct && (IsOrganizeIntent(intentText) || IsDoAllIntent(intentText)) {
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
	// 「删除 X」「把 X 移到 Y」：站名、分组名唯一对上时服务端直接出卡，0 次模型调用（QA r4 D-9a）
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
	// 「我的面板有几个站」：统一口径直出，只列真实存在的分组（QA r4 D3）
	if !direct && IsCountOnly(intentText) {
		reply = RenderCount(data, guest)
		trace = append(trace, TraceEntry{Name: "pre:count", OK: true})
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
			direct = true
			emit("delta", J{"text": reply})
		}
	}

	if !direct && IsStopOrCorrection(intentText) {
		reply = "好，先停在这里。面板没有改动，你想好了再告诉我下一步。"
		direct = true
		emit("delta", J{"text": reply})
	}
	if !direct && IsShortAffirm(intentText) {
		reply = "好。提醒一句：要改面板得点确认卡上的确认，我才执行；你也可以直接说下一步，比如「帮我整理」或「健康报告」。"
		direct = true
		emit("delta", J{"text": reply})
	}
	if !direct && !guest && IsHealthIntent(intentText) {
		h := data.ComputeHealth()
		reply = fmt.Sprintf("健康报告：共 %d 个站、%d 个分组。缺描述 %d 个，缺图标 %d 个，重复网址 %d 组。", h.NavTotal, data.NavStats().Groups, len(h.NoDescription), len(h.NoIcon), len(h.DuplicateGroups))
		direct = true
		emit("delta", J{"text": reply})
	}

	// 意图预取：列举类、新闻类问题服务端先查，省掉模型“决定调工具”那一轮
	if intent := DetectIntent(intentText); intent != nil && !direct {
		name := "web_search"
		args := J{"query": intent.Query, "news": true}
		if intent.Kind == "list" {
			name = "list_by_topic"
			args = J{"topic": intent.Topic}
		}
		if allowed[name] {
			emit("progress", J{"text": toolLabel(name), "tool": name})
			t0 := time.Now()
			argStr := toJSON(args)
			result := RunTool(tc, name, argStr)
			okv, _ := result["ok"].(bool)
			trace = append(trace, TraceEntry{Name: "pre:" + name, Args: argStr, OK: okv, Ms: time.Since(t0).Milliseconds()})
			wantsAll := reWantsAll.MatchString(intentText)
			simple := IsSimpleList(intentText)
			sites, _ := result["sites"].([]TopicRow)
			maybe, _ := result["maybe"].([]TopicRow)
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
				rows, _ := result["untrusted"].([]NewsRow)
				if !okv || len(rows) == 0 {
					q := NewsQuery(intentText)
					if q == "" {
						q = "要闻"
					}
					if af, _ := result["allFailed"].(bool); af {
						srcs, _ := result["sources"].([]SourceStat)
						reply = NewsUnreachableMsg(srcs, guest)
					} else if errStr := str(result["error"]); strings.Contains(errStr, "搜过") {
						reply = "这一轮已经查过两次了，稍后再问一次。"
					} else {
						reply = fmt.Sprintf("最近 3 天没找到和「%s」相关的新闻（新闻源是通的）。可以问“今天有什么新闻”看看要闻。", q)
					}
				} else {
					reply = RenderNews(intentText, rows)
				}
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
	callModel := func(req ChatRequest) (*ChatResult, error) {
		req.Timeout = callTimeout()
		req.IdleTimeout = ModelIdleTimeout
		g := NewStreamGuard(onDelta)
		res, err := Chat(ctx, in.Chat, req, g.Write)
		g.Flush()
		if te, isTO := IsTimeout(err); isTO {
			if te.Partial != nil {
				part := te.Partial.Content
				if k := markerIndex(part); k >= 0 {
					part = part[:k]
				}
				if strings.TrimSpace(part) != "" {
					truncated = true
					return &ChatResult{Content: part, FinishReason: "timeout"}, nil
				}
			}
			if !retried && ctx.Err() == nil && hardStop-time.Since(started) >= RetryMinLeft {
				retried = true
				used = append(used, "model:retry")
				emit("progress", J{"text": "模型有点慢，精简后再试一次"})
				req.Messages = compactForRetry(req.Messages, turnStart)
				req.Timeout = callTimeout()
				g = NewStreamGuard(onDelta)
				res, err = Chat(ctx, in.Chat, req, g.Write)
				g.Flush()
				if te2, ok := IsTimeout(err); ok && te2.Partial != nil && strings.TrimSpace(te2.Partial.Content) != "" && markerIndex(te2.Partial.Content) < 0 {
					truncated = true
					return &ChatResult{Content: te2.Partial.Content, FinishReason: "timeout"}, nil
				}
			}
		}
		// v3.4：模型服务 429 / 5xx（Workers AI “太忙”）→ 短暂等待后重试一次
		if err != nil && IsBusyErr(err) && !busyRetried && ctx.Err() == nil && hardStop-time.Since(started) >= RetryBusyMinLeft {
			busyRetried = true
			used = append(used, "model:busy-retry")
			emit("progress", J{"text": "模型服务有点忙，稍等重试一次"})
			if sleepCtx(ctx, RetryBackoff) {
				req.Timeout = callTimeout()
				g = NewStreamGuard(onDelta)
				res, err = Chat(ctx, in.Chat, req, g.Write)
				g.Flush()
				if te, isTO := IsTimeout(err); isTO && te.Partial != nil && strings.TrimSpace(te.Partial.Content) != "" && markerIndex(te.Partial.Content) < 0 {
					truncated = true
					return &ChatResult{Content: te.Partial.Content, FinishReason: "timeout"}, nil
				}
			}
		}
		if err != nil {
			return nil, err
		}
		if len(res.ToolCalls) == 0 && markerIndex(res.Content) >= 0 {
			calls, rest := ParseTextToolCalls(res.Content, allowed)
			if len(req.Tools) == 0 {
				calls = nil // 收尾轮不给工具，解析出来也不执行
			}
			res.Content = rest
			res.ToolCalls = calls
		}
		return res, nil
	}
	func() {
		for step := 0; step < MaxSteps && !direct; step++ {
			if ctx.Err() != nil {
				return // 用户点了停止 / 连接断开：不再调模型和工具
			}
			if time.Since(started) > hardStop {
				errMsg = "这次处理太久了，先停在这里"
				return
			}
			overBudget := time.Since(started) > budget
			// 第二步起剩余时间不够“工具 + 再答一次”，这一步就直接收尾
			last := step == MaxSteps-1 || overBudget || (step > 0 && hardStop-time.Since(started) < FinalReserve)
			if last && step > 0 {
				messages = append(messages, ChatMsg{Role: "user", Content: "（系统：时间不多了，请用已经查到的信息直接回答用户，不要再调用工具。）"})
			}
			req := ChatRequest{Messages: messages}
			if !last {
				req.Tools = tools
			}
			used = append(used, "model")
			res, err := callModel(req)
			if err != nil {
				errMsg = FriendlyErr(err)
				return
			}
			if len(res.ToolCalls) == 0 {
				reply += res.Content
				if strings.TrimSpace(reply) == "" && !last && time.Since(started) < hardStop {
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
				emit("progress", J{"text": toolLabel(call.Function.Name), "tool": call.Function.Name})
				t0 := time.Now()
				result := RunTool(tc, call.Function.Name, call.Function.Arguments)
				okv, _ := result["ok"].(bool)
				trace = append(trace, TraceEntry{Name: call.Function.Name, Args: runeSlice(call.Function.Arguments, 500), OK: okv, Ms: time.Since(t0).Milliseconds()})
				messages = append(messages, ChatMsg{Role: "tool", ToolCallID: call.ID, Name: call.Function.Name, Content: runeSlice(toJSON(result), ToolResultRunes)})
			}
		}
	}()

	// 幻觉确认卡（QA r2 #4）：回答说“确认卡已展示”，这一轮却没有生成提议。剩余时间够就只给 propose_changes 再要一次；
	// 还是没有就删掉那句话并更正，绝不让用户以为有卡。
	// 让用户“回一句确认删除”/“没法弹出确认卡”同样按幻觉确认卡处理：写操作只能走确认卡（QA r4 D-9a）
	stopped := ctx.Err() != nil && !direct
	textConfirm := !direct && AsksTextConfirm(reply)
	if !stopped && tc.Proposal == nil && (ClaimsCard(reply) || textConfirm) {
		if !guest && allowed["propose_changes"] && !tc.TaintBlocked && ctx.Err() == nil && hardStop-time.Since(started) >= RetryMinLeft {
			used = append(used, "model:card-retry")
			emit("progress", J{"text": toolLabel("propose_changes"), "tool": "propose_changes"})
			fixMsgs := append(append([]ChatMsg{}, messages...),
				ChatMsg{Role: "assistant", Content: reply},
				ChatMsg{Role: "user", Content: "（系统：这一轮没有调用 propose_changes，用户看不到任何确认卡；也绝不能让用户用文字回复“确认”来执行，文字确认不会生效。如果确实要修改面板，现在调用 propose_changes（目标分组同时写 group_id 和 group_name）；否则不要调用任何工具。）"})
			res, err := Chat(ctx, in.Chat, ChatRequest{Messages: fixMsgs, Tools: onlyTool(tools, "propose_changes"), Timeout: callTimeout(), IdleTimeout: ModelIdleTimeout}, nil)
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
			}
			reply = StripTextConfirm(StripCardClaims(reply))
			if fix != "" {
				reply = strings.TrimSpace(reply + "\n\n" + fix)
				emit("delta", J{"text": "\n\n" + fix})
			}
		}
	}
	if !direct {
		// 模型回答里重复的链接行只留一行（QA r3 #5）
		reply = DedupeLinkLines(reply)
		// 模型调了 check_links 却没把名单写全：服务端补上完整名单（QA r3 #1）
		if lr := tc.LinkReport; lr != nil && lr.Lists != "" && len(lr.MissingNames(reply, LinkListCap)) > 0 {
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
			rejRes = append(rejRes, ResultItem{Index: r.Index, OK: false, Error: runeSlice(r.Reason, 120)})
		}
		executed, err := ExecuteChanges(s.DB, who.UserID, out.Changes)
		if err != nil {
			msg := "执行失败，面板没有任何变化"
			if errors.Is(err, ErrForeignChange) {
				msg = ErrForeignChange.Error()
			}
			res := append([]ResultItem{}, rejRes...)
			for _, pc := range out.Changes {
				res = append(res, ResultItem{Index: pc.Index, OK: false, Error: msg})
			}
			_, _ = SetProposalStatusGuarded(s.DB, p.ID, who.UserID, "failed", res, "executing")
			return nil, ErrUserFacing{msg}
		}
		// v3.4：执行后逐条按数据库核对（QA P0：批量删除卡显示全部 ✓，实际只生效 2/3）。
		// 报“成功”但库里没生效的一律改成失败并写明原因，卡片状态按核对后的结果算（done/partial/failed）。
		if after, err := LoadPanel(s.DB, who.UserID, false); err == nil {
			byIdx := map[int]Change{}
			for _, pc := range out.Changes {
				byIdx[pc.Index] = pc.Change
			}
			for i := range executed {
				if !executed[i].OK {
					continue
				}
				c := byIdx[executed[i].Index]
				if changeApplied(s.DB, who.UserID, after, c) == appliedNo {
					executed[i].OK = false
					executed[i].Error = "服务端核对：这一条没有生效"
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
				if ServerExecOps[pc.Op] && !have[pc.Index] {
					executed = append(executed, ExecItem{Index: pc.Index, Op: pc.Op, OK: false, Error: "服务端没有执行这一条"})
				}
			}
		}
		out.Executed = executed
		res := append([]ResultItem{}, rejRes...)
		for _, x := range executed {
			res = append(res, ResultItem{Index: x.Index, OK: x.OK, Error: x.Error, ItemID: x.ItemID})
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
	okN := 0
	for i := range results {
		results[i].Error = runeSlice(results[i].Error, 120)
		r := results[i]
		if r.Index >= 0 && r.Index < len(p.Changes) && data != nil {
			c := p.Changes[r.Index]
			// 以数据库为准（QA r3 #4）：报“成功”但删除/移动其实没生效、也没撤销 → 记为失败
			if r.OK && !r.Undone && (c.Op == "delete" || c.Op == "move") && changeApplied(s.DB, who.UserID, data, c) == appliedNo {
				results[i].OK = false
				results[i].Error = "服务端核对：改动没有生效"
			}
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
