package aichat

// 确认卡改由服务端执行（QA r4 D-5a / D-6a / D-6b）。
//
// 现象（第 4 轮）：一张卡批量添加 QA-R4-b1..b3 到 QA-Group，确认后 QA-Group 原有的 3 个站
// （QA-v2-instr、QA-v2-xss、QA-refresh）被挪到了下一个分组 QA-Sec，硬刷新后仍然如此（已写库）。
// 原链路是“claim → 前端逐条调 itemIcon/edit(id=0) / deletes / moveBatch → /result”，写库的是原有 itemIcon 接口
// 和首页的排序保存逻辑，这两段源码不在本包里，无法逐行确认是哪一步改了别的站的分组。
//
// 现在：
//   - claim 带 execute:true 时，添加 / 删除 / 移动 / 修改 由服务端在**一个事务**里执行，只按 id + user_id 精确写库，
//     不经过 itemIcon/edit、saveSort 等原有接口，也不依赖前端的本地列表。
//   - 事务提交前做“卡片外改动”核对：执行前后比对该用户全部站的 (id → 分组)，卡片之外任何站被改了分组、
//     被删了、或多出了不是本卡新建的站，整批回滚并报错。就算以后有别的代码路径出问题，也不会悄悄改坏别的站。
//   - 新建分组、批量补描述仍由前端调原有接口（需要原有接口里的默认值 / 模型调用），服务端在 /result 里收尾。
//   - 执行结果（含新建站的 id）写进卡片的 results；会话接口带出 proposalResults，任何标签页、刷新后都能显示每条 ✓/✗。
//   - 撤销走 /proposal/:id/undo，由服务端按执行记录反向操作（删除的站原样恢复，不再“重新建一个”）。

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"sun-panel/models"

	"gorm.io/gorm"
)

// ServerExecOps 服务端执行的操作。2026-12-20：补图标、新建分组也改由服务端执行并回读核对
// （此前补图标在前端 execChange 里没有分支也没有 default，落空照样记 ✓——「Waline 补图标 ✓ 刷新仍破图」）。
var ServerExecOps = map[string]bool{"add": true, "delete": true, "move": true, "edit": true, "fill_icon": true, "create_group": true, "ignore_link": true}

// FrontExecOps 仍由前端驱动、服务端在 /result 里按数据库核对的操作（批量补描述要逐轮调模型，前端显示进度）
var FrontExecOps = map[string]bool{"batch_fill": true}

// KnownOp 确认卡认得的操作。不认识的一律 ✗「没有执行」，绝不当成功（统一机制，不靠逐个补分支）
func KnownOp(op string) bool { return ServerExecOps[op] || FrontExecOps[op] }

// SiteIconFetcher 由 panel 包注入（复用手动「站点图标→获取」的 fetchSiteIconCandidates→downloadSiteIcon）：
// 抓站点图标、下载落盘到本地，返回本地 src（/uploads/...）。找不到返回 ""。不注入时补图标一律 ✗。
var SiteIconFetcher func(userID int, siteURL string) (string, error)

// LocalIconExists 由 panel 包注入：本地图标文件是否真的落盘（核对补图标用）；nil 时只核对 src
var LocalIconExists func(src string) bool

// ErrNoSiteIcon 抓不到图标：明确失败，不拿文字图标冒充
const ErrNoSiteIcon = "这个站没找到图标，没有改动"

// UndoWindowMs 撤销的服务端时限（前端按钮显示 10 秒，这里留余量给网络）
const UndoWindowMs = 2 * 60 * 1000

// ExecItem 一条改动的执行结果（服务端执行的）
type ExecItem struct {
	Index       int    `json:"index"`
	Op          string `json:"op"`
	OK          bool   `json:"ok"`
	Error       string `json:"error,omitempty"`
	ItemID      int    `json:"itemId,omitempty"`
	GroupID     int    `json:"groupId,omitempty"`
	FromGroupID int    `json:"fromGroupId,omitempty"`
	// IconJSON 补图标写进库里的新图标（回读核对过），前端据此就地更新首页，不用刷新
	IconJSON string `json:"iconJson,omitempty"`
	// Title 新建分组的标题（前端就地显示）
	Title string `json:"title,omitempty"`
}

