// Package smart 命令面板 + 后台管家（对应 π-Panel worker/smart）。都不经过大模型对话。
// 所有路由都挂在公开模式下：访客只能拿索引/语义补充（看不到网页收藏和私密组），其余主人专用。
package smart

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"sun-panel/api/api_v1/panel/aichat"
	"sun-panel/models"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func nowMs() int64 { return time.Now().UnixMilli() }

// ---------------- 限流 ----------------

var (
	memMu   sync.Mutex
	memHits = map[string][]int64{}
)

// MemLimited 进程内简易限流（挡误触和脚本刷）
func MemLimited(key string, limit int, windowSec int) bool {
	memMu.Lock()
	defer memMu.Unlock()
	now := nowMs()
	var arr []int64
	for _, t := range memHits[key] {
		if now-t < int64(windowSec)*1000 {
			arr = append(arr, t)
		}
	}
	if len(arr) >= limit {
		memHits[key] = arr
		return true
	}
	memHits[key] = append(arr, now)
	if len(memHits) > 5000 {
		memHits = map[string][]int64{}
	}
	return false
}

// DBLimited 持久化限流（固定窗口，rate_bucket 表），表不存在时放行。
func DBLimited(db *gorm.DB, key string, limit int, windowSec int) bool {
	if MemLimited(key, limit, windowSec) {
		return true
	}
	win := time.Now().Unix() / int64(windowSec)
	err := db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "k"}, {Name: "win"}},
		DoUpdates: clause.Assignments(map[string]any{"n": gorm.Expr("rate_bucket.n + 1")}),
	}).Create(&models.RateBucket{K: key, Win: win, N: 1}).Error
	if err != nil {
		return false
	}
	var b models.RateBucket
	db.Where("k = ? AND win = ?", key, win).Limit(1).Find(&b)
	if time.Now().UnixNano()%50 == 0 {
		db.Where("win < ?", win-2).Delete(&models.RateBucket{})
	}
	return b.N > int64(limit)
}

// ---------------- 索引 / 语义 / 粘贴网址 ----------------

type IndexItem struct {
	ID int    `json:"id"`
	T  string `json:"t"`
	U  string `json:"u"`
	D  string `json:"d"`
	G  int    `json:"g"`
	I  string `json:"i"`
	F  int64  `json:"f"`
	W  int    `json:"w"`
}

type IndexGroup struct {
	ID    int    `json:"id"`
	Title string `json:"title"`
}

type PaletteIndex struct {
	Etag    string              `json:"etag"`
	Groups  []IndexGroup        `json:"groups"`
	Items   []IndexItem         `json:"items"`
	Aliases map[string][]string `json:"aliases"`
}

func iconSrc(iconJSON string) string {
	var ic map[string]any
	if json.Unmarshal([]byte(iconJSON), &ic) != nil {
		return ""
	}
	s, _ := ic["src"].(string)
	return s
}

