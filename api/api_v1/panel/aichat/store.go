package aichat

// 会话、提议、偏好、trace、限流（对应 CF 版 store.ts）。表见 models/aiV3.go。

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"net/url"
	"regexp"
	"strings"

	"sun-panel/models"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// RateLimited 对话限流：复用 trace 表计数，一个窗口内超过 limit 次就拒绝。
func RateLimited(db *gorm.DB, actor string, limit int, windowSec int) bool {
	var n int64
	db.Model(&models.AiTrace{}).Where("actor = ? AND created_at > ?", actor, nowMs()-int64(windowSec)*1000).Count(&n)
	return n >= int64(limit)
}

var reSessionID = regexp.MustCompile(`^s_[a-z0-9]{6,20}$`)

// EnsureSession 会话只能被同一个 actor 续用；否则新开。
func EnsureSession(db *gorm.DB, sessionID string, userID int, actor string) (string, error) {
	if reSessionID.MatchString(sessionID) {
		var s models.AiSession
		if db.Where("id = ? AND user_id = ?", sessionID, userID).Limit(1).Find(&s).Error == nil && s.ID != "" && s.Actor == actor {
			return sessionID, nil
		}
	}
	id := NewID("s_")
	t := nowMs()
	err := db.Create(&models.AiSession{ID: id, UserId: uint(userID), Actor: actor, CreatedAt: t, UpdatedAt: t}).Error
	return id, err
}

type MetaSite struct {
	ID    int    `json:"id"`
	Title string `json:"title"`
}

type TurnMeta struct {
	Sites      []MetaSite `json:"sites,omitempty"`
	ProposalID string     `json:"proposalId,omitempty"`
	// Listed 回答里按顺序列出的面板站（“第一个/它/这些”由服务端按它解析，v3.4）
	Listed []MetaSite `json:"listed,omitempty"`
	// Stopped 用户中途点了停止（保存的是已生成的部分）
	Stopped bool `json:"stopped,omitempty"`
	// v3.5：本轮实际处理的问题（纠错/纠正/继续之后的说法），纠正时以它为“上一轮的问题”
	Intent string `json:"intent,omitempty"`
	// v3.5：本轮列举的类别 key（“回到刚才修图的，第一个是啥”）
	Topic string `json:"topic,omitempty"`
	// v3.5：本轮没答完（超时/截断/兜底），“继续”按它重跑
	Pending string `json:"pending,omitempty"`
	// v3.5：等用户选择的事（网址已收藏 / 没说分组）
	PendingDup *PendingDup `json:"pendingDup,omitempty"`
	PendingAdd *PendingAdd `json:"pendingAdd,omitempty"`
	// ForeignList 这一轮列出的是新闻/联网结果（不是面板站）：之后的「第 N 个」不再往回找面板列表（v3.4.1）
	ForeignList bool `json:"foreignList,omitempty"`
}

func SaveTurn(db *gorm.DB, sessionID, userText, reply string, meta TurnMeta) error {
	t := nowMs()
	mj, _ := json.Marshal(meta)
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&models.AiMessage{SessionId: sessionID, Role: "user", Content: userText, CreatedAt: t}).Error; err != nil {
			return err
		}
		if err := tx.Create(&models.AiMessage{SessionId: sessionID, Role: "assistant", Content: reply, Meta: string(mj), CreatedAt: t + 1}).Error; err != nil {
			return err
		}
		return tx.Model(&models.AiSession{}).Where("id = ?", sessionID).Update("updated_at", t).Error
	})
}

var statusText = map[string]string{
	"pending": "待用户确认", "executing": "执行中", "done": "已执行", "partial": "部分执行", "failed": "执行失败", "cancelled": "用户已取消",
}