// ErrForeignChange 卡片之外的站被改动：整批回滚
var ErrForeignChange = errors.New("执行时检测到卡片之外的站被改动，已整批回滚，面板没有任何变化")

// iconJSONFor 服务端新建的站先给“文字图标”（站名前两个字，透明底由前端套强调色），保证网格里不会出现空白图标；
// 前端随后补抓真实网站图标（多级回退，失败就保留文字图标）。v3.4：原来写死 Google s2 地址，国内打不开就是空白图标。
func iconJSONFor(title, u string) string {
	return fmt.Sprintf(`{"itemType":1,"src":"","text":%q,"backgroundColor":"#00000000","scale":0}`, LetterAvatar(title, u))
}

// LetterAvatar 文字图标的字：中文取前 1 个字，英文取前 2 个字母（首字母大写）；都没有就用域名
func LetterAvatar(title, u string) string {
	pick := func(s string) string {
		var out []rune
		for _, r := range strings.TrimSpace(s) {
			if isHan(r) {
				if len(out) == 0 {
					return string(r)
				}
				break
			}
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
				out = append(out, r)
				if len(out) == 2 {
					break
				}
				continue
			}
			if len(out) > 0 {
				break
			}
		}
		if len(out) == 0 {
			return ""
		}
		return strings.ToUpper(string(out[:1])) + strings.ToLower(string(out[1:]))
	}
	if t := pick(title); t != "" {
		return t
	}
	if t := pick(strings.TrimPrefix(searchHost(u), "www.")); t != "" {
		return t
	}
	return "站"
}

const defaultIconJSON = `{"itemType":2,"src":"","text":"","backgroundColor":"#00000000","scale":0}`

type itemState struct {
	gid int
}

func snapshotItems(tx *gorm.DB, userID int) (map[int]itemState, error) {
	var rows []models.ItemIcon
	if err := tx.Select("id", "item_icon_group_id").Where("user_id = ?", userID).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[int]itemState, len(rows))
	for _, r := range rows {
		out[int(r.ID)] = itemState{gid: r.ItemIconGroupId}
	}
	return out, nil
}

func nextSort(tx *gorm.DB, userID, gid int) int {
	var mx *int
	tx.Model(&models.ItemIcon{}).Where("user_id = ? AND item_icon_group_id = ?", userID, gid).Select("MAX(sort)").Scan(&mx)
	if mx == nil {
		return 1
	}
	return *mx + 1
}

