package aichat

// v3.5 会话状态：从最近的助手消息 meta 里取“上一轮的问题 / 没答完的问题 / 等用户选择的事 / 每个类别最近列出的名单”。
// 全在服务端，不靠模型记忆。

import (
	"encoding/json"

	"sun-panel/models"

	"gorm.io/gorm"
)

// PendingDup 添加时网址已收藏、名字不同：等用户选“移过去 / 把原来那个改名”
type PendingDup struct {
	ItemID      int    `json:"itemId"`
	URL         string `json:"url"`
	NewTitle    string `json:"newTitle,omitempty"`
	TargetGroup int    `json:"targetGroup,omitempty"`
}

// PendingAdd 添加时没说放哪个分组：等用户给分组
type PendingAdd struct {
	URL   string `json:"url"`
	Title string `json:"title,omitempty"`
}

// ConvState 本会话最近的上下文
type ConvState struct {
	LastUser   string
	LastIntent string
	Pending    string
	PendingDup *PendingDup
	PendingAdd *PendingAdd
	// LastTopic 上一条助手消息的话题 key（例如 linkcheck：上一轮是死链报告，追问时按检测数据回答）
	LastTopic string
	// LastProposalID 上一条助手消息出的卡（“好的确认”时提示去点卡片上的按钮）
	LastProposalID string
	// LastSingle 最近 4 条助手消息里，最近一条只提到一个站的那条（“刚才那个”）
	LastSingle []MetaSite
	// TopicLists 每个类别最近一次列出的名单（“回到刚才修图的”）
	TopicLists map[string][]MetaSite
}

// LoadConvState 读最近 24 条消息
func LoadConvState(db *gorm.DB, sessionID string) ConvState {
	st := ConvState{TopicLists: map[string][]MetaSite{}}
	if db == nil || sessionID == "" {
		return st
	}
	var rows []models.AiMessage
	if db.Where("session_id = ?", sessionID).Order("id DESC").Limit(24).Find(&rows).Error != nil {
		return st
	}
	assistants := 0
	firstAssistant := true
	for _, row := range rows {
		if row.Role == "user" {
			if st.LastUser == "" {
				st.LastUser = row.Content
			}
			continue
		}
		if row.Role != "assistant" {
			continue
		}
		assistants++
		var m TurnMeta
		if row.Meta != "" {
			_ = json.Unmarshal([]byte(row.Meta), &m)
		}
		if firstAssistant {
			firstAssistant = false
			st.LastIntent = m.Intent
			st.Pending = m.Pending
			st.PendingDup = m.PendingDup
			st.PendingAdd = m.PendingAdd
			st.LastProposalID = m.ProposalID
			st.LastTopic = m.Topic
		}
		l := m.Listed
		if len(l) == 0 {
			l = m.Sites
		}
		if st.LastSingle == nil && assistants <= 4 && len(l) == 1 {
			st.LastSingle = l
		}
		if m.Topic != "" && len(l) > 0 {
			if _, ok := st.TopicLists[m.Topic]; !ok {
				st.TopicLists[m.Topic] = l
			}
		}
	}
	if st.LastIntent == "" {
		st.LastIntent = st.LastUser
	}
	return st
}
