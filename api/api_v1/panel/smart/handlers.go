package smart

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"sun-panel/api/api_v1/panel/aichat"
	"sun-panel/models"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// Handlers 命令面板 + 管家的 gin 入口（全部挂在公开模式下，主人专用的在这里判）。
type Handlers struct {
	Deps aichat.Deps
}

func NewHandlers(d aichat.Deps) *Handlers { return &Handlers{Deps: d} }

func readBody(c *gin.Context, v any) {
	b, _ := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
	_ = json.Unmarshal(b, v)
}

func (h *Handlers) db(c *gin.Context) *gorm.DB {
	db := h.Deps.DB()
	if db == nil {
		aichat.Fail(c, "数据库未就绪")
	}
	return db
}

// owner 主人专用：访客返回 0 并已回错误
func (h *Handlers) owner(c *gin.Context) int {
	w := h.Deps.Who(c)
	if w.Guest || w.UserID <= 0 {
		aichat.Fail(c, "请先登录")
		return 0
	}
	return w.UserID
}

// Index GET /panel/smart/index（带 If-None-Match 且内容没变时回 304）
func (h *Handlers) Index(c *gin.Context) {
	db := h.db(c)
	if db == nil {
		return
	}
	w := h.Deps.Who(c)
	idx, err := BuildIndex(db, w.UserID, w.Guest)
	if err != nil {
		aichat.Fail(c, "读取面板数据失败")
		return
	}
	prefix := "o"
	if w.Guest {
		prefix = "g"
	}
	tag := `"` + prefix + idx.Etag + `"`
	if c.GetHeader("If-None-Match") == tag {
		c.Header("ETag", tag)
		c.Status(http.StatusNotModified)
		return
	}
	c.Header("ETag", tag)
	c.Header("Cache-Control", "private, no-cache")
	idx.Etag = tag
	aichat.OK(c, idx)
}

// IndexAnonymous 未登录且公开模式拦截器没放行时的索引：成功 + 空索引（不回 1001，避免 SPA 跳登录页；不含任何数据，QA r2 #5）
func IndexAnonymous(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	aichat.OK(c, &PaletteIndex{Groups: []IndexGroup{}, Items: []IndexItem{}, Aliases: aichat.SiteAliases, Etag: `"anon"`})
}

// Semantic GET /panel/smart/semantic?q=（访客每 IP 每分钟 15 次，主人 90 次）
func (h *Handlers) Semantic(c *gin.Context) {
	db := h.db(c)
	if db == nil {
		return
	}
	w := h.Deps.Who(c)
	q := runeSlice(strings.TrimSpace(c.Query("q")), 64)
	if len([]rune(q)) < 2 {
		aichat.OK(c, []SemanticHit{})
		return
	}
	key, lim := "sem:u:"+strconv.Itoa(w.UserID), 90
	if w.Guest {
		key, lim = "sem:g:"+w.IP, 15
	}
	if DBLimited(db, key, lim, 60) {
		c.Header("Retry-After", "60")
		c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "OK", "data": []SemanticHit{}, "limited": true})
		return
	}
	_, base := h.Deps.PanelConfig(w.UserID)
	aichat.OK(c, Semantic(c.Request.Context(), db, w.UserID, w.Guest, q, base))
}

// Inspect POST /panel/smart/inspect {url}
func (h *Handlers) Inspect(c *gin.Context) {
	uid := h.owner(c)
	if uid == 0 {
		return
	}
	db := h.db(c)
	if db == nil {
		return
	}
	if DBLimited(db, "insp:"+strconv.Itoa(uid), 30, 60) {
		aichat.Fail(c, "操作太快了，稍等一下")
		return
	}
	var b struct {
		URL string `json:"url"`
	}
	readBody(c, &b)
	_, base := h.Deps.PanelConfig(uid)
	res, err := Inspect(c.Request.Context(), db, uid, b.URL, base)
	if err != nil {
		aichat.Fail(c, err.Error())
		return
	}
	aichat.OK(c, res)
}

// Click POST /panel/smart/click {itemId,hour,weekend}（访客忽略）
func (h *Handlers) Click(c *gin.Context) {
	w := h.Deps.Who(c)
	db := h.Deps.DB()
	if w.Guest || db == nil {
		aichat.OK(c, nil)
		return
	}
	var b struct {
		ItemID  float64  `json:"itemId"`
		Hour    *float64 `json:"hour"`
		Weekend bool     `json:"weekend"`
	}
	readBody(c, &b)
	if b.ItemID > 0 {
		hour := -1
		if b.Hour != nil {
			hour = int(*b.Hour)
		}
		_ = RecordClick(db, w.UserID, int(b.ItemID), hour, b.Weekend)
	}
	aichat.OK(c, nil)
}

// Suggest GET /panel/smart/suggest?hour=&weekend=（访客返回空）
func (h *Handlers) Suggest(c *gin.Context) {
	w := h.Deps.Who(c)
	db := h.Deps.DB()
	if w.Guest || db == nil {
		aichat.OK(c, []SuggestRow{})
		return
	}
	hour, err := strconv.Atoi(c.Query("hour"))
	if err != nil || hour < 0 || hour > 23 {
		hour = time.Now().UTC().Hour()
	}
	aichat.OK(c, Suggest(db, w.UserID, hour, c.Query("weekend") == "1", 8))
}

