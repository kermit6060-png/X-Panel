package aichat

// 链接检测 + 回收站（对应 CF 版 smart/housekeeper.ts 里 AI 工具也要用的那部分，放在这里避免包循环）。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"sun-panel/models"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// uncertainStatus 这些状态多半是对方拦截探测，不计入失败；-1 = 目标解析到内网，本地版不探测
// （v3.4.1 起只用于解读 v3.4 及更早留下的旧记录；新记录按 class 判断，见 linkcheck.go）
var uncertainStatus = map[int]bool{401: true, 403: true, 405: true, 406: true, 429: true, 451: true, 999: true, -1: true}

// IsFail 旧口径（只看状态码）。v3.4.1 起探测结论以 ProbeResult.Class == LinkFail 为准。
func IsFail(status int) bool {
	return status == 0 || (status >= 400 && !uncertainStatus[status])
}

var reHTTP = regexp.MustCompile(`(?i)^https?://`)

// Probeable 能做公网检测的站：http(s) 且不是内网字面量地址（局域网服务不探测，避免误报死链）。
func Probeable(rawURL string) bool {
	if !reHTTP.MatchString(rawURL) {
		return false
	}
	_, err := CheckPublicURL(rawURL)
	return err == nil
}

type ProbeResult struct {
	Status int
	Error  string // 落库的文本：“[class] 原因”
	Class  string
	Reason string
}

// Probe 浏览器式检测（v3.4.1）。代理取 LinkProxy("")（环境变量）。
func Probe(ctx context.Context, rawURL string) ProbeResult {
	return ProbeVia(ctx, rawURL, LinkProxy(""))
}

// ProbeVia 同 Probe，直连失败时经 proxy 再试一次
func ProbeVia(ctx context.Context, rawURL, proxy string) ProbeResult {
	r := ProbeLink(ctx, rawURL, LinkProbeOptions{Proxy: proxy})
	return ProbeResult{Status: r.Status, Class: r.Class, Reason: r.Reason, Error: EncodeHealthError(r.Class, r.Reason)}
}

// ---- 落库格式：item_health.error = "[class] 原因"（不加列，旧库直接兼容） ----

var reHealthTag = regexp.MustCompile(`^\[(ok|blocked|cert|error|fail|skip)\] ?`)

// EncodeHealthError 把分类和原因写进 error 列（varchar 255，按字节截断，不切坏汉字）
func EncodeHealthError(class, reason string) string {
	s := "[" + class + "] " + reason
	if len(s) > 250 {
		cut := 250
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut]
	}
	return s
}

// HealthClass 一条检测记录的分类 + 原因。v3.4.1 之前的旧记录（没有 [class] 前缀）按新规则重新解读，
// 并且永远不会被判成死链（旧探测是 HEAD + 爬虫 UA，误报多），只会是“疑似，待复测”。
// legacy = true 表示是旧记录，应优先复测。
func HealthClass(h models.ItemHealth, rawURL string) (class, reason string, legacy bool) {
	if m := reHealthTag.FindStringSubmatch(h.Error); m != nil {
		return m[1], strings.TrimSpace(h.Error[len(m[0]):]), false
	}
	if h.Status == -1 {
		return LinkSkip, "解析到内网地址，不探测", true
	}
	if h.FailCount == 0 {
		return LinkOK, "", true
	}
	host := ""
	if u, err := url.Parse(rawURL); err == nil {
		host = u.Hostname()
	}
	e := strings.ToLower(h.Error)
	switch {
	case h.Status >= 400 && (IsMajorDomain(host) || blockingStatus[h.Status]):
		return LinkBlocked, fmt.Sprintf("大站/风控返回 %d（旧检测结果，浏览器可打开）", h.Status), true
	case h.Status >= 400:
		return LinkError, LinkReason(h.Status, h.Error) + "（旧规则 HEAD 检测，待复测）", true
	case strings.Contains(e, "x509") || strings.Contains(e, "certificate"):
		return LinkCert, "证书校验失败（旧检测结果，待复测）", true
	}
	return LinkError, LinkReason(h.Status, h.Error) + "（旧检测结果，待复测）", true
}

