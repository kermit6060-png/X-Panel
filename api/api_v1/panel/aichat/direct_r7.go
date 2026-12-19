package aichat

import (
	"encoding/json"
	"regexp"
	"strings"

	"sun-panel/models"

	"gorm.io/gorm"
)

// v3.4.1：停止/纠正只认“整句就是这个意思”的短句。
// 原来按“包含”判断：「不对，我说的是 B」「算了，删除 A」「停车场网站有哪些」都被当成“停下”，用户的纠正被吞掉。
var stopWords = map[string]bool{
	"不要测了": true, "不要你测": true, "别测": true, "别测了": true, "不用测": true, "不用测了": true,
	"停": true, "停止": true, "停下": true, "停一下": true, "先停": true, "先停一下": true,
	"算了": true, "是我记错": true, "记错组了": true, "是我记错组了": true, "我记错组了": true, "你不明白": true, "是我记错了": true, "记错了": true, "我记错了": true, "人不明白": true,
	"不是这个": true, "不对": true, "取消": true, "取消吧": true, "先这样": true, "不用了": true, "不要了": true, "不弄了": true,
}

var reStopFill = regexp.MustCompile(`^(?:那|好|哦|嗯|呃)+|[吧了啦啊呀哈吗呢嘛。！!？?.\s]+$`)
var reStopSplit = regexp.MustCompile(`[，,。！!？?；;\s]+`)

// IsStopOrCorrection 整句只是“停/算了/不对/是我记错了，人不明白吗”：服务端直接收尾，不让模型续编任务。
// 每个分句都得是停止/纠正短语；带了新内容（「不对，我说的是 B」）的不算，交给 SplitCorrection。
func IsStopOrCorrection(text string) bool {
	t := NormalizeIntentText(text)
	if t == "" || runeLen(t) > 24 {
		return false
	}
	n := 0
	for _, c := range reStopSplit.Split(t, -1) {
		if c == "" {
			continue
		}
		c2 := reStopFill.ReplaceAllString(c, "")
		if !(stopWords[c] || stopWords[c2] || stopWords[c2+"了"]) {
			return false
		}
		n++
	}
	return n > 0
}

var (
	reCorrLead  = regexp.MustCompile(`^(?:不对|不是这个|不是|错了|搞错了|弄错了|说错了|算了|是我记错了|我记错了|记错了|不好意思|抱歉)(?:啊|呀|了)?[，,。.！!；;\s]+`)
	reCorrSayR7 = regexp.MustCompile(`^(?:我)?(?:说的是|要的是|指的是|想说的是|应该是|换成|改成|是)\s*`)
)

// SplitCorrection 「不对，我说的是 B」「算了，删除 A」：去掉纠正的开头，后半句当作新的请求处理。
func SplitCorrection(text string) (rest string, ok bool) {
	t := strings.TrimSpace(text)
	loc := reCorrLead.FindStringIndex(t)
	if loc == nil {
		return text, false
	}
	rest = strings.TrimSpace(t[loc[1]:])
	return rest, rest != ""
}

// RetargetLastProposal 纠正只给了站名（「不对，我说的是 B」）：上一张卡是删除/移动时，按同样的操作换成 B。
// 返回改写后的指令（交给 DirectWrite）和要作废的旧卡 id。旧卡已执行/已取消、或 B 对不上唯一的站时返回空。
func RetargetLastProposal(db *gorm.DB, sessionID string, userID int, d *PanelData, rest string) (cmd string, oldID string) {
	if db == nil || d == nil || sessionID == "" {
		return "", ""
	}
	// 本身就是完整指令（「删除 B」「把 B 移到 X」）就不用改写
	if reDirectDelete.MatchString(rest) || reDirectDelete2.MatchString(rest) || reDirectMove.MatchString(rest) {
		return "", ""
	}
	names := reNameSplit.Split(cleanName(reCorrSayR7.ReplaceAllString(strings.TrimSpace(rest), "")), -1)
	var titles []string
	for _, n := range names {
		it, ok := findItemByName(d, cleanName(n))
		if !ok {
			return "", ""
		}
		titles = append(titles, it.Title)
	}
	if len(titles) == 0 {
		return "", ""
	}
	var row models.AiMessage
	if db.Where("session_id = ? AND role = ?", sessionID, "assistant").Order("id DESC").Limit(1).Find(&row).Error != nil || row.ID == 0 {
		return "", ""
	}
	var m TurnMeta
	if json.Unmarshal([]byte(row.Meta), &m) != nil || m.ProposalID == "" {
		return "", ""
	}
	p := GetProposal(db, m.ProposalID, userID)
	if p == nil || p.Status != "pending" || len(p.Changes) == 0 {
		return "", ""
	}
	op, gid := p.Changes[0].Op, p.Changes[0].GroupID
	for _, c := range p.Changes {
		if c.Op != op || (op == "move" && c.GroupID != gid) {
			return "", ""
		}
	}
	switch op {
	case "delete":
		return "删除 " + strings.Join(titles, "、"), p.ID
	case "move":
		if g := d.GroupNames[gid]; g != "" {
			return "把 " + strings.Join(titles, "、") + " 移到 " + g, p.ID
		}
	}
	return "", ""
}

var reHealthNotMe = regexp.MustCompile(`网站|站点|推荐|预约|有哪些|哪些|医院|机构|哪里|在哪|哪家`)

func IsHealthIntent(text string) bool {
	t := NormalizeIntentText(text)
	// 「有哪些体检预约网站」「健康检查网站推荐」是在找站，不是要面板体检（v3.4.1）
	if reHealthNotMe.MatchString(t) {
		return false
	}
	for _, k := range []string{"健康报告", "体检", "收藏体检", "面板健康", "健康检查"} {
		if strings.Contains(t, k) {
			return true
		}
	}
	return false
}

// 短回复：没上下文时不掉进模型报错；「好」不等于确认执行（写操作只能点确认卡）
func IsShortAffirm(text string) bool {
	t := NormalizeIntentText(text)
	t = strings.Trim(t, "。！!？? ")
	switch t {
	case "好", "好的", "好啊", "嗯", "嗯嗯", "行", "可以", "继续", "接着", "ok", "OK":
		return true
	}
	return false
}
