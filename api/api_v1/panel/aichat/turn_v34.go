package aichat

// v3.4 编排辅助：时限、常见问题的确定性直出（不需要模型）、模型失败时的兜底回答、批量添加直出。

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// envDuration 读 "25s" / "25"（秒）/ "2500ms"；非法或越界用默认值
func envDuration(name string, def, min, max time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return def
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		f, err2 := strconv.ParseFloat(raw, 64)
		if err2 != nil {
			return def
		}
		d = time.Duration(f * float64(time.Second))
	}
	if d < min || d > max {
		return def
	}
	return d
}

var (
	// HardTurnBudget 一轮的硬上限（XPANEL_AI_TURN_BUDGET，默认 45 秒）：到点就用已有内容收尾
	HardTurnBudget = envDuration("XPANEL_AI_TURN_BUDGET", 45*time.Second, 10*time.Second, 120*time.Second)
	// SoftReserve 硬上限前留给“不带工具、直接回答”的时间：已用时间超过 hard-SoftReserve 就不再给工具
	SoftReserve = 15 * time.Second
	// EmbedTimeoutTurn 对话里单次向量请求的时限（XPANEL_AI_EMBED_TIMEOUT，默认 2.5 秒），超时降级为关键词
	EmbedTimeoutTurn = envDuration("XPANEL_AI_EMBED_TIMEOUT", 2500*time.Millisecond, 300*time.Millisecond, 30*time.Second)
	// RetryBackoff 模型 429/5xx 时重试前等待（只重试一次）
	RetryBackoff = 800 * time.Millisecond
	// RetryBusyMinLeft 剩余时间少于这个就不再为 429/5xx 重试
	RetryBusyMinLeft = 6 * time.Second
)

func init() {
	// 单次模型调用时限（XPANEL_AI_CALL_TIMEOUT，默认 25 秒）
	MaxCallTimeout = envDuration("XPANEL_AI_CALL_TIMEOUT", 25*time.Second, 3*time.Second, 90*time.Second)
}

// IsBusyErr 模型服务 429 / 5xx（不含额度用完）：值得短暂等待后重试一次
func IsBusyErr(err error) bool {
	var pe *ProviderError
	if errors.As(err, &pe) {
		return !pe.Quota && (pe.Status == 429 || pe.Status >= 500)
	}
	return false
}

// sleepCtx 可被取消的等待
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// ---------------- 列举直出 ----------------

// reListExtra 带了额外条件的列举（“好用的/推荐/免费/国内…”）要模型判断，不直出
var reListExtra = regexp.MustCompile(`(?i)(推荐|好用|最好|哪个好|比较|对比|免费|国内|国外|海外|适合|区别|怎么|为什么|评价|靠谱|值得|除了|以外|之外|不要|最近|最新|热门|网上|外面|联网|新出|便宜|付费|排名|前\d|top|\d+个)`)
var reSimpleList = regexp.MustCompile(`(有哪些|有什么|哪些|列出|列一下|列举|所有|全部|看看|找找|找一下)`)

// IsSimpleList 「有哪些视频网站」「有什么 AI 工具」：纯类别列举、没有额外条件，服务端直出（目标 <3 秒，0 次模型调用）
func IsSimpleList(text string) bool {
	t := strings.TrimSpace(text)
	if runeLen(t) > 30 || !reSimpleList.MatchString(t) || reListExtra.MatchString(t) || reWriteVerbs.MatchString(t) {
		return false
	}
	return true
}

// ---------------- 查重直出 ----------------

var reDedupe = regexp.MustCompile(`^(?:请|麻烦)?(?:帮我|给我)?(?:查重|去重|查一下重复|查重复|找重复|重复的站|有没有重复|有重复吗|删重复|删掉重复|清理重复)(?:的)?(?:站|网站|一下|吧|吗)*[。！!？?]*$`)

// IsDedupeIntent 「查重」「去重」
func IsDedupeIntent(text string) bool {
	return reDedupe.MatchString(NormalizeIntentText(text))
}

// reDoAll 「都弄」「都处理一下」「全部处理」：跟在体检/健康报告后面说，等于“帮我整理”
var reDoAll = regexp.MustCompile(`^(?:那)?(?:就)?(?:帮我)?(?:都|全都|全部|一起|一键)(?:弄|处理|整理|搞|修)(?:一下|了|掉|好)?(?:吧)?[。！!]*$`)

// IsDoAllIntent 「都弄」
func IsDoAllIntent(text string) bool { return reDoAll.MatchString(NormalizeIntentText(text)) }