// LoadHistory 取最近 N 条，助手消息后附〔备注〕：本轮展示的站、提议及其最新状态。这样“刚才那个”由服务端记住。
func LoadHistory(db *gorm.DB, sessionID string, maxMessages int) []ChatMsg {
	if maxMessages <= 0 {
		maxMessages = 16
	}
	var rows []models.AiMessage
	db.Where("session_id = ?", sessionID).Order("id DESC").Limit(maxMessages).Find(&rows)
	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	for len(rows) > 0 && rows[0].Role != "user" {
		rows = rows[1:]
	}
	var pids []string
	metas := make([]TurnMeta, len(rows))
	for i, r := range rows {
		if r.Role == "assistant" && r.Meta != "" {
			_ = json.Unmarshal([]byte(r.Meta), &metas[i])
			if metas[i].ProposalID != "" {
				pids = append(pids, metas[i].ProposalID)
			}
		}
	}
	props := map[string]models.AiProposal{}
	if len(pids) > 0 {
		var ps []models.AiProposal
		db.Where("id IN ?", pids).Find(&ps)
		for _, p := range ps {
			props[p.ID] = p
		}
	}
	lastAssistant := -1
	for i, r := range rows {
		if r.Role == "assistant" {
			lastAssistant = i
		}
	}
	out := make([]ChatMsg, 0, len(rows))
	for i, r := range rows {
		if r.Role != "assistant" {
			out = append(out, ChatMsg{Role: "user", Content: r.Content})
			continue
		}
		var notes []string
		if len(metas[i].Sites) > 0 {
			parts := make([]string, len(metas[i].Sites))
			for k, s := range metas[i].Sites {
				parts[k] = fmt.Sprintf("%d.[id=%d]%s", k+1, s.ID, s.Title)
			}
			notes = append(notes, "展示的站："+strings.Join(parts, " "))
		}
		if p, ok := props[metas[i].ProposalID]; ok && metas[i].ProposalID != "" {
			st := statusText[p.Status]
			if st == "" {
				st = p.Status
			}
			res := ""
			if p.Results != "" {
				res = "，结果：" + summarizeResults(p.Results)
			}
			notes = append(notes, fmt.Sprintf("提议「%s」%s%s", p.Summary, st, res))
		}
		c := compactHistoryReply(r.Content, i == lastAssistant)
		if len(notes) > 0 {
			c += "\n〔备注：" + strings.Join(notes, "；") + "〕"
		}
		out = append(out, ChatMsg{Role: "assistant", Content: c})
	}
	return out
}

type SessionMsg struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	Meta    any    `json:"meta"`
}

func SessionMessages(db *gorm.DB, sessionID string, userID int, actor string) []SessionMsg {
	var s models.AiSession
	if db.Where("id = ? AND user_id = ?", sessionID, userID).Limit(1).Find(&s).Error != nil || s.ID == "" || s.Actor != actor {
		return nil
	}
	var rows []models.AiMessage
	db.Where("session_id = ?", sessionID).Order("id DESC").Limit(40).Find(&rows)
	out := make([]SessionMsg, 0, len(rows))
	for i := len(rows) - 1; i >= 0; i-- {
		meta := safeJSON(rows[i].Meta)
		// 带上确认卡当前状态，刷新后前端据此把已处理的卡显示为已完成/已取消，不再给“确认”（QA #6）
		if mm, ok := meta.(map[string]any); ok {
			if pid, _ := mm["proposalId"].(string); pid != "" {
				if p := GetProposal(db, pid, userID); p != nil {
					// 停在“执行中”的先按数据库核对，全部生效就记 done（QA r3 #4：刷新后卡变回待确认）
					p = ReconcileProposal(db, p, userID)
					mm["proposalStatus"] = p.Status
					// 执行中超过 20 秒且还有没生效的条目：前端显示“未完成，可重新确认”（不是 pending）
					mm["proposalRetry"] = ProposalRetryable(p)
					// 每条的执行结果：另一个标签页确认的、或刷新后，都能显示 ✓/✗（QA r4 D-6b）
					if rs := storedResults(db, pid, userID); len(rs) > 0 {
						mm["proposalResults"] = rs
					}
					// v3.4：带上整张卡，前端本地缓存丢了（刷新、换标签页、清缓存、从历史打开）也能把卡原样恢复，
					// 并显示最终状态（已执行/已取消/部分成功），不会复活成可点的「确认」
					pp := publicProposal(p)
					mm["proposal"] = pp
				}
			}
		}
		out = append(out, SessionMsg{Role: rows[i].Role, Content: rows[i].Content, Meta: meta})
	}
	return out
}

