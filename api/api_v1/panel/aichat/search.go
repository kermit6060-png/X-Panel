package aichat

// 检索层（对应 CF 版 search.ts）：关键词（中文二元组 + 英文词 + 别名 + 轻度拼写容错）与向量各排一次名，RRF 融合。
// 不用绝对分数阈值判断“相关/不相关”，返回 top-k 让模型判断。

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"sun-panel/models"

	"gorm.io/gorm"
)

type EmbedTarget struct {
	URL, Model, Key, Kind string // Kind: workers | openai
}

// EmbedTargetOf 向量模型：workers-ai 走 bge-m3（BaseURL 换模型名）；openai 兼容走 {base}/embeddings；其余不支持（纯关键词）。
func EmbedTargetOf(cfg AIConfig) *EmbedTarget {
	base := strings.TrimRight(CleanValue(cfg.BaseURL), "/")
	if base == "" {
		return nil
	}
	if cfg.Provider == "workers-ai" {
		i := strings.LastIndex(base, "/ai/run/")
		if i < 0 {
			return nil
		}
		return &EmbedTarget{URL: base[:i] + "/ai/run/@cf/baai/bge-m3", Model: "@cf/baai/bge-m3", Key: CleanValue(cfg.APIKey), Kind: "workers"}
	}
	if cfg.Provider == "openai" || cfg.Provider == "" {
		root := strings.TrimSuffix(base, "/chat/completions")
		return &EmbedTarget{URL: root + "/embeddings", Model: "text-embedding-3-small", Key: CleanValue(cfg.APIKey), Kind: "openai"}
	}
	return nil
}

// Embed 失败返回 nil（检索降级为纯关键词）。
func Embed(ctx context.Context, t *EmbedTarget, texts []string) [][]float64 {
	if t == nil || len(texts) == 0 {
		return nil
	}
	var payload any
	if t.Kind == "workers" {
		payload = map[string]any{"text": texts}
	} else {
		payload = map[string]any{"model": t.Model, "input": texts}
	}
	b, _ := json.Marshal(payload)
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", t.URL, bytes.NewReader(b))
	if err != nil {
		return nil
	}
	req.Header.Set("Content-Type", "application/json")
	if t.Key != "" {
		req.Header.Set("Authorization", "Bearer "+t.Key)
	}
	resp, err := LLMClient.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil
	}
	var w struct {
		Result struct {
			Data [][]float64 `json:"data"`
		} `json:"result"`
		Data []struct {
			Embedding []float64 `json:"embedding"`
		} `json:"data"`
	}
	if json.NewDecoder(resp.Body).Decode(&w) != nil {
		return nil
	}
	if t.Kind == "workers" && len(w.Result.Data) == len(texts) {
		return w.Result.Data
	}
	if t.Kind != "workers" && len(w.Data) == len(texts) {
		out := make([][]float64, len(texts))
		for i, d := range w.Data {
			out[i] = d.Embedding
		}
		return out
	}
	return nil
}

func Cosine(a, b []float64) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		dot += a[i] * b[i]
		na += a[i] * a[i]
		nb += b[i] * b[i]
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / math.Sqrt(na*nb)
}

func searchHost(raw string) string {
	u, err := url.Parse(raw)
	if err == nil && u.Hostname() != "" {
		return strings.TrimPrefix(u.Hostname(), "www.")
	}
	s := strings.TrimPrefix(strings.TrimPrefix(raw, "https://"), "http://")
	return strings.SplitN(s, "/", 2)[0]
}

type SiteSearch struct {
	db     *gorm.DB
	userID int
	target *EmbedTarget
	d      *PanelData
	ctx    context.Context
	vecs   map[int][]float64
	// EmbedTimeout 单次向量请求时限（对话里默认 2.5 秒，XPANEL_AI_EMBED_TIMEOUT）；0 = 30 秒
	EmbedTimeout time.Duration
	// embedDown 本轮向量接口已失败/超时过：后面直接走纯关键词，不再等（v3.4）
	embedDown bool
}