func runeSlice(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

// BuildIndex 精简索引。f = 近 30 天点击热度（访客为 0）。热度不进 etag。
func BuildIndex(db *gorm.DB, userID int, guest bool) (*PaletteIndex, error) {
	d, err := aichat.LoadPanel(db, userID, guest)
	if err != nil {
		return nil, err
	}
	freq := map[int]int64{}
	if !guest {
		type row struct {
			ItemId int
			N      int64
		}
		var rows []row
		db.Model(&models.ItemUsage{}).Select("item_id, SUM(count) AS n").Where("user_id = ? AND last_at > ?", userID, nowMs()-30*86400_000).Group("item_id").Scan(&rows)
		for _, r := range rows {
			freq[r.ItemId] = r.N
		}
	}
	idx := &PaletteIndex{Groups: []IndexGroup{}, Items: []IndexItem{}, Aliases: aichat.SiteAliases}
	var etagSrc []any
	for _, g := range d.Groups {
		idx.Groups = append(idx.Groups, IndexGroup{ID: g.ID, Title: g.Title})
	}
	for _, it := range d.Items {
		w := 0
		if d.WebpageGroupIDs[it.GID] {
			w = 1
		}
		ii := IndexItem{ID: it.ID, T: it.Title, U: it.URL, D: runeSlice(it.Description, 120), G: it.GID, I: iconSrc(it.IconJSON), F: freq[it.ID], W: w}
		idx.Items = append(idx.Items, ii)
		etagSrc = append(etagSrc, []any{ii.ID, ii.T, ii.U, ii.D, ii.G, ii.I, ii.W})
	}
	b, _ := json.Marshal([]any{idx.Groups, etagSrc})
	idx.Etag = sha16(string(b))
	return idx, nil
}

type SemanticHit struct {
	ID    int     `json:"id"`
	Score float64 `json:"score"`
	Match string  `json:"match"`
}

// Semantic 只作补充：语义分要够高，且不明显落后于第一名
func Semantic(ctx context.Context, db *gorm.DB, userID int, guest bool, q string, cfg aichat.AIConfig) []SemanticHit {
	d, err := aichat.LoadPanel(db, userID, guest)
	if err != nil {
		return []SemanticHit{}
	}
	hits := aichat.NewSiteSearch(ctx, db, userID, cfg, d).Search(q, 8)
	top := 0.0
	for _, h := range hits {
		if h.Semantic > top {
			top = h.Semantic
		}
	}
	out := []SemanticHit{}
	for _, h := range hits {
		if h.Semantic > 0 && h.Semantic >= 0.35 && h.Semantic >= top*0.85 {
			out = append(out, SemanticHit{ID: h.Item.ID, Score: h.Semantic, Match: h.Match})
		}
	}
	return out
}

type GroupSuggestion struct {
	GroupID int     `json:"groupId"`
	Title   string  `json:"title"`
	Score   float64 `json:"score"`
	Why     string  `json:"why"`
}

type InspectResult struct {
	URL         string            `json:"url"`
	Duplicate   *aichat.SiteRef   `json:"duplicate"`
	Title       string            `json:"title"`
	Description string            `json:"description"`
	Reachable   bool              `json:"reachable"`
	Suggestions []GroupSuggestion `json:"suggestions"`
}

func hostOf(raw string) string {
	u, err := aichat.CheckPublicURL(raw)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(u.Hostname(), "www.")
}

// Inspect 粘贴网址：查重 + 抓标题描述 + 推荐分组（向量对比分组中心，偏好里的默认分组优先）。
func Inspect(ctx context.Context, db *gorm.DB, userID int, raw string, cfg aichat.AIConfig) (*InspectResult, error) {
	u, err := aichat.CheckPublicURL(raw)
	if err != nil {
		return nil, err
	}
	url := u.String()
	d, err := aichat.LoadPanel(db, userID, false)
	if err != nil {
		return nil, errors.New("读取面板数据失败")
	}
	res := &InspectResult{URL: url, Suggestions: []GroupSuggestion{}}
	if dup, ok := d.FindByURL(url); ok {
		r := d.ToRef(dup)
		res.Duplicate = &r
	}
	if r, err := aichat.SafeFetch(ctx, url, aichat.SafeFetchOptions{Timeout: 6 * time.Second, MaxBytes: 200_000}); err == nil {
		res.Reachable = r.Status > 0 && r.Status < 400
		if strings.Contains(r.ContentType, "html") {
			m := aichat.PageMeta(r.Text)
			res.Title = runeSlice(m.Title, 60)
			res.Description = runeSlice(m.Description, 120)
		}
	}
	if res.Title == "" {
		res.Title = hostOf(url)
	}
	res.Suggestions = suggestGroups(ctx, db, userID, d, res.Title+" "+res.Description+" "+hostOf(url), cfg)
	return res, nil
}

func suggestGroups(ctx context.Context, db *gorm.DB, userID int, d *aichat.PanelData, summary string, cfg aichat.AIConfig) []GroupSuggestion {
	type sc struct {
		score float64
		why   string
	}
	out := map[int]sc{}
	var order []int
	set := func(id int, v sc) {
		if _, ok := out[id]; !ok {
			order = append(order, id)
		}
		out[id] = v
	}
	var nav []aichat.Group
	for _, g := range d.Groups {
		if g.GroupType != "webpage" {
			nav = append(nav, g)
		}
	}
	// 1. 偏好：“新站默认放到 xx”
	for _, p := range aichat.ListPrefs(db, userID) {
		kv := p.K + p.V
		if !strings.Contains(kv, "默认") && !strings.Contains(kv, "新站") && !strings.Contains(kv, "添加") {
			continue
		}
		for _, g := range nav {
			if strings.Contains(p.V+p.K, g.Title) {
				set(g.ID, sc{1, "你设的默认分组"})
				break
			}
		}
	}
	// 2. 向量：页面摘要 vs 各分组中心
	s := aichat.NewSiteSearch(ctx, db, userID, cfg, d)
	if qv := s.EmbedText(summary); qv != nil {
		cents := s.GroupCentroids()
		for _, g := range nav {
			c, ok := cents[g.ID]
			if !ok {
				continue
			}
			if _, has := out[g.ID]; !has {
				set(g.ID, sc{aichat.Cosine(qv, c), "和这组的站最像"})
			}
		}
	}
	// 3. 兜底：分组名出现在标题/描述里
	low := strings.ToLower(summary)
	for _, g := range nav {
		if _, has := out[g.ID]; !has && g.Title != "" && strings.Contains(low, strings.ToLower(g.Title)) {
			set(g.ID, sc{0.3, "名称匹配"})
		}
	}
	sort.SliceStable(order, func(i, j int) bool { return out[order[i]].score > out[order[j]].score })
	res := []GroupSuggestion{}
	for i, id := range order {
		if i >= 3 {
			break
		}
		res = append(res, GroupSuggestion{GroupID: id, Title: d.GroupNames[id], Score: math.Round(out[id].score*100) / 100, Why: out[id].why})
	}
	return res
}

// ---------------- 点击统计 / 此刻常用 ----------------

func RecordClick(db *gorm.DB, userID, itemID, hour int, weekend bool) error {
	if hour < 0 || hour > 23 {
		hour = time.Now().UTC().Hour()
	}
	w := 0
	if weekend {
		w = 1
	}
	return db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}, {Name: "item_id"}, {Name: "hour"}, {Name: "weekend"}},
		DoUpdates: clause.Assignments(map[string]any{"count": gorm.Expr("item_usage.count + 1"), "last_at": nowMs()}),
	}).Create(&models.ItemUsage{UserId: uint(userID), ItemId: itemID, Hour: hour, Weekend: w, Count: 1, LastAt: nowMs()}).Error
}

