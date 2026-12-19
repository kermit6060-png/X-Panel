package aichat

// v3.5 #34：英文追问与确认类短语（全部服务端）。
//   - 「list my AI tools」「show my video sites」「what music sites do I have」→ 列举直出
//   - 「what about the second one?」「the last one」「tell me about it」→ 按上一轮名单解析，用库里的描述直接回答
//   - 关键词兜底不再被英文虚词（my / the / one / about…）带偏（原来 list my AI tools 兜底出 CNN、DNS 查询）
//   - 「好的确认」「确认」这类话：有待确认的卡 → 提示点卡片上的按钮；没有 → 说明没有待确认的改动。绝不去搜索

import (
	"regexp"
	"strings"

	"gorm.io/gorm"
)

var (
	reEnList  = regexp.MustCompile(`(?i)^\s*(?:please\s+|can you\s+|could you\s+)?(?:list|show|show me|give me|find|display)\s+(?:me\s+)?(?:all\s+)?(?:of\s+)?(?:my|the|our)?\s*(.+?)\s+(?:sites|websites|site|tools|tool|apps|links|bookmarks|services)\s*(?:i have|in my panel|in the panel|please)?[\s.?!]*$`)
	reEnList2 = regexp.MustCompile(`(?i)^\s*(?:what|which)\s+(.+?)\s+(?:sites|websites|tools|apps|links)\s+(?:do i have|have i saved|are in my panel|are there)[\s.?!]*$`)
	reEnExtra = regexp.MustCompile(`(?i)\b(best|recommend|free|top|cheap|popular|compare|vs|versus|like|similar|good)\b`)
)

// EnglishListTopic 英文列举句式里的类别（能对上类别词表才算）
func EnglishListTopic(text string) (string, bool) {
	t := strings.TrimSpace(text)
	if len(t) > 80 || reEnExtra.MatchString(t) {
		return "", false
	}
	m := reEnList.FindStringSubmatch(t)
	if m == nil {
		m = reEnList2.FindStringSubmatch(t)
	}
	if m == nil {
		return "", false
	}
	q := strings.ToLower(strings.TrimSpace(m[1]))
	if tp := TopicOf(q); tp != nil {
		return tp.Key, true
	}
	// 英文类别词（video / music / news / finance…）按词表里的英文词认
	for _, tp := range Topics {
		for _, w := range tp.Words {
			if asciiLetters(w) && len(w) >= 3 && (q == w || wordHit(q, w) || q == w+"s") {
				return tp.Key, true
			}
		}
	}
	if tp := ResolveTopicLoose(q); tp != nil {
		return tp.Key, true
	}
	return "", false
}

var (
	reEnOrdinal = regexp.MustCompile(`(?i)\bthe\s+(first|second|third|fourth|fifth|sixth|seventh|eighth|ninth|tenth|1st|2nd|3rd|[4-9]th|10th|last)(?:\s+(?:one|site|item|link|tool))?\b`)
	reEnNumOne  = regexp.MustCompile(`(?i)(?:\bnumber|\bno\.|#)\s*(\d{1,2})\b`)
	reEnIt      = regexp.MustCompile(`(?i)\b(it|that one|this one|that site|this site)\b`)
)

var enOrdinals = map[string]int{"first": 1, "1st": 1, "second": 2, "2nd": 2, "third": 3, "3rd": 3, "fourth": 4, "4th": 4, "fifth": 5, "5th": 5,
	"sixth": 6, "6th": 6, "seventh": 7, "7th": 7, "eighth": 8, "8th": 8, "ninth": 9, "9th": 9, "tenth": 10, "10th": 10}