// embed 带本轮熔断的向量请求：失败一次后本轮不再请求
func (s *SiteSearch) embed(texts []string) [][]float64 {
	if s.embedDown || s.target == nil {
		return nil
	}
	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if s.EmbedTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, s.EmbedTimeout)
		defer cancel()
	}
	v := Embed(ctx, s.target, texts)
	if v == nil {
		s.embedDown = true
	}
	return v
}

func NewSiteSearch(ctx context.Context, db *gorm.DB, userID int, cfg AIConfig, d *PanelData) *SiteSearch {
	return &SiteSearch{db: db, userID: userID, target: EmbedTargetOf(cfg), d: d, ctx: ctx}
}

func (s *SiteSearch) docText(it Item) string {
	return strings.TrimSpace(it.Title + " " + it.Description + " " + s.d.GroupNames[it.GID] + " " + searchHost(it.URL))
}

// Vectors 懒加载向量；hash 含模型名，换模型会自动重算。单次最多补 100 个。
func (s *SiteSearch) Vectors() map[int][]float64 {
	if s.vecs != nil {
		return s.vecs
	}
	s.vecs = map[int][]float64{}
	if s.target == nil {
		return s.vecs
	}
	var rows []models.ItemEmbedding
	s.db.Where("user_id = ?", s.userID).Find(&rows)
	byItem := map[int]models.ItemEmbedding{}
	for _, r := range rows {
		byItem[r.ItemId] = r
	}
	type todo struct {
		id         int
		text, hash string
	}
	var list []todo
	for _, it := range s.d.Items {
		text := s.docText(it)
		hash := sha16(s.target.Model + "|" + text)
		if r, ok := byItem[it.ID]; ok && r.Hash == hash {
			var v []float64
			if json.Unmarshal([]byte(r.Vector), &v) == nil && len(v) > 0 {
				s.vecs[it.ID] = v
				continue
			}
		}
		list = append(list, todo{it.ID, text, hash})
	}
	if len(list) > 100 {
		list = list[:100]
	}
	for start := 0; start < len(list); start += 50 {
		end := start + 50
		if end > len(list) {
			end = len(list)
		}
		batch := list[start:end]
		texts := make([]string, len(batch))
		for i, b := range batch {
			texts[i] = b.text
		}
		vs := s.embed(texts)
		if vs == nil {
			break
		}
		for i, b := range batch {
			s.vecs[b.id] = vs[i]
			vj, _ := json.Marshal(vs[i])
			row := models.ItemEmbedding{UserId: uint(s.userID), ItemId: b.id}
			s.db.Where("user_id = ? AND item_id = ?", s.userID, b.id).
				Assign(map[string]any{"hash": b.hash, "vector": string(vj)}).
				FirstOrCreate(&row)
		}
	}
	return s.vecs
}

var (
	reEnWord = regexp.MustCompile(`[a-z0-9][a-z0-9.\-]*`)
	reCJKRun = regexp.MustCompile(`[\x{4E00}-\x{9FFF}]+`)
	reEn4    = regexp.MustCompile(`^[a-z]{4,}$`)
	reSplit  = regexp.MustCompile(`[^a-z0-9]+`)
)

func (s *SiteSearch) tokens(query string) []string {
	q := strings.TrimSpace(strings.ToLower(query))
	seen := map[string]bool{}
	var out []string
	add := func(t string) {
		if !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	aliasKeys := make([]string, 0, len(SiteAliases))
	for k := range SiteAliases {
		aliasKeys = append(aliasKeys, k)
	}
	sort.Strings(aliasKeys)
	for _, a := range aliasKeys {
		if strings.Contains(q, strings.ToLower(a)) {
			for _, t := range SiteAliases[a] {
				add(t)
			}
		}
	}
	for _, w := range reEnWord.FindAllString(q, -1) {
		if len(w) >= 2 {
			add(w)
		}
	}
	for _, run := range reCJKRun.FindAllString(q, -1) {
		r := []rune(run)
		if len(r) == 1 {
			add(run)
		}
		for i := 0; i+1 < len(r); i++ {
			add(string(r[i : i+2]))
		}
	}
	return out
}

func (s *SiteSearch) keywordScore(it Item, toks []string) int {
	title := strings.ToLower(it.Title)
	rest := strings.ToLower(it.Description + " " + searchHost(it.URL) + " " + s.d.GroupNames[it.GID])
	score := 0
	for _, t := range toks {
		if strings.Contains(title, t) {
			score += 3
		} else if strings.Contains(rest, t) {
			score++
		} else if reEn4.MatchString(t) {
			for _, w := range reSplit.Split(title, -1) {
				if len(w) >= 4 && near(w, t) {
					score += 2
					break
				}
			}
		}
	}
	return score
}

type SearchHit struct {
	Item     Item
	Match    string
	Semantic float64
}

type scored struct {
	item Item
	s    float64
}

func (s *SiteSearch) semRank(qv []float64) []scored {
	vecs := s.Vectors()
	var out []scored
	for _, it := range s.d.Items {
		if v, ok := vecs[it.ID]; ok {
			out = append(out, scored{it, Cosine(qv, v)})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].s > out[j].s })
	return out
}