// Inbox GET /panel/smart/inbox
func (h *Handlers) Inbox(c *gin.Context) {
	uid := h.owner(c)
	if uid == 0 {
		return
	}
	db := h.db(c)
	if db == nil {
		return
	}
	res, err := GetInbox(db, uid)
	if err != nil {
		aichat.Fail(c, "读取面板数据失败")
		return
	}
	aichat.OK(c, res)
}

// InboxApply POST /panel/smart/inbox/apply {actions}
func (h *Handlers) InboxApply(c *gin.Context) {
	uid := h.owner(c)
	if uid == 0 {
		return
	}
	db := h.db(c)
	if db == nil {
		return
	}
	var b struct {
		Actions []ApplyAction `json:"actions"`
	}
	readBody(c, &b)
	res, err := ApplyInbox(db, uid, b.Actions)
	if err != nil {
		aichat.Fail(c, "执行失败")
		return
	}
	aichat.OK(c, res)
}

// InboxDismiss POST /panel/smart/inbox/dismiss {items}
func (h *Handlers) InboxDismiss(c *gin.Context) {
	uid := h.owner(c)
	if uid == 0 {
		return
	}
	db := h.db(c)
	if db == nil {
		return
	}
	var b struct {
		Items []DismissItem `json:"items"`
	}
	readBody(c, &b)
	aichat.OK(c, gin.H{"dismissed": DismissInbox(db, uid, b.Items)})
}

// HousekeeperRun POST /panel/smart/housekeeper/run（每分钟最多 6 次）
func (h *Handlers) HousekeeperRun(c *gin.Context) {
	uid := h.owner(c)
	if uid == 0 {
		return
	}
	db := h.db(c)
	if db == nil {
		return
	}
	if MemLimited("hk:"+strconv.Itoa(uid), 6, 60) {
		aichat.Fail(c, "刚跑过，稍等一分钟")
		return
	}
	chat, _ := h.Deps.PanelConfig(uid)
	res, err := RunSlice(c.Request.Context(), db, uid, chat, LinkBudget, DescBudget)
	if err != nil {
		aichat.Fail(c, "执行失败")
		return
	}
	aichat.OK(c, res)
}

// TrashList GET /panel/smart/trash
func (h *Handlers) TrashList(c *gin.Context) {
	uid := h.owner(c)
	if uid == 0 {
		return
	}
	db := h.db(c)
	if db == nil {
		return
	}
	aichat.OK(c, Trash(db, uid))
}

// TrashRestore POST /panel/smart/trash/restore {ids}
func (h *Handlers) TrashRestore(c *gin.Context) {
	uid := h.owner(c)
	if uid == 0 {
		return
	}
	db := h.db(c)
	if db == nil {
		return
	}
	var b struct {
		IDs []int `json:"ids"`
	}
	readBody(c, &b)
	n := Restore(db, uid, b.IDs)
	// 把恢复后的站带回去，首页可以立即放回原分组，不用等整表刷新（QA r5：恢复后要重开回收站、刷新页面才看得到）
	type restoredItem struct {
		ID              int    `json:"id"`
		Title           string `json:"title"`
		URL             string `json:"url"`
		Description     string `json:"description"`
		ItemIconGroupID int    `json:"itemIconGroupId"`
		IconJSON        string `json:"iconJson"`
	}
	items := []restoredItem{}
	if n > 0 && len(b.IDs) > 0 {
		var rows []models.ItemIcon
		ids := b.IDs
		if len(ids) > 200 {
			ids = ids[:200]
		}
		db.Where("id IN ? AND user_id = ?", ids, uid).Find(&rows)
		for _, r := range rows {
			items = append(items, restoredItem{ID: int(r.ID), Title: r.Title, URL: r.Url, Description: r.Description, ItemIconGroupID: r.ItemIconGroupId, IconJSON: r.IconJson})
		}
	}
	aichat.OK(c, gin.H{"restored": n, "items": items})
}

// TrashPurge POST /panel/smart/trash/purge {ids, confirm:true}（v3.4）
// 回收站“彻底删除”：只限管理员；必须带 confirm:true（前端二次确认后才发）；只删回收站里确有记录、属于本人的站。
// 物理删除 item_icon 行，不可恢复。
func (h *Handlers) TrashPurge(c *gin.Context) {
	w := h.Deps.Who(c)
	if w.Guest || w.UserID <= 0 {
		aichat.Fail(c, "请先登录")
		return
	}
	if w.Role != aichat.RoleAdmin {
		aichat.Fail(c, "只有管理员可以彻底删除")
		return
	}
	db := h.db(c)
	if db == nil {
		return
	}
	var b struct {
		IDs     []int `json:"ids"`
		Confirm bool  `json:"confirm"`
	}
	readBody(c, &b)
	if !b.Confirm {
		aichat.Fail(c, "彻底删除需要二次确认")
		return
	}
	n := PurgeItems(db, w.UserID, b.IDs)
	aichat.OK(c, gin.H{"purged": n})
}
