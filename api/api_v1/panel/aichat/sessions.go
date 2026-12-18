package aichat

// v3.4 对话历史：「新对话」不再丢掉旧对话。会话本来就存在服务端（ai_session / ai_message），
// 这里补“列出我的会话”和“删除一个会话”两个接口；前端的历史列表从这里读，点开再用 /panel/ai/session/:id 取消息。
// 访客没有历史列表（同一出口 IP 的访客共用 actor，列出来会互相看见）。

import (
	"strings"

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

// ListSessions 本人（同一 actor）最近的会话，按最近活动倒序；没有消息的空会话不列
func ListSessions(db *gorm.DB, userID int, actor string, limit int) []SessionBrief {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	var ss []models.AiSession
	db.Where("user_id = ? AND actor = ?", userID, actor).Order("updated_at DESC").Limit(limit * 2).Find(&ss)
	out := []SessionBrief{}
	for _, s := range ss {
		var first models.AiMessage
		db.Where("session_id = ? AND role = ?", s.ID, "user").Order("id ASC").Limit(1).Find(&first)
		if first.ID == 0 {
			continue
		}
		var n int64
		db.Model(&models.AiMessage{}).Where("session_id = ?", s.ID).Count(&n)
		title := strings.TrimSpace(reSpaces.ReplaceAllString(first.Content, " "))
		out = append(out, SessionBrief{ID: s.ID, Title: runeSlice(title, 30), UpdatedAt: s.UpdatedAt, Count: int(n)})
		if len(out) >= limit {
			break
		}
	}
	return out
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

// Sessions GET /panel/ai/sessions
func (h *Handlers) Sessions(c *gin.Context) {
	if !h.ready(c) {
		return
	}
	who := h.Deps.Who(c)
	if who.Guest || who.UserID <= 0 {
		OK(c, gin.H{"sessions": []SessionBrief{}})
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
		Fail(c, "访客没有对话历史")
		return
	}
	if !DeleteSession(h.Deps.DB(), c.Param("id"), who.UserID, who.Actor()) {
		Fail(c, "会话不存在")
		return
	}
	OK(c, nil)
}
