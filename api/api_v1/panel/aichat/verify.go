package aichat

// 2026-12-20「假成功」统一机制（本地 Go 版）。原则：没有就是没有——
//   - 写操作只在服务端执行（一个事务、只改该改的列）；
//   - 执行完用新读出来的数据逐条回读核对（VerifyExec），核对不过就是 ✗，并写明原因；
//   - 不认识的操作、核对不了的操作一律 ✗，绝不默认成功；
//   - 撤销同样逐条回读核对，没撤回来的明确告诉用户（UndoError），不再无条件「已撤销」。

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"sun-panel/models"

	"gorm.io/gorm"
)

// iconJSONWithSrc 把站的图标换成本地图片：保留原来的底色 / 缩放，itemType=2、src=本地图标、清掉文字
func iconJSONWithSrc(old, src string) string {
	ic := map[string]any{}
	_ = json.Unmarshal([]byte(orDefault(old, "{}")), &ic)
	if ic == nil {
		ic = map[string]any{}
	}
	if _, ok := ic["backgroundColor"]; !ok {
		ic["backgroundColor"] = "#00000000"
	}
	if _, ok := ic["scale"]; !ok {
		ic["scale"] = 0
	}
	ic["itemType"] = 2
	ic["src"] = src
	ic["text"] = ""
	b, _ := json.Marshal(ic)
	return string(b)
}

func iconSrc(raw string) string {
	var ic map[string]any
	if json.Unmarshal([]byte(orDefault(raw, "{}")), &ic) != nil || ic == nil {
		return ""
	}
	s, _ := ic["src"].(string)
	return strings.TrimSpace(s)
}

// isLocalIconSrc 补图标只接受落在本地的图标（/uploads/... 或相对路径）。外链（getSiteFavicon 拿到的第三方地址）
// 一旦失效就是破图，不算补好。
func isLocalIconSrc(src string) bool {
	s := strings.ToLower(strings.TrimSpace(src))
	if s == "" || strings.HasPrefix(s, "//") || strings.Contains(s, "://") || strings.HasPrefix(s, "data:") {
		return false
	}
	return true
}

// prefetchIcons 事务外抓图标（最多 6 个并发）。返回 index → 本地 src；失败原因 index → 文案
func prefetchIcons(db *gorm.DB, userID int, changes []PublicChange) (map[int]string, map[int]string) {
	icons, errs := map[int]string{}, map[int]string{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
	for _, pc := range changes {
		if pc.Op != "fill_icon" {
			continue
		}
		u := ""
		if pc.Snapshot != nil {
			u = pc.Snapshot.URL
		}
		if u == "" {
			var it models.ItemIcon
			db.Select("id", "url").Where("id = ? AND user_id = ?", pc.ItemID, userID).Limit(1).Find(&it)
			u = it.Url
		}
		idx := pc.Index
		if SiteIconFetcher == nil {
			errs[idx] = "服务端没有接上图标抓取，没有改动"
			continue
		}
		if u == "" {
			errs[idx] = "这个站没有网址，没法抓图标"
			continue
		}
		wg.Add(1)
		go func(idx int, u string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			src, err := SiteIconFetcher(userID, u)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err != nil || src == "":
				errs[idx] = ErrNoSiteIcon
			case !isLocalIconSrc(src):
				errs[idx] = "只拿到外链图标（容易破图），没有改动"
			case LocalIconExists != nil && !LocalIconExists(src):
				errs[idx] = "图标下载后没有落盘，没有改动"
			default:
				icons[idx] = src
			}
		}(idx, u)
	}
	wg.Wait()
	return icons, errs
}

// VerifyExec 执行后按新读出的数据核对一条（after 是事务提交后 LoadPanel(guest=false) 的结果）。
// 返回 ""=核对通过；否则是给用户看的失败原因。不认识的操作一律不通过。
func VerifyExec(after *PanelData, ignored map[int]bool, c Change, x ExecItem) string {
	const notApplied = "服务端回读核对：这一条没有生效"
	if after == nil {
		return "服务端没能回读数据库核对，按未生效处理"
	}
	switch c.Op {
	case "add":
		it, ok := after.ItemByID[x.ItemID]
		if !ok || x.ItemID == 0 || it.GID != x.GroupID || NormalizeURLForDup(it.URL) != NormalizeURLForDup(deref(c.URL)) {
			return notApplied
		}
	case "delete":
		if _, alive := after.ItemByID[c.ItemID]; alive {
			return notApplied
		}
	case "move":
		it, ok := after.ItemByID[c.ItemID]
		if !ok || it.GID != c.GroupID {
			return notApplied
		}
	case "edit":
		it, ok := after.ItemByID[c.ItemID]
		if !ok {
			return notApplied
		}
		if c.Title != nil && strings.TrimSpace(*c.Title) != strings.TrimSpace(it.Title) ||
			c.Description != nil && strings.TrimSpace(*c.Description) != strings.TrimSpace(it.Description) ||
			c.URL != nil && NormalizeURLForDup(*c.URL) != NormalizeURLForDup(it.URL) {
			return notApplied
		}
		if c.Snapshot != nil && it.GID != c.Snapshot.GID {
			return "服务端回读核对：分组被意外改动"
		}
	case "fill_icon":
		it, ok := after.ItemByID[c.ItemID]
		if !ok {
			return notApplied
		}
		src := iconSrc(it.IconJSON)
		if src == "" || src != iconSrc(x.IconJSON) || !HasIcon(it) || !isLocalIconSrc(src) {
			return notApplied
		}
		if LocalIconExists != nil && !LocalIconExists(src) {
			return "服务端回读核对：图标文件不存在"
		}
	case "create_group":
		found := false
		for _, g := range after.Groups {
			if g.ID == x.GroupID && g.Title == deref(c.Title) {
				found = true
			}
		}
		if !found {
			return notApplied
		}
	case "ignore_link":
		if _, ok := after.ItemByID[c.ItemID]; !ok || !ignored[c.ItemID] {
			return notApplied
		}
	default:
		return fmt.Sprintf("不认识的操作「%s」，没有执行", c.Op)
	}
	return ""
}

// verifyUndo 撤销后核对一条：站 / 分组确实回到了改动前
func verifyUndo(after *PanelData, ignored map[int]bool, c Change, r ResultItem) string {
	const notBack = "回读核对：没有撤回来"
	if after == nil {
		return "没能回读数据库核对撤销结果"
	}
	switch c.Op {
	case "add":
		if _, alive := after.ItemByID[r.ItemID]; alive {
			return notBack
		}
	case "delete":
		if _, alive := after.ItemByID[c.ItemID]; !alive {
			return notBack
		}
	case "move", "edit", "fill_icon":
		it, ok := after.ItemByID[c.ItemID]
		if !ok || c.Snapshot == nil {
			return notBack
		}
		s := c.Snapshot
		if c.Op == "move" && it.GID != s.GID {
			return notBack
		}
		if c.Op == "edit" && (it.Title != s.Title || it.URL != s.URL || it.Description != s.Description) {
			return notBack
		}
		if c.Op == "fill_icon" && strings.TrimSpace(it.IconJSON) != strings.TrimSpace(s.IconJSON) {
			return notBack
		}
	case "create_group":
		for _, g := range after.Groups {
			if g.ID == r.GroupID {
				return notBack
			}
		}
	case "ignore_link":
		if ignored[c.ItemID] {
			return notBack
		}
	}
	return ""
}
