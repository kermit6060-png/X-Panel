package aichat

// v3.5 对话理解（全部服务端、确定性，不需要模型）：
//   - 常见错别字（视屏→视频、资迅→资讯、人工只能→人工智能…）+ 类别词的同音/近音纠错
//   - 拼音类别词（shipin → 视频）
//   - 纠正：「不对，我是说音乐网站」「我说的不是视频网站，是音乐网站，列一下」→ 用新说法重跑，排除旧类别
//   - 只有「停/算了/取消」单独出现才算停止
//   - 「继续」：上一轮没答完（超时/截断/兜底）就按上一轮的问题重跑
//   - 「回到刚才修图的，第一个是啥」：每个类别记最近一次列出的名单
//   - 多意图连写拆分（顺便/再/然后/并且/还有/，）
//   - 模糊说法：太乱了→整理卡；删掉没用的→先问（绝不静默删除）；有啥好玩的→娱乐/游戏/视频
//   - 只说站名（「哔哩哔哩」）→ 回答它在哪、是什么，绝不出写操作卡
//   - 「X 是啥」「推荐一个」→ 用库里存的描述直接回答

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// ---------------- 错别字 ----------------

// typoPairs 常见错别字（长的在前）。只收不会是正常词的写法，避免把正确的话改坏。
var typoPairs = [][2]string{
	{"人工只能", "人工智能"}, {"人工智障", "人工智能"}, {"人公智能", "人工智能"}, {"人工智嫩", "人工智能"},
	{"短视屏", "短视频"}, {"视屏", "视频"}, {"视平", "视频"}, {"视品", "视频"}, {"视瓶", "视频"}, {"视濒", "视频"},
	{"资迅", "资讯"}, {"资询", "资讯"}, {"咨讯", "资讯"}, {"姿讯", "资讯"},
	{"网咯", "网络"}, {"网落", "网络"}, {"修徒", "修图"}, {"修涂", "修图"}, {"翻意", "翻译"}, {"翻依", "翻译"},
	{"游系", "游戏"}, {"网盆", "网盘"}, {"邮相", "邮箱"}, {"影事", "影视"}, {"音悦", "音乐"}, {"音月", "音乐"},
	{"新蚊", "新闻"}, {"购屋网", "购物网"}, {"金触", "金融"},
}

var typoReplacer *strings.Replacer

func init() {
	args := make([]string, 0, len(typoPairs)*2)
	for _, p := range typoPairs {
		args = append(args, p[0], p[1])
	}
	typoReplacer = strings.NewReplacer(args...)
	// 只说站名时常见的中文叫法
	SiteAliases["哔哩哔哩"] = []string{"bilibili"}
	SiteAliases["油管"] = []string{"youtube"}
}

// NormalizeTypos 错别字纠正 + 繁转简 + 全角空格。只用于意图识别，原话照常存库。
func NormalizeTypos(s string) string {
	s = strings.ReplaceAll(s, "\u3000", " ")
	s = typoReplacer.Replace(ToSimplified(s))
	return s
}

// ---------------- 类别词纠错 / 拼音 ----------------

// topicVocab 类别词表：key → 用来比对的词（类别名、同义词、中文关键词）
func topicVocab() map[string][]string {
	out := map[string][]string{}
	for _, t := range Topics {
		out[t.Key] = append(out[t.Key], t.Key)
		for _, w := range t.Words {
			out[t.Key] = append(out[t.Key], w)
		}
	}
	for _, a := range topicAliases {
		out[a[1]] = append(out[a[1]], a[0])
	}
	return out
}

var reLooseTail = regexp.MustCompile(`(分组|分類|类别|类|网站|站点|网址|站|组|方面|相关)+$`)

func asciiLetters(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r > unicode.MaxASCII || !(unicode.IsLetter(r)) {
			return false
		}
	}
	return true
}

var topicPinyinExtra = map[string]string{"yinyue": "音乐", "yinle": "音乐", "yinyuewangzhan": "音乐", "yinhang": "金融", "yingyin": "视频"}

