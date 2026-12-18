package aichat

// 链接检测 + 回收站（对应 CF 版 smart/housekeeper.ts 里 AI 工具也要用的那部分，放在这里避免包循环）。

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"sync"
	"time"

	"sun-panel/models"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// uncertainStatus 这些状态多半是对方拦截探测，不计入失败；-1 = 目标解析到内网，本地版不探测
var uncertainStatus = map[int]bool{401: true, 403: true, 405: true, 406: true, 429: true, 451: true, 999: true, -1: true}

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
	Error  string
}

func Probe(ctx context.Context, rawURL string) ProbeResult {
	r, err := SafeFetch(ctx, rawURL, SafeFetchOptions{Method: "HEAD", Timeout: 7 * time.Second})
	if err == nil {
		st := r.Status
		if st == 405 || st == 403 || st == 501 || st == 400 {
			r2, err2 := SafeFetch(ctx, rawURL, SafeFetchOptions{Method: "GET", Timeout: 7 * time.Second, MaxBytes: 2048, Headers: map[string]string{"Range": "bytes=0-1023"}})
			if err2 != nil {
				return probeErr(err2)
			}
			st = r2.Status
		}
		return ProbeResult{Status: st}
	}
	return probeErr(err)
}

func probeErr(err error) ProbeResult {
	if errors.Is(err, ErrBlockedPrivate) {
		return ProbeResult{Status: -1, Error: err.Error()}
	}
	return ProbeResult{Status: 0, Error: runeSlice(err.Error(), 120)}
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
}

// ProbeAndRecord 探测一批并落库（连续两次失败才算死链）。管家和 AI 的 check_links 共用。
func ProbeAndRecord(ctx context.Context, db *gorm.DB, userID int, batch []Item, prev map[int]models.ItemHealth) []ProbeRecord {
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
			results[i] = Probe(ctx, u)
		}(i, it.URL)
	}
	wg.Wait()
	out := make([]ProbeRecord, 0, len(batch))
	now := nowMs()
	for i, it := range batch {
		r := results[i]
		p, had := prev[it.ID]
		fails := 0
		if IsFail(r.Status) {
			if had && p.Url == it.URL {
				fails = p.FailCount
			}
			fails++
		}
		db.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "user_id"}, {Name: "item_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"url", "status", "fail_count", "error", "checked_at"}),
		}).Create(&models.ItemHealth{UserId: uint(userID), ItemId: it.ID, Url: it.URL, Status: r.Status, FailCount: fails, Error: r.Error, CheckedAt: now})
		if fails >= 2 {
			UpsertFinding(db, userID, "dead", it.ID, map[string]any{"status": r.Status, "error": r.Error, "fails": fails})
		} else if fails == 0 {
			CloseFinding(db, userID, "dead", it.ID)
		}
		out = append(out, ProbeRecord{ID: it.ID, Status: r.Status, Error: r.Error, Fails: fails})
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