// RunDedupe 重复网址直出确认卡：每组留 id 最小的，其余删除（进回收站）。0 次模型调用。
func RunDedupe(t *ToolCtx) string {
	if !t.Allowed["propose_changes"] {
		return "访客只能浏览和搜索，不能修改面板。"
	}
	h := t.Data.ComputeHealth()
	if len(h.DuplicateGroups) == 0 {
		return fmt.Sprintf("查过了 %d 个网站导航站，没有重复网址。", h.NavTotal)
	}
	var changes []any
	more := 0
	var lines []string
	for _, grp := range h.DuplicateGroups {
		sorted := append([]Item(nil), grp...)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
		var dels []string
		for _, it := range sorted[1:] {
			if len(changes) >= LimitMaxDeletes {
				more++
				continue
			}
			changes = append(changes, map[string]any{"op": "delete", "item_id": float64(it.ID)})
			dels = append(dels, fmt.Sprintf("《%s》(%s)", it.Title, t.Data.GroupNames[it.GID]))
		}
		if len(dels) > 0 {
			lines = append(lines, fmt.Sprintf("- %s 保留《%s》(%s)，删除 %s", searchHost(sorted[0].URL), sorted[0].Title, t.Data.GroupNames[sorted[0].GID], strings.Join(dels, "、")))
		}
	}
	res := RunTool(t, "propose_changes", toJSON(J{"summary": "删除重复网址", "changes": changes}))
	if ok, _ := res["ok"].(bool); !ok || t.Proposal == nil {
		return "这次没能生成查重确认卡：" + strings.TrimPrefix(str(res["error"]), "没有可执行的修改：")
	}
	tail := ""
	if more > 0 {
		tail = fmt.Sprintf("\n\n另有 %d 个重复项下次再处理（一次最多删 %d 个）。", more, LimitMaxDeletes)
	}
	return fmt.Sprintf("找到 %d 组重复网址，确认卡在下面（每组保留最早那个，删除的进回收站，30 天内可恢复）：\n\n%s%s", len(h.DuplicateGroups), strings.Join(lines, "\n"), tail)
}

// ---------------- 批量添加直出 ----------------

var (
	reAddVerb  = regexp.MustCompile(`(添加|加到|加入|收藏|加进|放到|存到|加一下|加上|新增)`)
	reURLInMsg = regexp.MustCompile(`https?://[^\s，,、；;）)」》"'<>]+`)
	reAddGroup = regexp.MustCompile(`(?:加到|加入|放到|存到|添加到|收藏到|加进|到)\s*[「“"《]?([^「」“”"《》\s，,。]{1,20}?)[」”"》]?\s*(?:分组|组|里|里面|中|下)?(?:去|吧)?\s*[。！!]?$`)
	reAddLead  = regexp.MustCompile(`^(?:请|麻烦)?(?:帮我|给我)?(?:把)?(?:添加|加|收藏|新增)?(?:一个|一下|几个|这几个|这些)?(?:网站|站点|站)?[:：\s]*`)
)

// DirectAdd 「添加 A https://a.com、B https://b.com 到 X」：网址都有、分组能唯一对上时服务端直接出卡（不等模型逐个抓网页，
// QA：批量添加卡几分钟）。标题用网址前面的词，没有就用域名；描述留空（确认后可“补描述”）。
// 返回 propose_changes 参数；对不上返回 nil（交给模型）。
func DirectAdd(d *PanelData, text string) map[string]any {
	args, _, ask := directAdd(d, text)
	if ask != "" {
		return nil
	}
	return args
}

func directAdd(d *PanelData, text string) (map[string]any, string, string) {
	note, ask := "", ""
	args := func() map[string]any {
		t := strings.TrimSpace(text)
		if !reAddVerb.MatchString(t) || runeLen(t) > 600 {
			return nil
		}
		locs := reURLInMsg.FindAllStringIndex(t, -1)
		// 单个网址：只有「把 URL 加到 X组」这种分组说死的才直出（模型慢时不卡死）；没说分组的交给模型抓页面写描述
		if len(locs) == 0 || len(locs) > LimitMaxChanges {
			return nil
		}
		if len(locs) == 1 && !regexp.MustCompile(`(?:加到|加入|放到|存到|添加到|收藏到|加进).{1,20}(?:分组|组)`).MatchString(t) {
			return nil
		}
		m := reAddGroup.FindStringSubmatch(t)
		if m == nil {
			return nil
		}
		gname := strings.TrimSpace(m[1])
		if strings.HasPrefix(gname, "http") {
			return nil
		}
		var gid int
		gid, note, ask = ResolveGroupForWrite(d, gname)
		if gid == 0 {
			return nil
		}
		var changes []any
		prev := 0
		for _, loc := range locs {
			u := strings.TrimRight(t[loc[0]:loc[1]], ".。")
			seg := t[prev:loc[0]]
			prev = loc[1]
			title := strings.TrimSpace(reAddLead.ReplaceAllString(strings.TrimSpace(seg), ""))
			title = strings.Trim(title, " 、，,；;：:和及与「」“”\"《》()（）")
			if runeLen(title) > 30 || strings.Contains(title, "http") {
				title = ""
			}
			c := map[string]any{"op": "add", "url": u, "group_id": float64(gid), "group_name": d.GroupNames[gid]}
			if title != "" {
				c["title"] = title
			}
			changes = append(changes, c)
		}
		return map[string]any{"summary": "添加到「" + d.GroupNames[gid] + "」", "changes": changes}
	}()
	if ask != "" {
		return nil, "", ask
	}
	return args, note, ""
}