// ExecuteChanges 在一个事务里执行服务端负责的改动。changes 是 claim 复核后放行的条目（已带原卡 index）。
// 返回每条的结果；整批回滚时返回 error（所有条目都没生效）。
func ExecuteChanges(db *gorm.DB, userID int, changes []PublicChange) ([]ExecItem, error) {
	var out []ExecItem
	// 补图标要联网抓图，放在事务外先做（并发、每站有超时）；事务里只写 icon_json 一列
	icons, iconErrs := prefetchIcons(db, userID, changes)
	err := db.Transaction(func(tx *gorm.DB) error {
		out = out[:0]
		before, err := snapshotItems(tx, userID)
		if err != nil {
			return err
		}
		touched := map[int]bool{}
		created := map[int]bool{}
		for _, pc := range changes {
			c := pc.Change
			if FrontExecOps[c.Op] {
				continue
			}
			r := ExecItem{Index: pc.Index, Op: c.Op}
			switch c.Op {
			case "add":
				gid := c.GroupID
				var g models.ItemIconGroup
				if tx.Where("id = ? AND user_id = ?", gid, userID).Limit(1).Find(&g); g.ID == 0 {
					r.Error = "目标分组不存在"
					break
				}
				it := models.ItemIcon{Title: deref(c.Title), Url: deref(c.URL), Description: deref(c.Description),
					ItemIconGroupId: gid, UserId: uint(userID), IconJson: iconJSONFor(deref(c.Title), deref(c.URL)), Sort: nextSort(tx, userID, gid)}
				if err := tx.Create(&it).Error; err != nil {
					return err
				}
				r.OK, r.ItemID, r.GroupID = true, int(it.ID), gid
				created[int(it.ID)] = true
			case "delete":
				res := tx.Where("id = ? AND user_id = ?", c.ItemID, userID).Delete(&models.ItemIcon{})
				if res.Error != nil {
					return res.Error
				}
				if res.RowsAffected != 1 {
					r.Error = "站已经不在了"
					break
				}
				ti := TrashItem{ID: c.ItemID, Title: deref(c.Title)}
				if c.Snapshot != nil {
					ti.URL = c.Snapshot.URL
					r.FromGroupID = c.Snapshot.GID
				}
				if err := RecordTrash(tx, userID, ti, "AI 删除"); err != nil {
					return err
				}
				r.OK, r.ItemID = true, c.ItemID
				touched[c.ItemID] = true
			case "move":
				var g models.ItemIconGroup
				if tx.Where("id = ? AND user_id = ?", c.GroupID, userID).Limit(1).Find(&g); g.ID == 0 {
					r.Error = "目标分组不存在"
					break
				}
				res := tx.Model(&models.ItemIcon{}).Where("id = ? AND user_id = ?", c.ItemID, userID).
					Updates(map[string]any{"item_icon_group_id": c.GroupID, "sort": nextSort(tx, userID, c.GroupID)})
				if res.Error != nil {
					return res.Error
				}
				if res.RowsAffected != 1 {
					r.Error = "站已经不在了"
					break
				}
				r.OK, r.ItemID, r.GroupID = true, c.ItemID, c.GroupID
				if c.Snapshot != nil {
					r.FromGroupID = c.Snapshot.GID
				}
				touched[c.ItemID] = true
			case "edit":
				up := map[string]any{}
				if c.Title != nil {
					up["title"] = *c.Title
				}
				if c.URL != nil {
					up["url"] = *c.URL
				}
				if c.Description != nil {
					up["description"] = *c.Description
				}
				if len(up) == 0 {
					r.Error = "没有实际改动"
					break
				}
				res := tx.Model(&models.ItemIcon{}).Where("id = ? AND user_id = ?", c.ItemID, userID).Updates(up)
				if res.Error != nil {
					return res.Error
				}
				// RowsAffected 在“值没变”时可能为 0（MySQL），按存在性判断
				var n int64
				tx.Model(&models.ItemIcon{}).Where("id = ? AND user_id = ?", c.ItemID, userID).Count(&n)
				if n != 1 {
					r.Error = "站已经不在了"
					break
				}
				r.OK, r.ItemID = true, c.ItemID
				if c.Snapshot != nil {
					r.GroupID = c.Snapshot.GID
				}
				// 修改不允许改分组：分组不在 touched 里也没关系，核对时分组必须不变
			case "fill_icon":
				src := icons[pc.Index]
				if src == "" {
					r.Error = orDefault(iconErrs[pc.Index], ErrNoSiteIcon)
					break
				}
				var cur models.ItemIcon
				if err := tx.Select("id", "icon_json").Where("id = ? AND user_id = ?", c.ItemID, userID).Limit(1).Find(&cur).Error; err != nil {
					return err
				}
				if cur.ID == 0 {
					r.Error = "站已经不在了"
					break
				}
				nj := iconJSONWithSrc(cur.IconJson, src)
				// 只改 icon_json 一列：标题/网址/描述/内网地址/备注/打开方式/置顶等一概不碰
				res := tx.Model(&models.ItemIcon{}).Where("id = ? AND user_id = ?", c.ItemID, userID).Update("icon_json", nj)
				if res.Error != nil {
					return res.Error
				}
				if res.RowsAffected != 1 {
					r.Error = "站已经不在了"
					break
				}
				r.OK, r.ItemID, r.IconJSON = true, c.ItemID, nj
				if c.Snapshot != nil {
					r.GroupID = c.Snapshot.GID
				}
			case "create_group":
				title := strings.TrimSpace(deref(c.Title))
				if title == "" {
					r.Error = "分组名为空"
					break
				}
				var n int64
				tx.Model(&models.ItemIconGroup{}).Where("user_id = ? AND title = ?", userID, title).Count(&n)
				if n > 0 {
					r.Error = fmt.Sprintf("分组「%s」已存在", title)
					break
				}
				g := models.ItemIconGroup{Title: title, UserId: uint(userID), Sort: 9999, GroupType: "website"}
				if err := tx.Create(&g).Error; err != nil {
					return err
				}
				r.OK, r.GroupID, r.Title = true, int(g.ID), title
			case "ignore_link":
				var n int64
				tx.Model(&models.ItemIcon{}).Where("id = ? AND user_id = ?", c.ItemID, userID).Count(&n)
				if n != 1 {
					r.Error = "站已经不在了"
					break
				}
				SetLinkIgnored(tx, userID, c.ItemID, true)
				r.OK, r.ItemID = true, c.ItemID
			default:
				// 不认识的操作：明确失败，不写库
				r.Error = fmt.Sprintf("不认识的操作「%s」，没有执行", c.Op)
			}
			out = append(out, r)
		}
		after, err := snapshotItems(tx, userID)
		if err != nil {
			return err
		}
		if err := checkForeign(before, after, touched, created); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// checkForeign 卡片之外的站：分组必须不变、不能消失；多出来的站必须是本卡新建的
func checkForeign(before, after map[int]itemState, touched, created map[int]bool) error {
	for id, b := range before {
		if touched[id] {
			continue
		}
		a, ok := after[id]
		if !ok || a.gid != b.gid {
			return ErrForeignChange
		}
	}
	for id := range after {
		if _, ok := before[id]; !ok && !created[id] {
			return ErrForeignChange
		}
	}
	return nil
}

// ---------------- 结果记录 ----------------

// storedResults 读卡片上记录的结果
func storedResults(db *gorm.DB, id string, userID int) []ResultItem {
	var r models.AiProposal
	if db.Select("results").Where("id = ? AND user_id = ?", id, userID).Limit(1).Find(&r).Error != nil || r.Results == "" {
		return nil
	}
	var out []ResultItem
	_ = json.Unmarshal([]byte(r.Results), &out)
	return out
}

func mergeResults(old, add []ResultItem) []ResultItem {
	byIdx := map[int]int{}
	out := append([]ResultItem{}, old...)
	for i, r := range out {
		byIdx[r.Index] = i
	}
	for _, r := range add {
		if k, ok := byIdx[r.Index]; ok {
			// 服务端执行并核对过的条目：前端回报一律不能改（防止前端把 ✗ 报成 ✓、或自称已撤销）
			if out[k].Server {
				continue
			}
			out[k] = r
		} else {
			byIdx[r.Index] = len(out)
			out = append(out, r)
		}
	}
	return out
}

func statusOf(results []ResultItem) string {
	ok := 0
	for _, r := range results {
		if r.OK {
			ok++
		}
	}
	switch {
	case len(results) == 0 || ok == 0:
		return "failed"
	case ok == len(results):
		return "done"
	}
	return "partial"
}

// ---------------- 撤销 ----------------

// Undo 撤销服务端执行过的条目（只在执行后 UndoWindowMs 内）
func (s *Service) Undo(who Identity, id string) ([]ResultItem, error) {
	if who.Guest {
		return nil, ErrUserFacing{"访客不能修改面板"}
	}
	var row models.AiProposal
	if s.DB.Where("id = ? AND user_id = ?", id, who.UserID).Limit(1).Find(&row).Error != nil || row.ID == "" {
		return nil, ErrUserFacing{"确认卡不存在"}
	}
	if row.Status != "done" && row.Status != "partial" && row.Status != "executing" {
		return nil, ErrUserFacing{"这张卡没有可撤销的改动"}
	}
	if nowMs()-row.UpdatedAt > UndoWindowMs {
		return nil, ErrUserFacing{"已经超过撤销时限；删除的站可以在回收站恢复"}
	}
	p := GetProposal(s.DB, id, who.UserID)
	results := storedResults(s.DB, id, who.UserID)
	todo := map[int]bool{} // 本次要撤销的条目（results 下标）
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		for i, r := range results {
			if !r.OK || r.Undone || r.Index < 0 || r.Index >= len(p.Changes) {
				continue
			}
			c := p.Changes[r.Index]
			results[i].UndoError = ""
			var res *gorm.DB
			switch c.Op {
			case "add":
				if r.ItemID <= 0 {
					results[i].UndoError = "没有记录新站 id，没法撤销"
					continue
				}
				res = tx.Where("id = ? AND user_id = ?", r.ItemID, who.UserID).Delete(&models.ItemIcon{})
			case "delete":
				res = tx.Unscoped().Model(&models.ItemIcon{}).Where("id = ? AND user_id = ?", c.ItemID, who.UserID).Update("deleted_at", nil)
				if res.Error == nil {
					tx.Where("user_id = ? AND item_id = ?", who.UserID, c.ItemID).Delete(&models.SmartTrash{})
				}
			case "move", "edit", "fill_icon":
				if c.Snapshot == nil {
					results[i].UndoError = "没有改动前的快照，没法撤销"
					continue
				}
				up := map[string]any{"item_icon_group_id": c.Snapshot.GID}
				if c.Op == "edit" {
					up = map[string]any{"title": c.Snapshot.Title, "url": c.Snapshot.URL, "description": c.Snapshot.Description}
				} else if c.Op == "fill_icon" {
					up = map[string]any{"icon_json": c.Snapshot.IconJSON} // 只恢复图标这一列的快照
				}
				res = tx.Model(&models.ItemIcon{}).Where("id = ? AND user_id = ?", c.ItemID, who.UserID).Updates(up)
			case "ignore_link":
				SetLinkIgnored(tx, who.UserID, c.ItemID, false)
				todo[i] = true
				continue
			case "create_group":
				var n int64
				tx.Model(&models.ItemIcon{}).Where("user_id = ? AND item_icon_group_id = ?", who.UserID, r.GroupID).Count(&n)
				if r.GroupID <= 0 || n > 0 {
					results[i].UndoError = "分组里已经有站了，没有撤销新建分组"
					continue
				}
				res = tx.Where("id = ? AND user_id = ?", r.GroupID, who.UserID).Delete(&models.ItemIconGroup{})
			default:
				results[i].UndoError = "这一条不支持撤销"
				continue
			}
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 && c.Op != "edit" && c.Op != "fill_icon" {
				results[i].UndoError = "站或分组已经变了，没有撤回来"
				continue
			}
			todo[i] = true
		}
		return nil
	})
	if err != nil {
		return nil, ErrUserFacing{"撤销失败，面板没有变化：" + runeSlice(err.Error(), 80)}
	}
	// 回读核对：只有确实回到改动前的条目才标「已撤销」
	after, _ := LoadPanel(s.DB, who.UserID, false)
	ignored := IgnoredLinkIDs(s.DB, who.UserID)
	for i := range results {
		if !todo[i] {
			continue
		}
		if why := verifyUndo(after, ignored, p.Changes[results[i].Index], results[i]); why != "" {
			results[i].UndoError = why
			continue
		}
		results[i].Undone = true
	}
	b, _ := json.Marshal(results)
	s.DB.Model(&models.AiProposal{}).Where("id = ? AND user_id = ?", id, who.UserID).Update("results", string(b))
	return results, nil
}

// execSummary 给日志 / 测试看的简短描述
func execSummary(items []ExecItem) string {
	var parts []string
	for _, x := range items {
		st := "ok"
		if !x.OK {
			st = x.Error
		}
		parts = append(parts, fmt.Sprintf("%d:%s:%s", x.Index, x.Op, st))
	}
	return strings.Join(parts, ",")
}
