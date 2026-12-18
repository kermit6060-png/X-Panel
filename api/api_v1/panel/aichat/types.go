// Package aichat 是 X-Panel 本地版的面板 AI（v3.3），与 π-Panel（CF 版）worker/aiChat 逻辑对齐。
//
// 分层：
//
//	handlers（gin 入口 + 权限）→ chat（编排）→ llm（模型/流式）→ tools（工具）→ validate（校验）→ store（会话/提议/trace）
//	search（检索）、topics（类别/意图）、data（数据/健康口径）、net（出站安全）、prompt（提示词与工具定义）、health（链接检测）
//
// 本包只依赖 *gorm.DB、gin 和 models，不依赖 global / lib，方便单测；
// 与全局状态的接线在 api/api_v1/panel/aiV3.go。
package aichat

// AIConfig 模型配置（来自面板 AI 设置；对话用 Chat* 覆盖后的那套）。
type AIConfig struct {
	Provider string `json:"provider"` // workers-ai | openai | gemini
	APIKey   string `json:"-"`
	BaseURL  string `json:"baseUrl"`
	Model    string `json:"model"`
	// NewsProxy 新闻/联网搜索代理（面板 AI 设置 aiConfig.newsProxy；空则读 XPANEL_NEWS_PROXY）
	NewsProxy string `json:"-"`
}

// Identity 当前请求是谁。Guest = 公开访问模式（访客）。
type Identity struct {
	UserID   int
	Guest    bool
	IP       string
	Role     int
	Username string
}

// Actor 会话、限流用的身份标识。
func (i Identity) Actor() string {
	if i.Guest {
		ip := i.IP
		if ip == "" {
			ip = "unknown"
		}
		return "guest:" + ip
	}
	return "user:" + itoa(i.UserID)
}

type Item struct {
	ID          int
	Title       string
	URL         string
	Description string
	GID         int
	IconJSON    string
}

type Group struct {
	ID        int
	Title     string
	GroupType string
	IsPrivate bool
}

type SiteRef struct {
	ID          int    `json:"id"`
	Title       string `json:"title"`
	URL         string `json:"url"`
	Description string `json:"description"`
	GroupID     int    `json:"groupId"`
	GroupName   string `json:"groupName"`
}

type Snapshot struct {
	Title       string `json:"title"`
	URL         string `json:"url"`
	Description string `json:"description"`
	GID         int    `json:"gid"`
	GroupName   string `json:"groupName"`
	IconJSON    string `json:"iconJson"`
}

// Change 一条改动。Title/URL/Description 用指针：edit 里 description="" 表示“清空”，和“不改”不同。
type Change struct {
	Op          string    `json:"op"` // add | delete | move | edit | create_group | batch_fill | fill_icon
	ItemID      int       `json:"itemId,omitempty"`
	URL         *string   `json:"url,omitempty"`
	Title       *string   `json:"title,omitempty"`
	Description *string   `json:"description,omitempty"`
	GroupID     int       `json:"groupId,omitempty"`
	GroupName   string    `json:"groupName,omitempty"`
	Snapshot    *Snapshot `json:"snapshot,omitempty"`
	// ItemName 模型给的“要操作的站名”（item_name / site）。只用于服务端核对/修复 item_id，不存库（v3.4）
	ItemName string `json:"-"`
}

type Proposal struct {
	ID        string   `json:"id"`
	SessionID string   `json:"-"`
	Summary   string   `json:"summary"`
	Changes   []Change `json:"changes"`
	Status    string   `json:"status"`
	UpdatedAt int64    `json:"-"`
}

type Rejected struct {
	Index  int    `json:"index"`
	Reason string `json:"reason"`
}

func strp(s string) *string { return &s }

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