func (s *SiteSearch) Search(query string, limit int) []SearchHit {
	if limit <= 0 {
		limit = 8
	}
	toks := s.tokens(query)
	var kw []scored
	for _, it := range s.d.Items {
		if sc := s.keywordScore(it, toks); sc > 0 {
			kw = append(kw, scored{it, float64(sc)})
		}
	}
	sort.SliceStable(kw, func(i, j int) bool { return kw[i].s > kw[j].s })
	var sem []scored
	if vecs := s.Vectors(); len(vecs) > 0 && s.target != nil {
		if qv := s.embed([]string{query}); qv != nil {
			sem = s.semRank(qv[0])
			if len(sem) > limit*2 {
				sem = sem[:limit*2]
			}
		}
	}
	type fused struct {
		item Item
		rrf  float64
		kw   bool
		sem  float64
	}
	m := map[int]*fused{}
	var order []int
	for r, x := range kw {
		if r >= limit*2 {
			break
		}
		m[x.item.ID] = &fused{item: x.item, rrf: 1 / float64(60+r), kw: true}
		order = append(order, x.item.ID)
	}
	for r, x := range sem {
		cur, ok := m[x.item.ID]
		if !ok {
			cur = &fused{item: x.item}
			m[x.item.ID] = cur
			order = append(order, x.item.ID)
		}
		cur.rrf += 1 / float64(60+r)
		cur.sem = x.s
	}
	list := make([]*fused, 0, len(order))
	for _, id := range order {
		list = append(list, m[id])
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].rrf > list[j].rrf })
	if len(list) > limit {
		list = list[:limit]
	}
	out := make([]SearchHit, len(list))
	for i, x := range list {
		match := "语义"
		if x.kw && x.sem != 0 {
			match = "关键词+语义"
		} else if x.kw {
			match = "关键词"
		}
		out[i] = SearchHit{Item: x.item, Match: match, Semantic: round2(x.sem)}
	}
	return out
}

type TopicSearchHit struct {
	Item     Item
	Why      string
	Strong   bool
	Semantic float64
	rank     float64
}

// TopicSearch 类别召回（列举类问题用）：扫全部分组。
// 关键词层才算“确定”；向量层只补“可能”，因为站的向量里含分组名，同组的非同类站会被拉近。
func (s *SiteSearch) TopicSearch(query string, limit int) []TopicSearchHit {
	kw := TopicKeywordHits(s.d, query)
	m := map[int]*TopicSearchHit{}
	var order []int
	for _, h := range kw {
		m[h.Item.ID] = &TopicSearchHit{Item: h.Item, Why: h.Why, Strong: h.Score >= 2, rank: float64(h.Score * 10)}
		order = append(order, h.Item.ID)
	}
	if vecs := s.Vectors(); len(vecs) > 0 && s.target != nil {
		if qv := s.embed([]string{query + " 网站"}); qv != nil {
			sem := s.semRank(qv[0])
			top := 0.0
			if len(sem) > 0 {
				top = sem[0].s
			}
			floor := math.Max(0.5, top-0.08)
			for _, x := range sem {
				if cur, ok := m[x.item.ID]; ok {
					cur.Semantic = round2(x.s)
					cur.rank += x.s * 10
					continue
				}
				if x.s < floor || len(m) >= limit*2 {
					continue
				}
				m[x.item.ID] = &TopicSearchHit{Item: x.item, Why: "意思相近", Semantic: round2(x.s), rank: x.s * 10}
				order = append(order, x.item.ID)
			}
		}
	}
	list := make([]TopicSearchHit, 0, len(order))
	for _, id := range order {
		list = append(list, *m[id])
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].Strong != list[j].Strong {
			return list[i].Strong
		}
		return list[i].rank > list[j].rank
	})
	if len(list) > limit {
		list = list[:limit]
	}
	return list
}