// ---------- 提议 ----------

func CreateProposal(db *gorm.DB, sessionID string, userID int, summary string, changes []Change) (*Proposal, error) {
	id := NewID("p_")
	cj, _ := json.Marshal(changes)
	t := nowMs()
	err := db.Create(&models.AiProposal{ID: id, SessionId: sessionID, UserId: uint(userID), Summary: summary, Changes: string(cj), Status: "pending", CreatedAt: t, UpdatedAt: t}).Error
	if err != nil {
		return nil, err
	}
	return &Proposal{ID: id, SessionID: sessionID, Summary: summary, Changes: changes, Status: "pending"}, nil
}

// GetProposal 只能取到自己的提议（user_id 必须匹配）。
func GetProposal(db *gorm.DB, id string, userID int) *Proposal {
	var r models.AiProposal
	if db.Where("id = ? AND user_id = ?", id, userID).Limit(1).Find(&r).Error != nil || r.ID == "" {
		return nil
	}
	var ch []Change
	_ = json.Unmarshal([]byte(r.Changes), &ch)
	if ch == nil {
		ch = []Change{}
	}
	return &Proposal{ID: r.ID, SessionID: r.SessionId, Summary: r.Summary, Changes: ch, Status: r.Status, UpdatedAt: int64(r.UpdatedAt)}
}

// ErrClaimLost 另一个窗口/标签页已经抢先确认了这张卡（QA r2 #8）
type ErrClaimLost struct{ Status string }

func (e ErrClaimLost) Error() string {
	switch e.Status {
	case "executing":
		return "这张确认卡已经处理过了：刚在另一个窗口（或刚才）确认，正在执行；请稍候刷新查看结果，20 秒后仍未完成可以再点一次"
	case "done":
		return "这张确认卡已经处理过了（已执行完成），刷新即可看到结果"
	case "partial":
		return "这张确认卡已经处理过了（部分成功），刷新即可看到结果"
	case "failed":
		return "这张确认卡已经处理过了（执行失败）；如需重试，请重新让 AI 出一张卡"
	case "cancelled":
		return "这张确认卡已经处理过了（已取消）"
	}
	return "这张确认卡已经处理过了"
}

// ClaimProposal 原子地把卡从 pending（或超过 reclaimAfterMs 没回报结果的 executing）改成 executing。
// 两个标签页同时点确认时只有一个能成功，另一个拿到 ErrClaimLost（QA r2 #8）。
func ClaimProposal(db *gorm.DB, id string, userID int, reclaimAfterMs int64) error {
	now := nowMs()
	res := db.Model(&models.AiProposal{}).
		Where("id = ? AND user_id = ? AND (status = ? OR (status = ? AND updated_at < ?))", id, userID, "pending", "executing", now-reclaimAfterMs).
		Updates(map[string]any{"status": "executing", "updated_at": now})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 1 {
		return nil
	}
	st := "unknown"
	if p := GetProposal(db, id, userID); p != nil {
		st = p.Status
	}
	return ErrClaimLost{Status: st}
}

// SetProposalStatus 无条件改状态（只剩测试/工具用；业务路径用 SetProposalStatusGuarded）。不允许改回 pending。
func SetProposalStatus(db *gorm.DB, id, status string, results any) error {
	if status == "pending" {
		return fmt.Errorf("确认卡不能回到待确认状态")
	}
	up := map[string]any{"status": status, "updated_at": nowMs()}
	if results != nil {
		b, _ := json.Marshal(results)
		up["results"] = string(b)
	}
	return db.Model(&models.AiProposal{}).Where("id = ?", id).Updates(up).Error
}