// RunDirectAdd 生成添加确认卡；ok=false 表示没处理（交给模型）
func RunDirectAdd(t *ToolCtx, text string) (string, bool) {
	args, note, ask := directAdd(t.Data, text)
	if args == nil && ask == "" {
		return "", false
	}
	if t.Guest || !t.Allowed["propose_changes"] {
		return "你是访客，不能往面板里加站。登录面板主人的账号后才能添加。", true
	}
	if ask != "" {
		return ask, true
	}
	res := RunTool(t, "propose_changes", toJSON(args))
	rej, _ := res["rejected"].([]Rejected)
	if ok, _ := res["ok"].(bool); !ok || t.Proposal == nil {
		return "这次没能生成添加确认卡：" + strings.TrimPrefix(str(res["error"]), "没有可执行的修改：") + "。面板没有任何改动。", true
	}
	var lines []string
	for _, c := range t.Proposal.Changes {
		lines = append(lines, "- "+DescribeChange(c))
	}
	out := "确认卡在下面，可以逐条取消，点确认才会添加：\n\n" + strings.Join(lines, "\n")
	if len(rej) > 0 {
		var rs []string
		for _, r := range rej {
			rs = append(rs, r.Reason)
		}
		out += "\n\n没放进卡片的：" + strings.Join(rs, "；")
	}
	if note != "" {
		out += "\n\n" + note
	}
	return out + "\n\n描述先留空，确认后说「补描述」我再批量补。", true
}

// ---------------- 兜底回答 ----------------

var reQuotedTitle = regexp.MustCompile(`《([^》]{1,60})》`)

// DeterministicFallback 模型超时/太忙/出错且一个字都没给时的兜底（v3.5 #17：必须真的相关，宁可说没找到也不给无关的站）：
//  1. 问的是某个站（《X》/「X 是啥」）→ 用库里存的信息回答
//  2. 问的是一类站（修图、视频…，含错别字/拼音）→ 按类别词表找，只列真正命中的
//  3. 其余按关键词找，只要标题/描述/域名里真的出现了关键词的；都没有就明说没找到
func DeterministicFallback(t *ToolCtx, text, why string) string {
	head := "AI 模型这会儿响应不过来（" + strings.TrimSuffix(why, "。") + "）。"
	menu := "这些说法不需要模型、随时可用：「健康报告」「检测死链」「查重」「帮我整理」「有哪些视频网站」「删除 某站」「把 某站 移到 某分组」「今天有什么新闻」。"
	// 长问题里问到体检数字的：先把能确定的数字给出来
	if t != nil && t.Data != nil {
		if notes := LongAskPrefetch(t, text); len(notes) > 0 {
			head += "\n\n" + strings.TrimPrefix(notes[0], "面板体检（服务端已算好，直接引用）：") + "\n\n"
		}
	}
	// v3.4.1（r7）：写操作（删/移/加…）超时只说“没改动”，不拿搜索结果凑数
	if reWriteVerbs.MatchString(text) {
		return head + "面板没有任何改动。稍后再说一次；简单的「删除 某站」「把 某站 移到 某分组」不需要模型，可以直接用。"
	}
	if t == nil || t.Data == nil {
		return head + menu
	}
	d := t.Data
	norm := NormalizeTypos(text)
	// 1. 某个站
	if ms := reQuotedTitle.FindAllStringSubmatch(norm, -1); len(ms) == 1 {
		if it, ok := findItemByName(d, ms[0][1]); ok {
			return head + "先按收藏里存的信息回答：" + siteAnswer(d, it)
		}
	}
	if m := reWhatIsName.FindStringSubmatch(strings.TrimSpace(norm)); m != nil {
		name := strings.Trim(strings.TrimSpace(m[1]), "《》「」")
		if it, ok := resolveSure(d, name); ok {
			return head + "先按收藏里存的信息回答：" + siteAnswer(d, it)
		}
		if k := KnownSiteOutsidePanel(name); k != "" {
			return head + k
		}
	}
	// 2. 一类站
	key := TopicKeyIn(norm)
	if k, ok := EnglishListTopic(norm); ok {
		key = k
	}
	if key == "" {
		if tp := ResolveTopicLoose(ExtractTopic(norm)); tp != nil {
			key = tp.Key
		}
	}
	if key != "" {
		var lines []string
		for _, h := range TopicKeywordHits(d, key) {
			if h.Score < 2 || d.WebpageGroupIDs[h.Item.GID] {
				continue
			}
			lines = append(lines, listLine(d, h.Item))
			if len(lines) >= 10 {
				break
			}
		}
		if len(lines) > 0 {
			return head + "先按类别在收藏里找到这些「" + key + "」类的站：\n\n" + strings.Join(lines, "\n") + "\n\n稍后再问一次，我再细答。"
		}
		return head + "收藏里没找到「" + key + "」类的站。要推荐的话稍后再问一次，我联网找。"
	}
	// 3. 关键词（必须真的命中）
	if t.Search != nil {
		t.Search.embedDown = true // 兜底只用关键词，不再等向量接口
		q := ExtractTopic(norm)
		if q == "" {
			q = norm
		}
		toks := t.Search.tokens(runeSlice(q, 60))
		var lines []string
		for _, h := range t.Search.Search(runeSlice(q, 60), 6) {
			if !realMatch(h.Item, toks) {
				continue
			}
			lines = append(lines, listLine(d, h.Item))
		}
		if len(lines) > 0 {
			return head + "先按关键词在收藏里找到这些：\n\n" + strings.Join(lines, "\n") + "\n\n稍后再问一次，我再细答。"
		}
	}
	return head + menu
}