// EmbedText 任意文本的向量（命令面板“推荐分组”用）
func (s *SiteSearch) EmbedText(text string) []float64 {
	if s.target == nil {
		return nil
	}
	v := s.embed([]string{runeSlice(text, 2000)})
	if v == nil {
		return nil
	}
	return v[0]
}

// GroupCentroids 每个分组的向量中心
func (s *SiteSearch) GroupCentroids() map[int][]float64 {
	vecs := s.Vectors()
	sums := map[int][]float64{}
	cnt := map[int]int{}
	for _, it := range s.d.Items {
		v, ok := vecs[it.ID]
		if !ok {
			continue
		}
		cur := sums[it.GID]
		if cur == nil {
			cur = make([]float64, len(v))
		}
		if len(cur) != len(v) {
			continue
		}
		for i, x := range v {
			cur[i] += x
		}
		sums[it.GID] = cur
		cnt[it.GID]++
	}
	for g, v := range sums {
		for i := range v {
			v[i] /= float64(cnt[g])
		}
	}
	return sums
}

type SimilarHit struct {
	Item     Item
	Semantic float64
}

func (s *SiteSearch) SimilarTo(itemID, limit int) []SimilarHit {
	vecs := s.Vectors()
	tv, ok := vecs[itemID]
	if !ok {
		return nil
	}
	var out []SimilarHit
	for _, it := range s.d.Items {
		if it.ID == itemID {
			continue
		}
		if v, ok := vecs[it.ID]; ok {
			out = append(out, SimilarHit{it, round2(Cosine(tv, v))})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Semantic > out[j].Semantic })
	if len(out) > limit {
		out = out[:limit]
	}
	if out == nil {
		out = []SimilarHit{}
	}
	return out
}

// near 编辑距离 ≤ 1
func near(a, b string) bool {
	if math.Abs(float64(len(a)-len(b))) > 1 {
		return false
	}
	d := make([][]int, len(a)+1)
	for i := range d {
		d[i] = make([]int, len(b)+1)
		d[i][0] = i
	}
	for j := 0; j <= len(b); j++ {
		d[0][j] = j
	}
	for i := 1; i <= len(a); i++ {
		for j := 1; j <= len(b); j++ {
			c := 1
			if a[i-1] == b[j-1] {
				c = 0
			}
			d[i][j] = min3(d[i-1][j]+1, d[i][j-1]+1, d[i-1][j-1]+c)
		}
	}
	return d[len(a)][len(b)] <= 1
}

func min3(a, b, c int) int {
	if b < a {
		a = b
	}
	if c < a {
		a = c
	}
	return a
}

// CachedVectors 只读已经算好的向量，不现场补算（整理建议要在几秒内出结果，不能等向量接口）。
// 已经被 Vectors() 加载过时直接复用。
func (s *SiteSearch) CachedVectors() map[int][]float64 {
	if s.vecs != nil {
		return s.vecs
	}
	out := map[int][]float64{}
	if s.target == nil || s.db == nil {
		return out
	}
	var rows []models.ItemEmbedding
	s.db.Where("user_id = ?", s.userID).Find(&rows)
	byItem := map[int]models.ItemEmbedding{}
	for _, r := range rows {
		byItem[r.ItemId] = r
	}
	for _, it := range s.d.Items {
		r, ok := byItem[it.ID]
		if !ok || r.Hash != sha16(s.target.Model+"|"+s.docText(it)) {
			continue
		}
		var v []float64
		if json.Unmarshal([]byte(r.Vector), &v) == nil && len(v) > 0 {
			out[it.ID] = v
		}
	}
	return out
}