// ---- 忽略检测（主人手动白名单）----
// 存在已有的 hk_finding 表里：kind = "linkignore" 且 status = "dismissed"；
// 另外，在「待整理」里对死链点过“忽略”（kind = "dead" 且 status = "dismissed"）的站也视为忽略检测。

// IgnoredLinkIDs 主人标记为“忽略检测”的站
func IgnoredLinkIDs(db *gorm.DB, userID int) map[int]bool {
	out := map[int]bool{}
	var rows []models.HkFinding
	db.Where("user_id = ? AND kind IN ? AND status = 'dismissed'", userID, []string{"linkignore", "dead"}).Find(&rows)
	for _, r := range rows {
		out[r.ItemId] = true
	}
	return out
}

// SetLinkIgnored 标记 / 取消“忽略检测”
func SetLinkIgnored(db *gorm.DB, userID, itemID int, ignore bool) {
	now := nowMs()
	if !ignore {
		db.Where("user_id = ? AND item_id = ? AND kind = 'linkignore'", userID, itemID).Delete(&models.HkFinding{})
		db.Where("user_id = ? AND item_id = ? AND kind = 'dead' AND status = 'dismissed'", userID, itemID).Delete(&models.HkFinding{})
		return
	}
	var f models.HkFinding
	db.Where("user_id = ? AND kind = 'linkignore' AND item_id = ?", userID, itemID).Limit(1).Find(&f)
	if f.ID == 0 {
		db.Create(&models.HkFinding{UserId: uint(userID), Kind: "linkignore", ItemId: itemID, Detail: "{}", Status: "dismissed", CreatedAt: now, UpdatedAt: now})
	} else {
		db.Model(&models.HkFinding{}).Where("id = ?", f.ID).Updates(map[string]any{"status": "dismissed", "updated_at": now})
	}
	// 已经报出来的死链一并收起
	CloseFinding(db, userID, "dead", itemID)
}

// HealthOf 读已有的检测记录
func HealthOf(db *gorm.DB, userID int, ids []int) map[int]models.ItemHealth {
	out := map[int]models.ItemHealth{}
	for i := 0; i < len(ids); i += 200 {
		end := i + 200
		if end > len(ids) {
			end = len(ids)
		}
		var rows []models.ItemHealth
		db.Where("user_id = ? AND item_id IN ?", userID, ids[i:end]).Find(&rows)
		for _, r := range rows {
			out[r.ItemId] = r
		}
	}
	return out
}

type ProbeRecord struct {
	ID     int
	Status int
	Error  string
	Fails  int
	Class  string
}

// ProbeAndRecord 探测一批并落库（连续两轮确认打不开才算死链）。管家和 AI 的 check_links 共用。代理取环境变量。
func ProbeAndRecord(ctx context.Context, db *gorm.DB, userID int, batch []Item, prev map[int]models.ItemHealth) []ProbeRecord {
	return ProbeAndRecordVia(ctx, db, userID, batch, prev, LinkProxy(""))
}

