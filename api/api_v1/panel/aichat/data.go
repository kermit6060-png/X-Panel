package aichat

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"sun-panel/models"

	"gorm.io/gorm"
)

// PanelData 面板数据（已按身份过滤）。brief 接口、site_health 工具、smart 共用同一套口径。
type PanelData struct {
	Groups     []Group
	Items      []Item
	GroupNames map[int]string
	ItemByID   map[int]Item
	// 网页收藏类分组（不算“网站导航”的站，健康统计不计入）
	WebpageGroupIDs map[int]bool
}

// LoadPanel 读某个用户的分组和站。guest=true 时只留公开的网站导航分组：网页收藏和私密组一律不给访客。
// 软删除的站 / 分组由 gorm 自动排除（deleted_at IS NULL）。
func LoadPanel(db *gorm.DB, userID int, guest bool) (*PanelData, error) {
	var gs []models.ItemIconGroup
	if err := db.Where("user_id = ?", userID).Order("sort ASC, id ASC").Find(&gs).Error; err != nil {
		return nil, err
	}
	var is []models.ItemIcon
	if err := db.Where("user_id = ?", userID).Order("sort ASC, id ASC").Find(&is).Error; err != nil {
		return nil, err
	}
	d := &PanelData{GroupNames: map[int]string{}, ItemByID: map[int]Item{}, WebpageGroupIDs: map[int]bool{}}
	extraPrivate := privateByColumns(db, userID)
	for _, g := range gs {
		private := g.IsPrivate || extraPrivate[int(g.ID)]
		if guest && (private || g.GroupType == "webpage") {
			continue
		}
		grp := Group{ID: int(g.ID), Title: g.Title, GroupType: g.GroupType, IsPrivate: private}
		d.Groups = append(d.Groups, grp)
		d.GroupNames[grp.ID] = grp.Title
		if grp.GroupType == "webpage" {
			d.WebpageGroupIDs[grp.ID] = true
		}
	}
	for _, it := range is {
		if _, ok := d.GroupNames[it.ItemIconGroupId]; !ok {
			continue
		}
		item := Item{ID: int(it.ID), Title: it.Title, URL: it.Url, Description: it.Description, GID: it.ItemIconGroupId, IconJSON: it.IconJson}
		d.Items = append(d.Items, item)
		d.ItemByID[item.ID] = item
	}
	return d, nil
}

// NavStats 统一口径：“站/分组”只算网站导航；网页收藏单独计数。所有对用户说的数字都用这个。
type NavStatsT struct {
	Sites          int `json:"sites"`
	Groups         int `json:"groups"`
	Bookmarks      int `json:"bookmarks"`
	BookmarkGroups int `json:"bookmarkGroups"`
}

func (d *PanelData) NavStats() NavStatsT {
	nav := 0
	for _, g := range d.Groups {
		if g.GroupType != "webpage" {
			nav++
		}
	}
	sites := 0
	for _, it := range d.Items {
		if !d.WebpageGroupIDs[it.GID] {
			sites++
		}
	}
	return NavStatsT{Sites: sites, Groups: nav, Bookmarks: len(d.Items) - sites, BookmarkGroups: len(d.Groups) - nav}
}

func (d *PanelData) CountInGroup(gid int) int {
	n := 0
	for _, it := range d.Items {
		if it.GID == gid {
			n++
		}
	}
	return n
}

func (d *PanelData) ToRef(it Item) SiteRef {
	return SiteRef{ID: it.ID, Title: it.Title, URL: it.URL, Description: it.Description, GroupID: it.GID, GroupName: d.GroupNames[it.GID]}
}

// HasIcon 口径与首页渲染（ItemIcon 组件）一致，π 版 hasIcon 同口径（2026-12-20 统一）：
//   - itemType 1（文字图标）：text 非空才算有
//   - itemType 2（图片）：src 非空才算有（缺 itemType 但有 src 的历史数据也按图片算）
//   - itemType 3（在线 Iconify）：text 非空才算有
//
// 原来「src 或 text 任一非空就算有」：itemType=2 只有 text、或 itemType=1 只有 src 的站，首页显示的是空占位，
// 体检却说有图标，补图标卡也不会出现；补图标“成功”的核对也会被一个文字占位糊弄过去。
func HasIcon(it Item) bool { return IconJSONHasIcon(it.IconJSON) }

// HasImageIcon 真正的图片图标（字母/文字图标不算）。补图标只看这个：字母图标不算“已经有图标”
func HasImageIcon(it Item) bool {
	var ic map[string]any
	if json.Unmarshal([]byte(orDefault(it.IconJSON, "{}")), &ic) != nil || ic == nil {
		return false
	}
	src, _ := ic["src"].(string)
	t := 0
	switch v := ic["itemType"].(type) {
	case float64:
		t = int(v)
	case string:
		fmt.Sscanf(v, "%d", &t)
	}
	return t != 1 && t != 3 && strings.TrimSpace(src) != ""
}

