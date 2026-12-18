package models

import "gorm.io/gorm"

// ---------------------------------------------------------------------------
// v3.3 AI 对话 + smart（命令面板 / 后台管家）用到的表。
// 与 π-Panel（CF 版）migrations/0100_ai_chat.sql、0101_smart.sql、0102_rate.sql 一一对应。
// 时间字段一律是毫秒时间戳（int64），与 CF 版保持一致。
// 每个模型都显式给出 TableName，不依赖全局命名策略。
// ---------------------------------------------------------------------------

// AiSession 服务端会话。actor = user:<id> 或 guest:<ip>，访客之间、访客与主人之间互相读不到。
type AiSession struct {
	ID        string `gorm:"primaryKey;type:varchar(32)" json:"id"`
	UserId    uint   `gorm:"index;not null" json:"userId"`
	Actor     string `gorm:"type:varchar(80);not null" json:"actor"`
	CreatedAt int64  `gorm:"autoCreateTime:milli" json:"createdAt"`
	UpdatedAt int64  `gorm:"autoUpdateTime:milli" json:"updatedAt"`
}

func (AiSession) TableName() string { return "ai_session" }

// AiMessage 会话消息。meta = {"sites":[{id,title}],"proposalId":"p_x"}
type AiMessage struct {
	ID        uint   `gorm:"primaryKey;autoIncrement" json:"id"`
	SessionId string `gorm:"type:varchar(32);index:idx_ai_message_session;not null" json:"sessionId"`
	Role      string `gorm:"type:varchar(16);not null" json:"role"`
	Content   string `gorm:"type:text;not null" json:"content"`
	Meta      string `gorm:"type:text" json:"meta"`
	CreatedAt int64  `gorm:"autoCreateTime:milli" json:"createdAt"`
}

func (AiMessage) TableName() string { return "ai_message" }

// AiProposal 确认卡。changes 是已校验的 Change[]（含改动前快照）。
type AiProposal struct {
	ID        string `gorm:"primaryKey;type:varchar(32)" json:"id"`
	SessionId string `gorm:"type:varchar(32);index" json:"sessionId"`
	UserId    uint   `gorm:"index;not null" json:"userId"`
	Summary   string `gorm:"type:varchar(255);not null" json:"summary"`
	Changes   string `gorm:"type:text;not null" json:"changes"`
	Status    string `gorm:"type:varchar(16);not null" json:"status"` // pending/executing/done/partial/failed/cancelled
	Results   string `gorm:"type:text" json:"results"`
	CreatedAt int64  `gorm:"autoCreateTime:milli" json:"createdAt"`
	UpdatedAt int64  `gorm:"autoUpdateTime:milli" json:"updatedAt"`
}

func (AiProposal) TableName() string { return "ai_proposal" }

// AiPref 用户的长期偏好（remember 工具写入）。
type AiPref struct {
	UserId    uint   `gorm:"primaryKey;autoIncrement:false" json:"userId"`
	K         string `gorm:"primaryKey;type:varchar(64)" json:"k"`
	V         string `gorm:"type:varchar(400);not null" json:"v"`
	UpdatedAt int64  `gorm:"autoUpdateTime:milli" json:"updatedAt"`
}

func (AiPref) TableName() string { return "ai_pref" }

// AiTrace 每轮对话的工具轨迹；同时用作对话限流计数。
type AiTrace struct {
	ID        uint   `gorm:"primaryKey;autoIncrement" json:"id"`
	Actor     string `gorm:"type:varchar(80);index:idx_ai_trace_actor,priority:1;not null" json:"actor"`
	UserId    uint   `json:"userId"`
	SessionId string `gorm:"type:varchar(32)" json:"sessionId"`
	UserText  string `gorm:"type:text" json:"userText"`
	Tools     string `gorm:"type:text" json:"tools"`
	Reply     string `gorm:"type:text" json:"reply"`
	Ms        int64  `json:"ms"`
	Error     string `gorm:"type:text" json:"error"`
	CreatedAt int64  `gorm:"index:idx_ai_trace_actor,priority:2;autoCreateTime:milli" json:"createdAt"`
}

func (AiTrace) TableName() string { return "ai_trace" }

// ItemUsage 点击统计：按小时、工作日/周末分桶，用于“此刻常用”。
type ItemUsage struct {
	UserId  uint  `gorm:"primaryKey;autoIncrement:false;index:idx_item_usage_user,priority:1" json:"userId"`
	ItemId  int   `gorm:"primaryKey;autoIncrement:false" json:"itemId"`
	Hour    int   `gorm:"primaryKey;autoIncrement:false" json:"hour"`
	Weekend int   `gorm:"primaryKey;autoIncrement:false" json:"weekend"`
	Count   int64 `gorm:"not null;default:0" json:"count"`
	LastAt  int64 `gorm:"not null;index:idx_item_usage_user,priority:2" json:"lastAt"`
}