// ResolveTopicLoose 类别词：原样 → 拼音（shipin→视频，要求整词拼音一致或长词错一个字母）→ 同音错字（视屏→视频）。
// 多个类别同样像时不猜。
func ResolveTopicLoose(q string) *Topic {
	q = strings.TrimSpace(strings.ToLower(NormalizeTypos(q)))
	q = strings.Join(strings.Fields(q), "")
	q = reLooseTail.ReplaceAllString(q, "")
	if q == "" {
		return nil
	}
	if t := TopicOf(q); t != nil {
		return t
	}
	// 多音字（乐 yue/le、行 hang/xing）拼音表只取一个读音：常用的类别拼音单独补上
	if k, ok := topicPinyinExtra[q]; ok {
		return findTopic(k)
	}
	vocab := topicVocab()
	hit := map[string]bool{}
	if asciiLetters(q) && len(q) >= 4 {
		for key, words := range vocab {
			for _, w := range words {
				if asciiLetters(w) {
					continue
				}
				full, _ := PinyinOf(w)
				if full == "" {
					continue
				}
				if full == q || (len(q) >= 6 && editDistance(full, q) <= 1) {
					hit[key] = true
				}
			}
		}
	} else if n := runeLen(q); n >= 2 && n <= 4 && !asciiLetters(q) {
		qf, _ := PinyinOf(q)
		for key, words := range vocab {
			for _, w := range words {
				if runeLen(w) != n || asciiLetters(w) {
					continue
				}
				wf, _ := PinyinOf(w)
				// 同长度、只错一个字、拼音几乎一样（同音/近音错字）
				if editDistance(q, w) <= 1 && qf != "" && editDistance(qf, wf) <= 1 {
					hit[key] = true
				}
			}
		}
	}
	if len(hit) != 1 {
		return nil
	}
	for k := range hit {
		return findTopic(k)
	}
	return nil
}

// TopicKeyIn 句子里出现的类别（按类别名、别名、中文关键词子串找；只认唯一的一个）
func TopicKeyIn(text string) string {
	t := strings.ToLower(NormalizeTypos(text))
	found := map[string]int{}
	for key, words := range topicVocab() {
		for _, w := range words {
			lw := strings.ToLower(w)
			if asciiLetters(lw) {
				if len(lw) >= 3 && wordHit(t, lw) {
					found[key] = max(found[key], len(lw))
				}
				continue
			}
			if runeLen(lw) >= 2 && strings.Contains(t, lw) {
				found[key] = max(found[key], runeLen(lw)*3)
			}
		}
	}
	best, bestN, tie := "", 0, false
	for k, n := range found {
		switch {
		case n > bestN:
			best, bestN, tie = k, n, false
		case n == bestN:
			tie = true
		}
	}
	if tie {
		// 同分时按 Topics 原顺序挑第一个“视频>音乐>…”，保持确定性
		for _, tp := range Topics {
			if found[tp.Key] == bestN {
				return tp.Key
			}
		}
	}
	return best
}

// ---------------- 停止 / 纠正 ----------------

var reStopOnly = regexp.MustCompile(`^(?:好吧|好了|那)?[，, ]*(?:停|停下|停一下|停止|别说了|算了|算了吧|取消|取消吧|先这样|先这样吧|不用了|不用了谢谢|不要了|不要测了|别测了|不用测了|别弄了)[。！!～~ ]*$`)

// IsStopOnly 只有“停/算了/取消”这类话单独出现才收尾（v3.5：「不对，我是说…」不再当成停止）
func IsStopOnly(text string) bool {
	t := strings.TrimSpace(text)
	return reStopOnly.MatchString(t) || (IsStopOrCorrection(t) && !reCorrectionLead.MatchString(t))
}