func summarizeResults(raw string) string {
	var r []map[string]any
	if json.Unmarshal([]byte(raw), &r) != nil {
		return ""
	}
	ok := 0
	var bad []string
	nbad := 0
	undone := false
	for _, x := range r {
		if truthy(x["ok"]) {
			ok++
		} else {
			nbad++
			if e := str(x["error"]); e != "" && len(bad) < 3 {
				bad = append(bad, e)
			}
		}
		if truthy(x["undone"]) {
			undone = true
		}
	}
	s := fmt.Sprintf("成功 %d 条", ok)
	if nbad > 0 {
		s += fmt.Sprintf("，失败 %d 条（%s）", nbad, strings.Join(bad, "；"))
	}
	if undone {
		s += "，用户已撤销"
	}
	return s
}

// ---------- 偏好 ----------

func ListPrefs(db *gorm.DB, userID int) []Pref {
	var rows []models.AiPref
	db.Where("user_id = ?", userID).Order("updated_at DESC").Limit(20).Find(&rows)
	out := make([]Pref, 0, len(rows))
	for _, r := range rows {
		out = append(out, Pref{K: r.K, V: r.V})
	}
	return out
}

func SetPref(db *gorm.DB, userID int, k, v string) error {
	if v == "" {
		return db.Where("user_id = ? AND k = ?", userID, k).Delete(&models.AiPref{}).Error
	}
	return db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}, {Name: "k"}},
		DoUpdates: clause.AssignmentColumns([]string{"v", "updated_at"}),
	}).Create(&models.AiPref{UserId: uint(userID), K: k, V: v, UpdatedAt: nowMs()}).Error
}

// ---------- trace ----------

type TraceEntry struct {
	Name string `json:"name"`
	Args string `json:"args"`
	OK   bool   `json:"ok"`
	Ms   int64  `json:"ms"`
}

func WriteTrace(db *gorm.DB, actor string, userID int, sessionID, userText string, tools []TraceEntry, reply string, ms int64, errMsg string) {
	tj, _ := json.Marshal(tools)
	db.Create(&models.AiTrace{Actor: actor, UserId: uint(userID), SessionId: sessionID, UserText: runeSlice(userText, 500),
		Tools: string(tj), Reply: runeSlice(reply, 2000), Ms: ms, Error: errMsg, CreatedAt: nowMs()})
	if rand.Float64() < 0.02 {
		db.Where("created_at < ?", nowMs()-30*86400_000).Delete(&models.AiTrace{})
	}
}

var (
	reMdLinkHist = regexp.MustCompile(`\[([^\]\n]{1,120})\]\((https?://[^\s)]+)\)`)
	reHistNote   = regexp.MustCompile(`(?s)（后半段没完成：.*?）|（注意：.*?）`)
)

// 历史里助手回答的长度上限（字）：最近一条留多一点（“其中哪个是国产的”要靠它），更早的只留开头
const (
	HistLastReplyRunes  = 1500
	HistOlderReplyRunes = 400
)

// compactHistoryReply 压缩历史里的助手回答（QA r2 #1：跟进问题把上一轮整张清单原样带上，Gemma 处理太慢超时）。
// [站名](网址) → 站名（域名）；去掉系统追加的提示；按上限截断。站的 id 在〔备注〕里，模型不需要完整网址。
func compactHistoryReply(content string, last bool) string {
	c := reMdLinkHist.ReplaceAllStringFunc(content, func(m string) string {
		sm := reMdLinkHist.FindStringSubmatch(m)
		host := sm[2]
		if u, err := url.Parse(sm[2]); err == nil && u.Host != "" {
			host = strings.TrimPrefix(u.Hostname(), "www.")
		}
		return sm[1] + "（" + host + "）"
	})
	c = strings.TrimSpace(reHistNote.ReplaceAllString(c, ""))
	max := HistOlderReplyRunes
	if last {
		max = HistLastReplyRunes
	}
	if runeLen(c) > max {
		c = runeSlice(c, max) + "…（已截断）"
	}
	return c
}