// ResolveEnglishRefs 「the second one」「the last one」「#2」「it」→《站名》。ambiguous：it 但上一轮有多个。
func ResolveEnglishRefs(text string, listed, recent []MetaSite) (string, []MetaSite, bool) {
	if len(listed) == 0 {
		listed = recent
	}
	if len(listed) == 0 {
		return text, nil, false
	}
	var used []MetaSite
	amb := false
	pick := func(n int) (string, bool) {
		if n <= 0 || n > len(listed) {
			amb = true
			return "", false
		}
		used = append(used, listed[n-1])
		return "《" + listed[n-1].Title + "》", true
	}
	out := reEnOrdinal.ReplaceAllStringFunc(text, func(m string) string {
		w := strings.ToLower(reEnOrdinal.FindStringSubmatch(m)[1])
		n := len(listed)
		if w != "last" {
			n = enOrdinals[w]
		}
		if r, ok := pick(n); ok {
			return r
		}
		return m
	})
	out = reEnNumOne.ReplaceAllStringFunc(out, func(m string) string {
		n := parseOrdinal(reEnNumOne.FindStringSubmatch(m)[1])
		if r, ok := pick(n); ok {
			return r
		}
		return m
	})
	if len(used) == 0 {
		single := recent
		if len(single) != 1 {
			single = listed
		}
		out = reEnIt.ReplaceAllStringFunc(out, func(m string) string {
			if len(single) == 1 {
				used = append(used, single[0])
				return "《" + single[0].Title + "》"
			}
			amb = true
			return m
		})
	}
	return out, used, amb
}

var reEnWhatIs = regexp.MustCompile(`(?i)^\s*(?:and\s+)?(?:what about|how about|what is|what's|whats|tell me about|tell me more about|describe|info on|and)\s*《[^》]+》\s*[?？.!]*\s*$|^\s*《[^》]+》\s*(?:\?|？)?\s*$`)

// IsEnglishWhatIs 英文“它是什么”（指代已解析成《X》）
func IsEnglishWhatIs(rewritten string) bool { return reEnWhatIs.MatchString(rewritten) }

// enStop 英文虚词：关键词兜底不拿它们去匹配（原来 my/one/about 匹配到不相干的站）
var enStop = map[string]bool{}

func init() {
	for _, w := range strings.Fields("a an the my our your me i you we it its is are was be do does did have has what which who how about of on in at to for and or with from by this that these those one ones second first third last next please show list give find tell all any some site sites website websites tool tools app apps link links can could would should will more info") {
		enStop[w] = true
	}
}

// IsEnglishNoise 英文 token 是否该在兜底匹配里忽略
func IsEnglishNoise(tok string) bool {
	if !asciiLetters(tok) {
		return false
	}
	return enStop[strings.ToLower(tok)] || len(tok) < 3
}

var (
	reConfirmWord = regexp.MustCompile(`^(?:好的?|行|可以|嗯+|是的|ok|OK|Ok|yes|Yes)?[，,。 ]*(?:我)?(?:确认|确定|同意|执行|就这样|没问题|confirm|go ahead|do it)(?:吧|了|执行|删除|添加|移动|修改|一下)?[。！!～~ ]*$`)
)

// IsConfirmPhrase 「好的确认」「确认删除」「确定」：文字确认不会执行任何改动
func IsConfirmPhrase(text string) bool { return reConfirmWord.MatchString(strings.TrimSpace(text)) }

// PendingProposalOf 上一条助手消息带的、仍待确认的卡
func PendingProposalOf(db *gorm.DB, st ConvState, userID int) bool {
	if st.LastProposalID == "" || db == nil {
		return false
	}
	p := GetProposal(db, st.LastProposalID, userID)
	return p != nil && p.Status == "pending"
}

// ConfirmPhraseReply 文字确认的回答（不搜索、不调模型）
func ConfirmPhraseReply(pending bool) string {
	if pending {
		return "请点卡片上的「确认」按钮执行（可以先取消勾选不想要的条目）。用文字回复“确认”不会执行任何改动。"
	}
	return "现在没有待确认的改动。要改什么直接说，比如「删除 某站」「把 某站 移到 某分组」，我会先出一张确认卡，点卡片上的「确认」才会执行。"
}