var (
	reCorrectionLead = regexp.MustCompile(`^(?:不对|不是|错了|搞错了|你搞错了|我说的不是|我是说|我的意思是)`)
	// 「我说的不是视频网站，是音乐网站，列一下」「不是视频，是音乐」
	reCorrNotIs = regexp.MustCompile(`^(?:不对|错了)?[，,。!！\s]*(?:我(?:要|想要|说|找)?的?)?不是\s*(.+?)\s*[，,；;\s]+(?:而)?是\s*(.+?)(?:[，,。；;！!]\s*(.*))?$`)
	// 「不对，我是说音乐网站」「不对，要音乐的」
	reCorrSay   = regexp.MustCompile(`^(?:不对|不是|错了|搞错了|你搞错了|不是这个|不对不对)[，,。!！\s]*(?:我(?:是|的意思是)?说的?是?|我要的?是?|我想要的?是?|我找的?是?|应该是|要的是|是)\s*(.+)$`)
	reCorrSay2  = regexp.MustCompile(`^(?:我是说|我的意思是|我说的是)\s*(.+)$`)
	reCorrBare  = regexp.MustCompile(`^(?:不对|不是|错了|搞错了|你搞错了|不是这个|不对不对|不是这样)[。！!？?～~ ]*$`)
	reHasVerb   = regexp.MustCompile(`(列|有哪些|有什么|有啥|找|看|推荐|删|移|加|添加|改|整理|查|搜|打开|告诉)`)
	reCorrPunct = regexp.MustCompile(`[。！!？?～~]+$`)
)

// Correction 纠正：Y 是用户真正要的，X 是要排除的，Rest 是附带的动作（“列一下”）
type Correction struct {
	X, Y, Rest string
	Bare       bool
}

// ParseCorrection 认纠正句式。ok=false 表示不是纠正。
func ParseCorrection(text string) (Correction, bool) {
	t := strings.TrimSpace(text)
	if t == "" || runeLen(t) > 60 {
		return Correction{}, false
	}
	if reCorrBare.MatchString(t) {
		return Correction{Bare: true}, true
	}
	if m := reCorrNotIs.FindStringSubmatch(t); m != nil {
		return Correction{X: strings.TrimSpace(m[1]), Y: strings.TrimSpace(reCorrPunct.ReplaceAllString(m[2], "")), Rest: strings.TrimSpace(reCorrPunct.ReplaceAllString(m[3], ""))}, true
	}
	if m := reCorrSay.FindStringSubmatch(t); m != nil {
		return Correction{Y: strings.TrimSpace(reCorrPunct.ReplaceAllString(m[1], ""))}, true
	}
	if m := reCorrSay2.FindStringSubmatch(t); m != nil {
		return Correction{Y: strings.TrimSpace(reCorrPunct.ReplaceAllString(m[1], ""))}, true
	}
	return Correction{}, false
}

// Rewrite 纠正后要重跑的话 + 要排除的类别。prev = 上一轮的问题（意图文本）。
func (c Correction) Rewrite(prev string) (text string, excludeTopic string) {
	y := c.Y
	if c.X != "" {
		if tk := TopicKeyIn(c.X); tk != "" {
			excludeTopic = tk
		}
	}
	yTopic := TopicKeyIn(y)
	prevTopic := TopicKeyIn(prev)
	if excludeTopic == "" && prevTopic != "" && prevTopic != yTopic {
		excludeTopic = prevTopic
	}
	switch {
	case c.Rest != "" && reHasVerb.MatchString(c.Rest):
		return c.Rest + y, excludeTopic
	case reHasVerb.MatchString(y):
		return y, excludeTopic
	case prev != "" && c.X != "" && strings.Contains(prev, c.X):
		return strings.Replace(prev, c.X, y, 1), excludeTopic
	case prev != "" && prevTopic != "" && yTopic != "":
		// 把上一轮问题里的类别词换成新的类别（“有哪些视频网站”→“有哪些音乐网站”）
		for _, w := range append([]string{prevTopic}, topicVocab()[prevTopic]...) {
			if runeLen(w) >= 2 && strings.Contains(prev, w) {
				return strings.Replace(prev, w, yTopic, 1), excludeTopic
			}
		}
		return "有哪些" + y, excludeTopic
	case yTopic != "":
		return "有哪些" + y, excludeTopic
	}
	return y, excludeTopic
}

// ---------------- 继续 ----------------

var reContinue = regexp.MustCompile(`^(?:请|麻烦)?(?:继续|接着说|接着来|继续说|继续吧|接着|往下说|然后呢|go on|continue)[。！!～~ ]*$`)

// IsContinue 「继续」
func IsContinue(text string) bool {
	return reContinue.MatchString(strings.ToLower(strings.TrimSpace(text)))
}

// ---------------- 回到刚才某个类别 ----------------