// IconJSONHasIcon 见 HasIcon
func IconJSONHasIcon(raw string) bool {
	var ic map[string]any
	if json.Unmarshal([]byte(orDefault(raw, "{}")), &ic) != nil || ic == nil {
		return false
	}
	src, _ := ic["src"].(string)
	text, _ := ic["text"].(string)
	src, text = strings.TrimSpace(src), strings.TrimSpace(text)
	t := 0
	switch v := ic["itemType"].(type) {
	case float64:
		t = int(v)
	case string:
		fmt.Sscanf(v, "%d", &t)
	}
	switch t {
	case 1, 3:
		return text != ""
	case 2:
		return src != ""
	}
	return src != ""
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

type Health struct {
	Total           int
	NavTotal        int
	NoDescription   []Item
	NoIcon          []Item
	DuplicateGroups [][]Item
}

// NavItems 网站导航分组里的站（体检、查重、死链检测、管家共用这一个站集合，QA r2 #7）。
// 已软删（回收站里）的站 LoadPanel 就没读进来；网页收藏分组的条目不算。
func (d *PanelData) NavItems() []Item {
	out := make([]Item, 0, len(d.Items))
	for _, it := range d.Items {
		if !d.WebpageGroupIDs[it.GID] {
			out = append(out, it)
		}
	}
	return out
}

// ComputeHealth 统一口径：缺描述/缺图标/查重都只算网站导航分组（QA r2 #7：体检说 117、查重说 118，
// 多出来的那个是网页收藏里的条目）。Total 仍是全部条目，NavTotal 是网站导航站数。
func (d *PanelData) ComputeHealth() Health {
	h := Health{Total: len(d.Items)}
	byURL := map[string][]Item{}
	var order []string
	for _, it := range d.Items {
		if d.WebpageGroupIDs[it.GID] {
			continue
		}
		h.NavTotal++
		if strings.TrimSpace(it.Description) == "" {
			h.NoDescription = append(h.NoDescription, it)
		}
		if !HasIcon(it) {
			h.NoIcon = append(h.NoIcon, it)
		}
		if it.URL == "" {
			continue
		}
		k := NormalizeURLForDup(it.URL)
		if _, ok := byURL[k]; !ok {
			order = append(order, k)
		}
		byURL[k] = append(byURL[k], it)
	}
	for _, k := range order {
		if len(byURL[k]) > 1 {
			h.DuplicateGroups = append(h.DuplicateGroups, byURL[k])
		}
	}
	return h
}

func (d *PanelData) FindByURL(url string) (Item, bool) {
	k := NormalizeURLForDup(url)
	for _, it := range d.Items {
		if it.URL != "" && NormalizeURLForDup(it.URL) == k {
			return it, true
		}
	}
	return Item{}, false
}

// NormalizeURLForDup 与 panel 包里的 normalizeURLForDup 一致（查重口径）。
func NormalizeURLForDup(raw string) string {
	u := strings.TrimSpace(strings.ToLower(raw))
	u = strings.TrimPrefix(u, "https://")
	u = strings.TrimPrefix(u, "http://")
	u = strings.TrimPrefix(u, "www.")
	u = strings.TrimSuffix(u, "/")
	return u
}

// OwnerIDs 面板主人列表（定时任务用）。
func OwnerIDs(db *gorm.DB) []int {
	var ids []uint
	db.Model(&models.ItemIcon{}).Distinct("user_id").Pluck("user_id", &ids)
	out := make([]int, 0, len(ids))
	for _, id := range ids {
		if id > 0 {
			out = append(out, int(id))
		}
	}
	sort.Ints(out)
	return out
}

// privateByColumns 兜底识别“私密分组”（QA r2 #6：brief 的 privateGroups 报 0）。
// 正常情况下 models.ItemIconGroup.IsPrivate 就够了；如果实际库里私密标记存的是别的列名
// （private / visibility='private' 等，各版本前端写法不一），这里按原始列再认一次。
// 只会把更多分组当成私密（对访客隐藏），不会把私密组放出来。
func privateByColumns(db *gorm.DB, userID int) map[int]bool {
	out := map[int]bool{}
	var rows []map[string]any
	if err := db.Model(&models.ItemIconGroup{}).Where("user_id = ?", userID).Find(&rows).Error; err != nil {
		return out
	}
	for _, r := range rows {
		id := dbInt(r["id"])
		if id <= 0 {
			continue
		}
		for _, k := range []string{"is_private", "private", "isPrivate", "IsPrivate"} {
			if v, ok := r[k]; ok && truthyDB(v) {
				out[id] = true
			}
		}
		if v, ok := r["visibility"]; ok && strings.EqualFold(strings.TrimSpace(str(v)), "private") {
			out[id] = true
		}
	}
	return out
}

// truthyDB 数据库里的布尔：bool / 整数 / "1" / "true" / []byte
func truthyDB(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case int64:
		return x != 0
	case int:
		return x != 0
	case int32:
		return x != 0
	case uint8:
		return x != 0
	case float64:
		return x != 0
	case []byte:
		s := strings.ToLower(strings.TrimSpace(string(x)))
		return s == "1" || s == "true" || s == "t"
	case string:
		s := strings.ToLower(strings.TrimSpace(x))
		return s == "1" || s == "true" || s == "t"
	}
	return false
}

func dbInt(v any) int {
	switch x := v.(type) {
	case uint64:
		return int(x)
	case uint32:
		return int(x)
	case uint:
		return int(x)
	case int32:
		return int(x)
	case []byte:
		return num(string(x))
	}
	return num(v)
}
