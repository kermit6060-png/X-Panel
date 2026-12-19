package aichat

// v3.4 对话历史：「新对话」不再丢掉旧对话。会话本来就存在服务端（ai_session / ai_message），
// 这里补“列出我的会话”和“删除一个会话”两个接口；前端的历史列表从这里读，点开再用 /panel/ai/session/:id 取消息。
// 访客没有历史列表（同一出口 IP 的访客共用 actor，列出来会互相看见）。

import (
	"strings"
	"time"

	"sun-panel/models"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// SessionBrief 历史列表一行
type SessionBrief struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	UpdatedAt int64  `json:"updatedAt"`
	Count     int    `json:"count"`
}

// SessionRetention 对话历史保留时长：30 天没有新消息的会话由管家清掉（与回收站一致）
const SessionRetention = 30 * 24 * time.Hour

func sessionCutoff() int64 { return nowMs() - SessionRetention.Milliseconds() }

// ListSessions 本人（同一 actor）最近的会话，按最近活动倒序；没有消息的空会话、超过保留期的会话不列。
// v3.4.2：原来每个会话各查两次库（标题、条数），列 30 个要 60 多次查询；现在固定 3 次。
func ListSessions(db *gorm.DB, userID int, actor string, limit int) []SessionBrief {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	var ss []models.AiSession
	db.Where("user_id = ? AND actor = ? AND updated_at >= ?", userID, actor, sessionCutoff()).
		Order("updated_at DESC").Limit(limit * 2).Find(&ss)
	out := []SessionBrief{}
	if len(ss) == 0 {
		return out
	}
	ids := make([]string, len(ss))
	for i, s := range ss {
		ids[i] = s.ID
	}
	// 每个会话的条数
	type cnt struct {
		SessionId string
		N         int
	}
	var cs []cnt
	db.Model(&models.AiMessage{}).Select("session_id, COUNT(*) AS n").Where("session_id IN ?", ids).Group("session_id").Scan(&cs)
	counts := make(map[string]int, len(cs))
	for _, c := range cs {
		counts[c.SessionId] = c.N
	}
	// 每个会话的第一条用户消息（标题）
	var firstIDs []uint
	db.Model(&models.AiMessage{}).Select("MIN(id)").Where("session_id IN ? AND role = ?", ids, "user").Group("session_id").Scan(&firstIDs)
	titles := make(map[string]string, len(firstIDs))
	if len(firstIDs) > 0 {
		var firsts []models.AiMessage
		db.Select("id, session_id, content").Where("id IN ?", firstIDs).Find(&firsts)
		for _, m := range firsts {
			titles[m.SessionId] = m.Content
		}
	}
	for _, s := range ss {
		first, ok := titles[s.ID]
		if !ok {
			continue
		}
		title := strings.TrimSpace(reSpaces.ReplaceAllString(first, " "))
		out = append(out, SessionBrief{ID: s.ID, Title: runeSlice(title, 30), UpdatedAt: s.UpdatedAt, Count: counts[s.ID]})
		if len(out) >= limit {
			break
		}
	}
	return out
}

// PurgeSessions 删除超过保留期的会话及其消息（确认卡记录保留，和手动删除会话一致）。
// 分批删，避免 SQLite 一次锁太久；返回删掉的会话数。
func PurgeSessions(db *gorm.DB) int {
	cutoff := sessionCutoff()
	total := 0
	for round := 0; round < 50; round++ {
		var ids []string
		db.Model(&models.AiSession{}).Where("updated_at < ?", cutoff).Order("updated_at ASC").Limit(200).Pluck("id", &ids)
		if len(ids) == 0 {
			break
		}
		err := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Where("session_id IN ?", ids).Delete(&models.AiMessage{}).Error; err != nil {
				return err
			}
			return tx.Where("id IN ?", ids).Delete(&models.AiSession{}).Error
		})
		if err != nil {
			break
		}
		total += len(ids)
		if len(ids) < 200 {
			break
		}
	}
	return total
}

// DeleteSession 删除本人的一个会话（消息一并删除；确认卡记录保留，不影响已执行的改动）
func DeleteSession(db *gorm.DB, sessionID string, userID int, actor string) bool {
	var s models.AiSession
	if db.Where("id = ? AND user_id = ?", sessionID, userID).Limit(1).Find(&s).Error != nil || s.ID == "" || s.Actor != actor {
		return false
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("session_id = ?", sessionID).Delete(&models.AiMessage{}).Error; err != nil {
			return err
		}
		return tx.Where("id = ?", sessionID).Delete(&models.AiSession{}).Error
	}) == nil
}

// MsgLoginRequired 需要登录的接口给访客/未登录的统一回答
const MsgLoginRequired = "请先登录"

// Sessions GET /panel/ai/sessions
func (h *Handlers) Sessions(c *gin.Context) {
	if !h.ready(c) {
		return
	}
	who := h.Deps.Who(c)
	// v3.5 #24：未登录 / 访客一律要求登录（原来回 code 0 + 空列表）
	if who.Guest || who.UserID <= 0 {
		Fail(c, MsgLoginRequired)
		return
	}
	c.Header("Cache-Control", "no-store")
	OK(c, gin.H{"sessions": ListSessions(h.Deps.DB(), who.UserID, who.Actor(), 30)})
}

// SessionDelete POST /panel/ai/session/:id/delete
func (h *Handlers) SessionDelete(c *gin.Context) {
	if !h.ready(c) {
		return
	}
	who := h.Deps.Who(c)
	if who.Guest || who.UserID <= 0 {
		Fail(c, MsgLoginRequired)
		return
	}
	if !DeleteSession(h.Deps.DB(), c.Param("id"), who.UserID, who.Actor()) {
		Fail(c, "会话不存在")
		return
	}
	OK(c, nil)
}