// realMatch 关键词真的出现在标题/描述/域名里（不算分组名、不算模糊近似）
func realMatch(it Item, toks []string) bool {
	hay := strings.ToLower(it.Title + " " + it.Description + " " + searchHost(it.URL))
	for _, tk := range toks {
		if runeLen(tk) < 2 || IsEnglishNoise(tk) {
			continue // v3.5 #34：英文虚词（my/the/one/about）和过短的英文片段不算命中
		}
		if asciiLetters(tk) {
			// 英文按词边界：ai 不命中 dnsai、one 不命中 onedrive
			if wordHit(hay, tk) || (len(tk) >= 4 && strings.Contains(hay, tk)) {
				return true
			}
			continue
		}
		if strings.Contains(hay, tk) {
			return true
		}
	}
	return false
}

// ---------------- 长问题预取 ----------------

var (
	reAskHealth = regexp.MustCompile(`(健康|体检|没描述|缺描述|没图标|缺图标|重复|几个站|多少个站)`)
)

// LongAskPrefetch 长问题（>60 字、多个问题混在一起）：先把面板体检数字算好交给模型，省掉它自己调工具的一轮
func LongAskPrefetch(t *ToolCtx, text string) []string {
	if runeLen(text) <= 60 || t.Guest {
		return nil
	}
	var notes []string
	if reAskHealth.MatchString(text) {
		h := t.Data.ComputeHealth()
		notes = append(notes, fmt.Sprintf("面板体检（服务端已算好，直接引用）：共 %d 个网站导航站、%d 个分组；缺描述 %d 个，缺图标 %d 个，重复网址 %d 组。", h.NavTotal, len(t.Data.Groups), len(h.NoDescription), len(h.NoIcon), len(h.DuplicateGroups)))
	}
	return notes
}

// RenderListEmpty 收藏里没有确定属于这一类的站：有“可能相关”的就列出来，否则直接说没有
func RenderListEmpty(topic string, maybe []TopicRow) string {
	if len(maybe) > 0 {
		if len(maybe) > 5 {
			maybe = maybe[:5]
		}
		ls := make([]string, len(maybe))
		for i, m := range maybe {
			ls[i] = fmt.Sprintf("- %s（%s）", MdLink(m.Title, m.URL), m.Group)
		}
		return fmt.Sprintf("收藏里没有确定是「%s」类的站，可能相关的有：\n\n%s\n\n要我联网找几个靠谱的吗？", topic, strings.Join(ls, "\n"))
	}
	return fmt.Sprintf("收藏里没找到「%s」类的站。要我联网找几个靠谱的吗？", topic)
}