// ProbeAndRecordVia 同上，proxy = 直连失败时再试的代理（LinkProxy(cfg.NewsProxy) 的结果）。
// 只有 class = fail 才累计失败次数；拦截探测 / 证书警告 / 临时错误 都把计数清零，且会收起已有的死链提示。
// 主人标记了“忽略检测”的站直接跳过。
func ProbeAndRecordVia(ctx context.Context, db *gorm.DB, userID int, batch []Item, prev map[int]models.ItemHealth, proxy string) []ProbeRecord {
	ignored := IgnoredLinkIDs(db, userID)
	if len(ignored) > 0 {
		kept := make([]Item, 0, len(batch))
		for _, it := range batch {
			if !ignored[it.ID] {
				kept = append(kept, it)
			}
		}
		batch = kept
	}
	if prev == nil {
		ids := make([]int, len(batch))
		for i, b := range batch {
			ids[i] = b.ID
		}
		prev = HealthOf(db, userID, ids)
	}
	results := make([]ProbeResult, len(batch))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i, it := range batch {
		wg.Add(1)
		go func(i int, u string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[i] = ProbeVia(ctx, u, proxy)
		}(i, it.URL)
	}
	wg.Wait()
	out := make([]ProbeRecord, 0, len(batch))
	now := nowMs()
	for i, it := range batch {
		r := results[i]
		p, had := prev[it.ID]
		fails := 0
		if r.Class == LinkFail {
			// 只接着累计新格式的失败记录；旧记录（v3.4 HEAD 探测）不算数，从 1 开始
			if had && p.Url == it.URL && reHealthTag.MatchString(p.Error) {
				fails = p.FailCount
			}
			fails++
		}
		db.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "user_id"}, {Name: "item_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"url", "status", "fail_count", "error", "checked_at"}),
		}).Create(&models.ItemHealth{UserId: uint(userID), ItemId: it.ID, Url: it.URL, Status: r.Status, FailCount: fails, Error: r.Error, CheckedAt: now})
		if fails >= 2 {
			UpsertFinding(db, userID, "dead", it.ID, map[string]any{"status": r.Status, "error": r.Reason, "fails": fails})
		} else {
			CloseFinding(db, userID, "dead", it.ID)
		}
		out = append(out, ProbeRecord{ID: it.ID, Status: r.Status, Error: r.Error, Fails: fails, Class: r.Class})
	}
	return out
}

// UpsertFinding 用户忽略过的（dismissed）不再冒出来；已处理（applied）的若问题复现则重新打开
func UpsertFinding(db *gorm.DB, userID int, kind string, itemID int, detail any) {
	dj, _ := json.Marshal(detail)
	now := nowMs()
	var f models.HkFinding
	db.Where("user_id = ? AND kind = ? AND item_id = ?", userID, kind, itemID).Limit(1).Find(&f)
	if f.ID == 0 {
		db.Create(&models.HkFinding{UserId: uint(userID), Kind: kind, ItemId: itemID, Detail: string(dj), Status: "open", CreatedAt: now, UpdatedAt: now})
		return
	}
	status := "open"
	if f.Status == "dismissed" {
		status = "dismissed"
	}
	db.Model(&models.HkFinding{}).Where("id = ?", f.ID).Updates(map[string]any{"detail": string(dj), "status": status, "updated_at": now})
}

func CloseFinding(db *gorm.DB, userID int, kind string, itemID int) {
	db.Where("user_id = ? AND kind = ? AND item_id = ? AND status = 'open'", userID, kind, itemID).Delete(&models.HkFinding{})
}

// TrashItem 回收站条目
type TrashItem struct {
	ID    int
	Title string
	URL   string
}

// SoftDelete 软删除：只写 item_icon.deleted_at（gorm 软删），并记进回收站。
func SoftDelete(db *gorm.DB, userID int, items []TrashItem, reason string) error {
	if len(items) == 0 {
		return nil
	}
	return db.Transaction(func(tx *gorm.DB) error {
		for _, it := range items {
			if err := tx.Where("id = ? AND user_id = ?", it.ID, userID).Delete(&models.ItemIcon{}).Error; err != nil {
				return err
			}
			if err := RecordTrash(tx, userID, it, reason); err != nil {
				return err
			}
		}
		return nil
	})
}

// RecordTrash 只记回收站（站已经被别的接口软删时用，例如确认卡执行后前端调的 itemIcon/deletes）。
func RecordTrash(db *gorm.DB, userID int, it TrashItem, reason string) error {
	return db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}, {Name: "item_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"title", "url", "reason", "deleted_at"}),
	}).Create(&models.SmartTrash{UserId: uint(userID), ItemId: it.ID, Title: it.Title, Url: it.URL, Reason: reason, DeletedAtMs: nowMs()}).Error
}

// TrashRetention 回收站保留时长
const TrashRetention = 30 * 24 * time.Hour

// PurgeTrash 回收站只留 30 天的记录（站本身一直是软删状态，不会物理删除）
func PurgeTrash(db *gorm.DB) {
	db.Where("deleted_at < ?", nowMs()-TrashRetention.Milliseconds()).Delete(&models.SmartTrash{})
}