var reTopicReturn = regexp.MustCompile(`^(?:那)?(?:回到|回去看|再看看|说回|返回)(?:刚才|刚刚|之前|上面|前面)?(?:那个|说的|列的|找的)?\s*(.{1,12}?)\s*(?:的|那个|那些|那批|那组|网站|站)+\s*[，,。\s]*(.*)$`)

// ParseTopicReturn 「回到刚才修图的，第一个是啥」→ (修图, 第一个是啥)
func ParseTopicReturn(text string) (key, rest string, ok bool) {
	m := reTopicReturn.FindStringSubmatch(strings.TrimSpace(text))
	if m == nil {
		return "", "", false
	}
	tp := ResolveTopicLoose(m[1])
	if tp == nil {
		k := TopicKeyIn(m[1])
		if k == "" {
			return "", "", false
		}
		tp = findTopic(k)
	}
	return tp.Key, strings.TrimSpace(m[2]), true
}

// ---------------- 写意图 ----------------

var (
	reWriteIntent = regexp.MustCompile(`(不想要|不要了|处理|弄掉|干掉|扔掉|清掉|丢掉|删|移到|移动|移去|挪|放到|放进|加到|加入|加进|添加|新增|收藏|改名|改成|改为|重命名|修改|编辑|整理|归类|新建|创建|建一个|补描述|补图标|补个图标|加图标|换图标|补全|补一下|写描述|清理|去重|查重|合并|置顶|排序|分类|替换|换成|换到)`)
	reAffirm      = regexp.MustCompile(`^(?:好|好的|行|可以|嗯|嗯嗯|对|是的|确认|ok|OK|要|要的|弄吧|来吧|就这样|没问题|好啊|行吧|可以的)[。！!～~ ]*$`)
)

// HasWriteIntent 用户这句话有没有表达“要改面板”。没有写意图时模型拿不到 propose_changes（v3.5 #12：只说站名却出了移动卡）。
// 简短的同意（“好的”“可以”）算写意图：通常是在回应上一轮“要我帮你移过去吗？”。
func HasWriteIntent(text string) bool {
	t := strings.TrimSpace(text)
	return reWriteIntent.MatchString(t) || reAffirm.MatchString(t)
}

// ---------------- 多意图拆分 ----------------

var (
	reSplitAgain  = regexp.MustCompile(`再(帮我|给我|告诉我|查|看|找|说|列|问|搜)`)
	reSplitIntent = regexp.MustCompile(`\s*(?:[，,；;。！!？?\n\x00]+|顺便|顺带|然后|并且|同时|另外|还有|以及)\s*`)
	reSplitMerge  = regexp.MustCompile(`^(?:哪些|什么|啥|没有|多少|几)`)
)

// SplitIntents 多意图连写拆成几段（每段至少 2 个字）。只有拆出 ≥2 段才算多意图。
// 「我想看视频顺便查下新闻再告诉我photopea是啥」→ [我想看视频, 查下新闻, 告诉我photopea是啥]
func SplitIntents(text string) []string {
	t := strings.TrimSpace(text)
	if runeLen(t) < 6 || runeLen(t) > 160 || strings.Contains(t, "http") {
		return nil
	}
	t = reSplitAgain.ReplaceAllString(t, "\x00$1")
	raw := reSplitIntent.Split(t, -1)
	var out []string
	for _, p := range raw {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		// 「视频网站还有哪些」不是两件事
		if len(out) > 0 && reSplitMerge.MatchString(p) {
			out[len(out)-1] += "还有" + p
			continue
		}
		if runeLen(p) >= 2 {
			out = append(out, p)
		}
	}
	if len(out) < 2 || len(out) > 5 {
		return nil
	}
	return out
}

// ---------------- 模糊说法 ----------------

var (
	reMessy   = regexp.MustCompile(`^(?:我的)?(?:面板|收藏|导航|首页|这里|这)?(?:太|好|很|有点|真|实在)?(?:乱|杂|乱七八糟|一团糟|乱糟糟)(?:了|啊|呀|死了|得很)?[。！!～~ ]*$`)
	reUseless = regexp.MustCompile(`(?:删|清理|去掉|清掉|处理)(?:掉|除|一下)?(?:那些)?(?:没用|无用|不用|没什么用|用不上|不常用|垃圾|过时)的?(?:网站|站|东西)?`)
	reFun     = regexp.MustCompile(`(?:有啥|有什么|有没有|推荐点?|来点|找点)(?:好玩|有趣|好看|消遣|打发时间|娱乐)的?|(?:好无聊|无聊死了|无聊)`)
)