type SuggestRow struct {
	aichat.SiteRef
	Score float64 `json:"score"`
}

// Suggest 同类日子（工作日/周末）里当前小时 ±1 的点击，按最近使用衰减（半衰期 14 天）
func Suggest(db *gorm.DB, userID int, hour int, weekend bool, limit int) []SuggestRow {
	d, err := aichat.LoadPanel(db, userID, false)
	if err != nil {
		return []SuggestRow{}
	}
	var rows []models.ItemUsage
	db.Where("user_id = ?", userID).Find(&rows)
	now := float64(nowMs())
	score := map[int]float64{}
	for _, r := range rows {
		if _, ok := d.ItemByID[r.ItemId]; !ok {
			continue
		}
		decay := math.Pow(0.5, (now-float64(r.LastAt))/(14*86400_000))
		dh := int(math.Abs(float64(r.Hour - hour)))
		if 24-dh < dh {
			dh = 24 - dh
		}
		timeW := 0.08
		switch {
		case dh == 0:
			timeW = 1
		case dh == 1:
			timeW = 0.6
		case dh <= 3:
			timeW = 0.25
		}
		dayW := 0.4
		if (r.Weekend == 1) == weekend {
			dayW = 1
		}
		score[r.ItemId] += float64(r.Count) * decay * timeW * dayW
	}
	ids := make([]int, 0, len(score))
	for id := range score {
		ids = append(ids, id)
	}
	sort.SliceStable(ids, func(i, j int) bool {
		if score[ids[i]] != score[ids[j]] {
			return score[ids[i]] > score[ids[j]]
		}
		return ids[i] < ids[j]
	})
	out := []SuggestRow{}
	for i, id := range ids {
		if i >= limit {
			break
		}
		out = append(out, SuggestRow{SiteRef: d.ToRef(d.ItemByID[id]), Score: math.Round(score[id]*100) / 100})
	}
	return out
}

type staleRes struct {
	Ready bool
	Items []aichat.Item
}

// StaleItems 很久没点过的站（统计开始满 60 天才给结论）
func StaleItems(db *gorm.DB, userID int, days int) staleRes {
	var first struct{ T *int64 }
	db.Model(&models.ItemUsage{}).Select("MIN(last_at) AS t").Where("user_id = ?", userID).Scan(&first)
	if first.T == nil || nowMs()-*first.T < 60*86400_000 {
		return staleRes{}
	}
	d, err := aichat.LoadPanel(db, userID, false)
	if err != nil {
		return staleRes{}
	}
	type row struct {
		ItemId int
		T      int64
	}
	var rows []row
	db.Model(&models.ItemUsage{}).Select("item_id, MAX(last_at) AS t").Where("user_id = ?", userID).Group("item_id").Scan(&rows)
	last := map[int]int64{}
	for _, r := range rows {
		last[r.ItemId] = r.T
	}
	cutoff := nowMs() - int64(days)*86400_000
	out := staleRes{Ready: true}
	for _, it := range d.Items {
		if last[it.ID] < cutoff {
			out.Items = append(out.Items, it)
		}
	}
	return out
}