func (ItemUsage) TableName() string { return "item_usage" }

// ItemHealth 链接健康：连续失败两次才算死链。
type ItemHealth struct {
	UserId    uint   `gorm:"primaryKey;autoIncrement:false" json:"userId"`
	ItemId    int    `gorm:"primaryKey;autoIncrement:false" json:"itemId"`
	Url       string `gorm:"type:varchar(1000);not null" json:"url"`
	Status    int    `gorm:"not null;default:0" json:"status"`
	FailCount int    `gorm:"not null;default:0" json:"failCount"`
	Error     string `gorm:"type:varchar(255)" json:"error"`
	CheckedAt int64  `gorm:"not null" json:"checkedAt"`
}

func (ItemHealth) TableName() string { return "item_health" }

// HkFinding 管家发现的问题 / 建议。kind: dead | desc | dup | stale；status: open | applied | dismissed
type HkFinding struct {
	ID        uint   `gorm:"primaryKey;autoIncrement" json:"id"`
	UserId    uint   `gorm:"not null;uniqueIndex:uq_hk_finding,priority:1;index:idx_hk_finding_user,priority:1" json:"userId"`
	Kind      string `gorm:"type:varchar(16);not null;uniqueIndex:uq_hk_finding,priority:2" json:"kind"`
	ItemId    int    `gorm:"not null;uniqueIndex:uq_hk_finding,priority:3" json:"itemId"`
	Detail    string `gorm:"type:text" json:"detail"`
	Status    string `gorm:"type:varchar(16);not null;default:open;index:idx_hk_finding_user,priority:2" json:"status"`
	CreatedAt int64  `gorm:"autoCreateTime:milli" json:"createdAt"`
	UpdatedAt int64  `gorm:"autoUpdateTime:milli" json:"updatedAt"`
}

func (HkFinding) TableName() string { return "hk_finding" }

// HkState 管家进度游标。
type HkState struct {
	UserId         uint  `gorm:"primaryKey;autoIncrement:false" json:"userId"`
	LinkCursor     int   `gorm:"not null;default:0" json:"linkCursor"`
	DescCursor     int   `gorm:"not null;default:0" json:"descCursor"`
	RoundStartedAt int64 `json:"roundStartedAt"`
	LastRunAt      int64 `json:"lastRunAt"`
}

func (HkState) TableName() string { return "hk_state" }

// SmartTrash 回收站：管家 / 面板 AI 软删除的站，30 天内可恢复。
// 站本身只是 item_icon.deleted_at 被置上（gorm 软删除），从不物理删除。
type SmartTrash struct {
	UserId      uint   `gorm:"primaryKey;autoIncrement:false" json:"userId"`
	ItemId      int    `gorm:"primaryKey;autoIncrement:false" json:"itemId"`
	Title       string `gorm:"type:varchar(200)" json:"title"`
	Url         string `gorm:"type:varchar(1000)" json:"url"`
	Reason      string `gorm:"type:varchar(50)" json:"reason"`
	DeletedAtMs int64  `gorm:"column:deleted_at;not null;index" json:"deletedAt"`
}

func (SmartTrash) TableName() string { return "smart_trash" }

// RateBucket 限流计数（固定窗口）。
type RateBucket struct {
	K   string `gorm:"primaryKey;type:varchar(128)" json:"k"`
	Win int64  `gorm:"primaryKey;autoIncrement:false" json:"win"`
	N   int64  `gorm:"not null;default:0" json:"n"`
}

func (RateBucket) TableName() string { return "rate_bucket" }

// AIV3Models v3.3 新增的全部表（含已存在的 ItemEmbedding，AutoMigrate 幂等）。
func AIV3Models() []interface{} {
	return []interface{}{
		&ItemEmbedding{},
		&AiSession{}, &AiMessage{}, &AiProposal{}, &AiPref{}, &AiTrace{},
		&ItemUsage{}, &ItemHealth{}, &HkFinding{}, &HkState{}, &SmartTrash{}, &RateBucket{},
	}
}

// MigrateAIV3 建 / 补 v3.3 的表。可以在 initialize 里调用，也会在首次请求时懒执行一次。
func MigrateAIV3(db *gorm.DB) error {
	return db.AutoMigrate(AIV3Models()...)
}