// IsMessyIntent 「太乱了」= 帮我整理
func IsMessyIntent(text string) bool { return reMessy.MatchString(strings.TrimSpace(text)) }

// IsUselessDeleteIntent 「删掉没用的」：不知道哪些算没用，先问，绝不静默删除
func IsUselessDeleteIntent(text string) bool {
	return runeLen(text) <= 30 && reUseless.MatchString(strings.TrimSpace(text))
}

// IsFunIntent 「有啥好玩的」
func IsFunIntent(text string) bool {
	return runeLen(text) <= 24 && reFun.MatchString(strings.TrimSpace(text))
}

// UselessDeleteReply 先问 + 给出能确定“没用”的办法（都是只读体检，删之前都要确认卡）
func UselessDeleteReply(d *PanelData) string {
	h := d.ComputeHealth()
	dup := ""
	if len(h.DuplicateGroups) > 0 {
		dup = fmt.Sprintf("（现在有 %d 组重复网址）", len(h.DuplicateGroups))
	}
	return "哪些算“没用的”我不能替你猜，所以不会直接删。可以先这样找出来：\n\n" +
		"- 说「检测死链」：找出打不开的站\n" +
		"- 说「查重」：找出重复收藏的网址" + dup + "\n" +
		"- 或者直接说站名，比如「删除 某站」\n\n" +
		"不管哪种，都会先出确认卡，你勾选、点确认才删；删掉的进回收站，30 天内可恢复。"
}

// FunList 「有啥好玩的」：娱乐/游戏/视频/音乐类的站（按类别词表 + 分组名里带“娱乐/游戏/休闲”）
func FunList(d *PanelData, guest bool) string {
	type row struct {
		it    Item
		score int
	}
	seen := map[int]bool{}
	var rows []row
	for _, key := range []string{"游戏", "视频", "音乐"} {
		for _, h := range TopicKeywordHits(d, key) {
			if h.Score < 2 || seen[h.Item.ID] || d.WebpageGroupIDs[h.Item.GID] {
				continue
			}
			seen[h.Item.ID] = true
			rows = append(rows, row{h.Item, h.Score})
		}
	}
	for _, it := range d.Items {
		g := d.GroupNames[it.GID]
		if seen[it.ID] || d.WebpageGroupIDs[it.GID] {
			continue
		}
		if strings.Contains(g, "娱乐") || strings.Contains(g, "游戏") || strings.Contains(g, "休闲") || strings.Contains(g, "好玩") {
			seen[it.ID] = true
			rows = append(rows, row{it, 1})
		}
	}
	if len(rows) == 0 {
		return "收藏里没找到娱乐、游戏、视频、音乐这类站。要我联网推荐几个吗？"
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].score > rows[j].score })
	if len(rows) > 12 {
		rows = rows[:12]
	}
	lines := make([]string, len(rows))
	for i, r := range rows {
		lines[i] = listLine(d, r.it)
	}
	return "收藏里能消遣的站（视频、音乐、游戏、娱乐）：\n\n" + strings.Join(lines, "\n")
}

// listLine 列表的一行：名字永远不为空（标题 → 域名），描述截短，带分组
func listLine(d *PanelData, it Item) string {
	desc := ""
	if strings.TrimSpace(it.Description) != "" {
		desc = " " + shortDesc(it.Description)
	}
	g := d.GroupNames[it.GID]
	if g == "" {
		return fmt.Sprintf("- %s%s", MdLink(it.Title, it.URL), desc)
	}
	return fmt.Sprintf("- %s%s（%s）", MdLink(it.Title, it.URL), desc, g)
}

// ---------------- 站名 / 是什么 ----------------

var (
	reWhatIsName = regexp.MustCompile(`^(?:请)?(?:告诉我|说说|讲讲|介绍一下|介绍下|问一下|问下)?\s*[「《“"]?(.{1,30}?)[」》”"]?\s*(?:是啥|是什么|是什么网站|是什么东西|是干嘛的|干嘛的|是干什么的|做什么的|是做什么的|有什么用)[？?。!！]*$`)
	reWhereIs    = regexp.MustCompile(`^(?:请)?(?:帮我)?(?:找|找找|找一下|看看|打开|在哪|在哪里|哪里有)?\s*[「《“"]?(.{1,30}?)[」》”"]?\s*(?:在哪|在哪里|在哪个分组|在哪儿|呢)?[？?。!！]*$`)
)

// siteAnswer 「X 是什么 / 在哪」的确定性回答：库里有描述就用描述
func siteAnswer(d *PanelData, it Item) string {
	g := d.GroupNames[it.GID]
	desc := strings.TrimSpace(it.Description)
	if desc == "" {
		return fmt.Sprintf("%s 在「%s」分组（%s）。它还没有描述，说「给 %s 补描述」我可以补上。", MdLink(it.Title, it.URL), g, searchHost(it.URL), displayTitle(it.Title, it.URL))
	}
	return fmt.Sprintf("%s：%s（在「%s」分组）", MdLink(it.Title, it.URL), desc, g)
}

// resolveSure 站名解析：只认确定的（原名、繁简、大小写、拼音、域名、别名）
func resolveSure(d *PanelData, name string) (Item, bool) {
	name = strings.TrimSpace(name)
	if name == "" || runeLen(name) > 30 {
		return Item{}, false
	}
	if it, ok := findItemByName(d, name); ok {
		return it, true
	}
	return Item{}, false
}

// AnswerWhatIsName 「Photopea 是啥」：名字确定对上收藏里的站且有描述 → 直接回答
func AnswerWhatIsName(d *PanelData, text string) (string, Item, bool) {
	m := reWhatIsName.FindStringSubmatch(strings.TrimSpace(text))
	if m == nil {
		return "", Item{}, false
	}
	name := strings.Trim(strings.TrimSpace(m[1]), "《》「」")
	it, ok := resolveSure(d, name)
	if !ok || strings.TrimSpace(it.Description) == "" {
		return "", it, false
	}
	return siteAnswer(d, it), it, true
}

// AnswerBareName 只说了一个站名（「哔哩哔哩」「b站在哪」）：回答它在哪、是什么。绝不出写操作卡。
func AnswerBareName(d *PanelData, text string) (string, bool) {
	t := strings.TrimSpace(text)
	if t == "" || runeLen(t) > 24 || reWriteIntent.MatchString(t) || strings.Contains(t, "http") {
		return "", false
	}
	m := reWhereIs.FindStringSubmatch(t)
	if m == nil {
		return "", false
	}
	name := strings.Trim(strings.TrimSpace(m[1]), "《》「」")
	if name == "" || reHasVerb.MatchString(name) {
		return "", false
	}
	it, ok := resolveSure(d, name)
	if !ok {
		return "", false
	}
	return siteAnswer(d, it), true
}

// KnownSiteOutsidePanel 收藏里没有、但类别词表认识的站（photopea → 修图类）：给一句不靠模型的说明
func KnownSiteOutsidePanel(name string) string {
	n := strings.ToLower(strings.TrimSpace(name))
	n = strings.TrimPrefix(strings.TrimPrefix(n, "https://"), "http://")
	n = strings.TrimPrefix(n, "www.")
	if len(n) < 3 {
		return ""
	}
	for _, tp := range Topics {
		for _, h := range tp.Hosts {
			label := strings.SplitN(strings.TrimSuffix(h, "/"), ".", 2)[0]
			if label == n || strings.TrimSuffix(h, "/") == n {
				host := strings.TrimSuffix(h, "/")
				if !strings.Contains(host, ".") {
					return ""
				}
				return fmt.Sprintf("%s（%s）是一个%s类网站，不在你的收藏里。要收藏的话说「添加 %s https://%s 到 某分组」。", name, host, tp.Key, name, host)
			}
		}
	}
	return ""
}

var reRecommendOne = regexp.MustCompile(`^(?:那|就|那就)?(?:你)?(?:帮我)?(?:推荐|挑|选|来)(?:一个|一下|个|一款|一家)(?:吧|呗|给我|看看)?[。！!？?～~ ]*$`)

// RecommendFromList 「推荐一个」：上一轮列过站 → 挑第一个有描述的（0 次模型调用）
func RecommendFromList(d *PanelData, text string, listed []MetaSite) (string, bool) {
	if !reRecommendOne.MatchString(strings.TrimSpace(text)) || len(listed) == 0 || d == nil {
		return "", false
	}
	for _, s := range listed {
		it, ok := d.ItemByID[s.ID]
		if ok && strings.TrimSpace(it.Description) != "" {
			return "从刚才列的里面，推荐 " + siteAnswer(d, it), true
		}
	}
	it, ok := d.ItemByID[listed[0].ID]
	if !ok {
		return "", false
	}
	return "从刚才列的里面，推荐 " + siteAnswer(d, it), true
}

// ---------------- 分组列表 ----------------

var reGroupList = regexp.MustCompile(`^(?:请)?(?:帮我)?(?:列出|列一下|看看|看下|看一下|打开)?\s*[「《“"]?(.{1,20}?)[」》”"]?\s*(?:分组|这个组|组)(?:里|里面|中|下)?(?:都|一共|总共)?(?:有哪些|有什么|有啥|有几个|的|里的)?(?:网站|站点|站|东西)?(?:有哪些|有什么|有啥)?[？?。!！]*$`)

// GroupListDirect 「shipin 分组有哪些网站」「視頻分组里有什么网站」：分组名能唯一对上（含拼音/繁简/同义）时列出该组的站
func GroupListDirect(d *PanelData, text string) (string, bool) {
	t := strings.TrimSpace(text)
	if runeLen(t) > 40 || reWriteIntent.MatchString(t) {
		return "", false
	}
	m := reGroupList.FindStringSubmatch(t)
	if m == nil {
		return "", false
	}
	name := strings.TrimSpace(m[1])
	if name == "" {
		return "", false
	}
	gid, _, amb := ResolveGroup(d, name)
	if gid == 0 || amb {
		return "", false
	}
	var items []Item
	for _, it := range d.Items {
		if it.GID == gid {
			items = append(items, it)
		}
	}
	if len(items) == 0 {
		return fmt.Sprintf("「%s」分组里现在没有站。", d.GroupNames[gid]), true
	}
	shown := items
	more := ""
	if len(shown) > 40 {
		more = fmt.Sprintf("\n\n另有 %d 个没列出。", len(shown)-40)
		shown = shown[:40]
	}
	lines := make([]string, len(shown))
	for i, it := range shown {
		desc := ""
		if strings.TrimSpace(it.Description) != "" {
			desc = " " + shortDesc(it.Description)
		}
		lines[i] = fmt.Sprintf("- %s%s", MdLink(it.Title, it.URL), desc)
	}
	return fmt.Sprintf("「%s」分组共 %d 个站：\n\n%s%s", d.GroupNames[gid], len(items), strings.Join(lines, "\n"), more), true
}

// displayTitle 名字为空时的兜底：标题 → 域名 → 网址
func displayTitle(title, u string) string {
	if t := strings.TrimSpace(title); t != "" {
		return t
	}
	if h := strings.TrimPrefix(searchHost(u), "www."); h != "" {
		return h
	}
	if strings.TrimSpace(u) != "" {
		return strings.TrimSpace(u)
	}
	return "（未命名）"
}

// excludeTopicRows 纠正时排除的类别：域名明确属于 X 类、又不属于要的类别的站去掉
func excludeTopicRows(rows []TopicRow, exclude, want string) []TopicRow {
	if exclude == "" {
		return rows
	}
	ex := findTopic(exclude)
	wt := findTopic(want)
	if ex == nil {
		return rows
	}
	out := rows[:0:0]
	for _, r := range rows {
		host := topicHost(r.URL)
		inEx, inWant := false, false
		for _, h := range ex.Hosts {
			if HostMatch(host, h) {
				inEx = true
				break
			}
		}
		if wt != nil {
			for _, h := range wt.Hosts {
				if HostMatch(host, h) {
					inWant = true
					break
				}
			}
		}
		if inEx && !inWant {
			continue
		}
		out = append(out, r)
	}
	return out
}
