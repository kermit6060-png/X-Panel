package panel

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"sun-panel/api/api_v1/common/base"
	"sun-panel/global"
	"sun-panel/models"

	"github.com/gin-gonic/gin"
)

// AI 对话：语义检索（bge-m3 向量 + 关键词混合）+ 对话 + 动作确认卡。
// 模型不直接改数据：回复里可带 ACTION JSON，后端解析校验后返回前端弹确认卡，
// 用户确认后前端走既有接口（edit/deletes/moveBatch）执行。

type aiChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type aiChatRequest struct {
	Messages []aiChatMessage `json:"messages"`
	// Context 上轮提到的站（前端带回），供“刚才那个/它”指代
	Context []aiChatHit `json:"context"`
}

type aiChatAction struct {
	Type      string `json:"type"` // add_item | delete_item | move_item
	URL       string `json:"url,omitempty"`
	Title     string `json:"title,omitempty"`
	Desc      string `json:"description,omitempty"`
	GroupID   int    `json:"groupId,omitempty"`
	GroupName string `json:"groupName,omitempty"`
	ItemID    int    `json:"itemId,omitempty"`
	ItemTitle string `json:"itemTitle,omitempty"`
}

type aiChatHit struct {
	ID        int     `json:"id"`
	Title     string  `json:"title"`
	URL       string  `json:"url"`
	Desc      string  `json:"description"`
	GroupID   int     `json:"groupId"`
	GroupName string  `json:"groupName"`
	Score     float64 `json:"score"`
}

func itemEmbedText(it models.ItemIcon, groupName string) string {
	host := it.Url
	if i := strings.Index(host, "://"); i >= 0 {
		host = host[i+3:]
	}
	if i := strings.Index(host, "/"); i >= 0 {
		host = host[:i]
	}
	return strings.TrimSpace(it.Title + " " + it.Description + " " + groupName + " " + host)
}

func embedHash(text string) string {
	h := sha256.Sum256([]byte(text))
	return hex.EncodeToString(h[:8])
}

// embedTexts 调向量模型。workers-ai 走 bge-m3（BaseURL 换模型名）；
// openai 兼容走 {base}/embeddings。失败返回 nil，检索降级纯关键词。
func embedTexts(config AIConfig, texts []string) [][]float64 {
	if len(texts) == 0 {
		return nil
	}
	var url string
	var payload map[string]any
	if config.Provider == "workers-ai" {
		// BaseURL 形如 .../accounts/{id}/ai/run/{model}，换成 bge-m3
		i := strings.LastIndex(config.BaseURL, "/ai/run/")
		if i < 0 {
			return nil
		}
		url = config.BaseURL[:i] + "/ai/run/@cf/baai/bge-m3"
		payload = map[string]any{"text": texts}
	} else if config.Provider == "openai" || config.Provider == "" {
		base := strings.TrimSuffix(config.BaseURL, "/")
		base = strings.TrimSuffix(base, "/chat/completions")
		url = base + "/embeddings"
		payload = map[string]any{"model": "text-embedding-3-small", "input": texts}
	} else {
		return nil
	}
	data, _ := json.Marshal(payload)
	req, err := http.NewRequest("POST", url, bytes.NewBuffer(data))
	if err != nil {
		return nil
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+config.APIKey)
	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	// Workers AI: {result:{data:[[..]]}}；OpenAI: {data:[{embedding:[..]}]}
	var w struct {
		Result struct {
			Data [][]float64 `json:"data"`
		} `json:"result"`
		Data []struct {
			Embedding []float64 `json:"embedding"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &w) != nil {
		return nil
	}
	if len(w.Result.Data) == len(texts) {
		return w.Result.Data
	}
	if len(w.Data) == len(texts) {
		out := make([][]float64, len(texts))
		for i, d := range w.Data {
			out[i] = d.Embedding
		}
		return out
	}
	return nil
}

func cosine(a, b []float64) float64 {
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
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}

// ensureEmbeddings 给缺失/已变更的站点补向量（分批 50），返回 itemId->vector
func ensureEmbeddings(config AIConfig, userId uint, items []models.ItemIcon, groupNames map[int]string) map[int][]float64 {
	out := map[int][]float64{}
	var rows []models.ItemEmbedding
	global.Db.Where("user_id = ?", userId).Find(&rows)
	byItem := map[int]models.ItemEmbedding{}
	for _, r := range rows {
		byItem[r.ItemId] = r
	}
	type pending struct {
		item models.ItemIcon
		text string
		hash string
	}
	var todo []pending
	for _, it := range items {
		text := itemEmbedText(it, groupNames[it.ItemIconGroupId])
		hash := embedHash(text)
		if r, ok := byItem[int(it.ID)]; ok && r.Hash == hash {
			var v []float64
			if json.Unmarshal([]byte(r.Vector), &v) == nil && len(v) > 0 {
				out[int(it.ID)] = v
				continue
			}
		}
		todo = append(todo, pending{it, text, hash})
	}
	for start := 0; start < len(todo); start += 50 {
		end := start + 50
		if end > len(todo) {
			end = len(todo)
		}
		texts := make([]string, 0, end-start)
		for _, p := range todo[start:end] {
			texts = append(texts, p.text)
		}
		vecs := embedTexts(config, texts)
		if vecs == nil {
			break
		}
		for i, p := range todo[start:end] {
			v := vecs[i]
			out[int(p.item.ID)] = v
			vj, _ := json.Marshal(v)
			row := models.ItemEmbedding{UserId: userId, ItemId: int(p.item.ID), Hash: p.hash, Vector: string(vj)}
			global.Db.Where("user_id = ? AND item_id = ?", userId, p.item.ID).
				Assign(map[string]any{"hash": p.hash, "vector": string(vj)}).
				FirstOrCreate(&row)
		}
	}
	return out
}

var urlRe = regexp.MustCompile(`https?://[^\s"'<>）)]+`)

// ---- 工具循环（学 CopilotKit/Vercel AI SDK 的 agent loop：模型调工具→后端执行→结果喂回→再决策）----

type chatToolCall struct {
	Tool  string         `json:"tool"`
	Args  map[string]any `json:"args"`
	Final string         `json:"final"`
	// final 时可带写操作，仍走确认卡
	Action *aiChatAction `json:"action"`
}

type chatCtx struct {
	config     AIConfig
	userId     uint
	groups     []models.ItemIconGroup
	groupNames map[int]string
	groupTypes map[int]string
	items      []models.ItemIcon
	vecs       map[int][]float64
	hits       []aiChatHit
}

// 常见别名：用户说人话，站名是英文/简称
var siteAliases = map[string][]string{
	"百度": {"baidu"}, "必应": {"bing"}, "谷歌": {"google"}, "油管": {"youtube"},
	"推特": {"twitter", "x.com"}, "小破站": {"bilibili"}, "哔哩": {"bilibili"}, "B站": {"bilibili"},
	"知乎": {"zhihu"}, "豆包": {"doubao"}, "通义": {"qwen", "tongyi"}, "智谱": {"chatglm", "zhipu"},
	"月之暗面": {"kimi"}, "深度求索": {"deepseek"}, "克劳德": {"claude"}, "杰米尼": {"gemini"},
	"领英": {"linkedin"}, "脸书": {"facebook"}, "照片墙": {"instagram"}, "电报": {"telegram"},
	"网盘": {"drive", "pan"}, "邮箱": {"mail"}, "翻译": {"translate", "deepl"},
}

func editDistance(a, b []rune) int {
	d := make([][]int, len(a)+1)
	for i := range d {
		d[i] = make([]int, len(b)+1)
		d[i][0] = i
	}
	for j := range d[0] {
		d[0][j] = j
	}
	for i := 1; i <= len(a); i++ {
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			d[i][j] = min(d[i-1][j]+1, min(d[i][j-1]+1, d[i-1][j-1]+cost))
		}
	}
	return d[len(a)][len(b)]
}

func (cc *chatCtx) searchSites(query string) []aiChatHit {
	var qvec []float64
	if qv := embedTexts(cc.config, []string{query}); len(qv) == 1 {
		qvec = qv[0]
	}
	terms := strings.Fields(strings.ToLower(query))
	hits := []aiChatHit{}
	for _, it := range cc.items {
		score := 0.0
		if qvec != nil {
			if v, ok := cc.vecsLazy()[int(it.ID)]; ok {
				score = cosine(qvec, v)
			}
		}
		hay := strings.ToLower(it.Title + " " + it.Description + " " + it.Url + " " + cc.groupNames[it.ItemIconGroupId])
		for _, t := range terms {
			if len([]rune(t)) >= 2 && strings.Contains(hay, t) {
				score += 0.15
			}
			// 别名命中（百度→baidu 等）
			for alias, targets := range siteAliases {
				if strings.Contains(t, strings.ToLower(alias)) {
					for _, tg := range targets {
						if strings.Contains(hay, tg) {
							score += 0.35
						}
					}
				}
			}
			// 错别字容错：与站名编辑距离小
			title := []rune(strings.ToLower(it.Title))
			term := []rune(t)
			if len(term) >= 3 && len(title) >= 3 {
				if d := editDistance(term, title); d <= 2 && d < len(term) {
					score += 0.3 - float64(d)*0.08
				}
			}
		}
		if score > 0.25 {
			hits = append(hits, aiChatHit{ID: int(it.ID), Title: it.Title, URL: it.Url, Desc: it.Description,
				GroupID: it.ItemIconGroupId, GroupName: cc.groupNames[it.ItemIconGroupId], Score: score})
		}
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].Score > hits[j].Score })
	if len(hits) > 12 {
		hits = hits[:12]
	}
	return hits
}

func (cc *chatCtx) duplicates() [][2]aiChatHit {
	byNorm := map[string][]models.ItemIcon{}
	for _, it := range cc.items {
		if it.Url == "" {
			continue
		}
		k := normalizeURLForDup(it.Url)
		byNorm[k] = append(byNorm[k], it)
	}
	var out [][2]aiChatHit
	for _, list := range byNorm {
		for i := 1; i < len(list); i++ {
			mk := func(it models.ItemIcon) aiChatHit {
				return aiChatHit{ID: int(it.ID), Title: it.Title, URL: it.Url, GroupID: it.ItemIconGroupId, GroupName: cc.groupNames[it.ItemIconGroupId]}
			}
			out = append(out, [2]aiChatHit{mk(list[0]), mk(list[i])})
		}
	}
	return out
}

// vecsLazy 语义向量按需加载：闲聊/计数不触发 embedding，找站时才建
func (cc *chatCtx) vecsLazy() map[int][]float64 {
	if cc.vecs == nil {
		cc.vecs = ensureEmbeddings(cc.config, cc.userId, cc.items, cc.groupNames)
	}
	return cc.vecs
}

func (cc *chatCtx) runTool(name string, args map[string]any) string {
	str := func(k string) string { v, _ := args[k].(string); return v }
	num := func(k string) int { v, _ := args[k].(float64); return int(v) }
	switch name {
	case "stats":
		web, page := 0, 0
		for _, g := range cc.groups {
			if cc.groupTypes[int(g.ID)] == "webpage" {
				page++
			} else {
				web++
			}
		}
		return fmt.Sprintf("网站总数=%d；网站导航分组=%d个；网页收藏分组=%d个", len(cc.items), web, page)
	case "list_groups":
		var sb strings.Builder
		for _, g := range cc.groups {
			n := 0
			for _, it := range cc.items {
				if it.ItemIconGroupId == int(g.ID) {
					n++
				}
			}
			typ := "网站导航"
			if cc.groupTypes[int(g.ID)] == "webpage" {
				typ = "网页收藏"
			}
			fmt.Fprintf(&sb, "[%d]%s(%s,%d个站) ", g.ID, g.Title, typ, n)
		}
		return sb.String()
	case "search_sites":
		hits := cc.searchSites(str("query"))
		cc.hits = hits
		if len(hits) == 0 {
			return "没有找到相关收藏"
		}
		var sb strings.Builder
		for _, h := range hits {
			fmt.Fprintf(&sb, "id=%d 《%s》 %s 分组=%s %s\n", h.ID, h.Title, h.URL, h.GroupName, h.Desc)
		}
		return sb.String()
	case "find_duplicates":
		dups := cc.duplicates()
		if len(dups) == 0 {
			return "全库查重完成：没有重复网站"
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "全库查重完成：%d 组重复\n", len(dups))
		for _, d := range dups {
			fmt.Fprintf(&sb, "《%s》(id=%d,%s,%s) 与 《%s》(id=%d,%s,%s) 网址相同\n",
				d[0].Title, d[0].ID, d[0].GroupName, d[0].URL, d[1].Title, d[1].ID, d[1].GroupName, d[1].URL)
		}
		return sb.String()
	case "check_url":
		u := str("url")
		want := normalizeURLForDup(u)
		for _, it := range cc.items {
			if normalizeURLForDup(it.Url) == want {
				return fmt.Sprintf("已存在：《%s》 id=%d 在分组「%s」，网址 %s。不要重复添加；已在用户要的分组时直说已经在该组、不用添加也不用移动，绝不说已准备好移动/添加申请；如需换分组用 move_item 并向用户说明。", it.Title, it.ID, cc.groupNames[it.ItemIconGroupId], it.Url)
			}
		}
		return "不存在，可以添加。添加前请用 classify_url 归类。"
	case "classify_url":
		// 复用归类逻辑：抓标题 + 模型判断分组（简化：返回页面标题与分组清单供模型决策）
		title := fetchPageTitle(str("url"))
		return fmt.Sprintf("页面标题=%s。分组清单见系统提示，请据此选 groupId 并写25字内完整短句描述。抓不到标题时不要反问用户：按域名和你的知识推断站名与用途，直接给 add_item 确认卡，用户可在确认前取消。", title)
	case "health_report":
		noDesc, noIcon := 0, 0
		for _, it := range cc.items {
			if strings.TrimSpace(it.Description) == "" {
				noDesc++
			}
			if !hasIcon(it) {
				noIcon++
			}
		}
		return fmt.Sprintf("收藏健康报告：共%d站；无描述%d站；无图标%d站；重复%d组。分组大小见 list_groups。", len(cc.items), noDesc, noIcon, len(cc.duplicates()))
	case "check_links":
		return cc.checkLinks(num("limit"))
	case "fetch_page":
		return fetchPageText(str("url"))
	case "similar_to":
		return cc.similarTo(str("query"))
	case "web_search":
		return webSearch(str("query"))
	case "group_items":
		gid := num("groupId")
		var sb strings.Builder
		for _, it := range cc.items {
			if it.ItemIconGroupId == gid {
				fmt.Fprintf(&sb, "id=%d 《%s》 %s\n", it.ID, it.Title, it.Url)
			}
		}
		if sb.Len() == 0 {
			return "该分组为空或不存在"
		}
		return sb.String()
	}
	return "未知工具"
}

func fetchPageTitle(url string) string {
	client := &http.Client{Timeout: 8 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return "(抓取失败)"
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	m := regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`).FindSubmatch(body)
	if m == nil {
		return "(无标题)"
	}
	return strings.TrimSpace(string(m[1]))
}

const chatSystemPrompt = `你是 X-Panel 导航面板的 AI 助手，帮用户管理收藏的网站。中文、简短直接。
你不能凭记忆回答收藏相关问题，必须先调工具查证。每一轮只输出一个 JSON 对象，不要输出其他文字，不要用 X、Y 之类占位符。
调工具的例子（问总数时第一轮就这样输出）：{"tool":"stats","args":{}}
调工具的例子（问最新/最好时第一轮就这样输出，不要描述、直接调）：{"tool":"web_search","args":{"query":"best AI model 2026 ranking"}}
调工具的例子（找站时第一轮就这样输出）：{"tool":"search_sites","args":{"query":"处理图片"}}
最终回答的例子：{"final":"你一共收藏了 118 个网站，网站导航 6 个分组，网页收藏 3 个分组。"}
带写操作：{"final":"说明","action":{...}}
可用工具：
- stats：总数与分组数（网站导航/网页收藏分开）
- list_groups：分组清单及每组站数
- search_sites {"query":"关键词或概念"}：语义+关键词找站
- find_duplicates：全库查重
- check_url {"url":"网址"}：添加前查重（必须先查）
- classify_url {"url":"网址"}：抓新站标题辅助归类
- group_items {"groupId":数字}：列某分组全部站
- web_search {"query":"英文关键词"}：联网搜索（收藏里没有相关站时用，推荐当下权威网站）
- health_report：收藏健康报告（无描述/无图标/重复统计，整理建议用）
- check_links {"limit":50}：检测死链（逐个探活，limit 默认50最大200）
- fetch_page {"url":"网址"}：抓页面正文摘录（总结这个站/这篇文章时用）
- similar_to {"query":"站名"}：找与某站最相似的收藏
写操作 action（用户确认后才执行）：
- 添加 {"type":"add_item","url":"网址","title":"站名","description":"25字内完整短句","groupId":数字}
- 删除 {"type":"delete_item","itemId":数字,"itemTitle":"站名"}
- 移动 {"type":"move_item","itemId":数字,"itemTitle":"站名","groupId":数字}
- 批量补描述 {"type":"batch_fill"}（用户说帮我整理/批量处理/补描述时，先 health_report 看缺多少，再给这个 action，不要只问要不要列清单）
规则：
1. 找站/计数/重复/分组问题先调对应工具，拿到结果再 final，不要猜。
2. 用户要添加网站：先 check_url；已存在就如实说明在哪个组，问用户是否移动，不要擅自把添加变移动；不存在再 classify_url 后给 add_item。
3. 删除/移动前先 search_sites 确认 id 准确；有多个同名时列出让用户选，不要猜。
4. final 里推荐站时给站名和链接，只推荐工具结果里有的站。
5. 用户找某类网站时，先 search_sites 查收藏；收藏里的站能真正满足需求才推荐收藏里的。只是沾边（如要 AI 生成 LOGO，收藏里只有 LOGO 下载站）不算满足，必须 web_search 联网查，推荐 2-3 个当下权威的网站（给站名、链接、一句为什么权威），并问用户要不要添加；用户说加哪个，再走 check_url+classify_url+add_item。
6. 用户要求删除全部/清空收藏时，明确拒绝批量删除，说明只能逐个删、或去设置里操作，不要给任何删除 action。
7. 与收藏无关的通用问题（讲笑话、问知识、问哪家公司/哪个模型好等）直接回答，不要硬扯到收藏、不要先查收藏。涉及当下最新信息（最好/最新/排名/价格）时用 web_search，搜索词必须是完整英文短语（如 "best AI model 2026 ranking"），不要只搜一个单词；结合搜索结果回答，并可顺带问要不要把提到的站加入收藏。
8. 工具能一次查清就不要连环调用：查到足够信息立刻 final，不要为确认再查一遍。
9. 通用问题最多联网查一次就必须 final，不要连环搜索。
10. final 必须是给用户的最终答案本身，绝不能写“我正在用某工具查/查完再推荐”这类过程话；没查完就继续调工具，查完直接给结论。
11. action 只能是 add_item/delete_item/move_item/batch_fill 四种，没有写操作就不要带 action 字段。
12. 用户追问/纠正时，按他最新一句的意思答，不要重复上一轮的框架。
13. 回复用户时分组只写名字，绝不带数字 id（如不要写「谷歌 95」）；id 只用于工具参数。
14. 天气/新闻/股价等实时信息：用户没给城市就先问城市，给了就 web_search 查（如 "<city> weather today"），绝不说无法获取实时信息。`

// AIChat POST /panel/ai/chat
func (a *ItemIcon) AIChat(c *gin.Context) {
	userInfo, _ := base.GetCurrentUserInfo(c)
	userId := userInfo.ID
	var req aiChatRequest
	if err := c.ShouldBindJSON(&req); err != nil || len(req.Messages) == 0 {
		c.JSON(http.StatusOK, gin.H{"code": -1, "msg": "缺少对话内容"})
		return
	}
	if len(req.Messages) > 8 {
		req.Messages = req.Messages[len(req.Messages)-8:]
	}
	stream := strings.Contains(c.GetHeader("Accept"), "text/event-stream")
	emit := func(event string, data any) {
		if !stream {
			return
		}
		b, _ := json.Marshal(data)
		fmt.Fprintf(c.Writer, "event: %s\ndata: %s\n\n", event, b)
		c.Writer.Flush()
	}
	if stream {
		c.Header("Content-Type", "text/event-stream")
		c.Header("Cache-Control", "no-cache")
		c.Header("X-Accel-Buffering", "no")
		emit("progress", gin.H{"text": "思考中"})
	}
	config := getAIConfig(c)
	cc := &chatCtx{config: config, userId: userId, groupNames: map[int]string{}, groupTypes: map[int]string{}}
	global.Db.Where("user_id = ?", userId).Order("sort").Find(&cc.groups)
	for _, g := range cc.groups {
		cc.groupNames[int(g.ID)] = g.Title
		cc.groupTypes[int(g.ID)] = g.GroupType
	}
	global.Db.Where("user_id = ?", userId).Find(&cc.items)

	var transcript strings.Builder
	transcript.WriteString(chatSystemPrompt)
	transcript.WriteString("\n分组：")
	for _, g := range cc.groups {
		fmt.Fprintf(&transcript, "[%d]%s ", g.ID, g.Title)
	}
	if len(req.Context) > 0 {
		transcript.WriteString("\n上轮提到的站（用户说“刚才那个/它/第一个”时指这些）：")
		for i, h := range req.Context {
			if i >= 12 {
				break
			}
			fmt.Fprintf(&transcript, "[id=%d]%s(%s) ", h.ID, h.Title, h.GroupName)
		}
	}
	transcript.WriteString("\n\n对话：\n")
	for _, m := range req.Messages {
		role := "用户"
		if m.Role == "assistant" {
			role = "助手"
		}
		content := m.Content
		if r := []rune(content); len(r) > 400 {
			content = string(r[:400]) + "…"
		}
		fmt.Fprintf(&transcript, "%s：%s\n", role, content)
	}

	var action *aiChatAction
	reply := ""
	// 确定性意图层：意思明确的办事请求由代码直接处理，不经模型临场决定
	lastMsg := req.Messages[len(req.Messages)-1].Content
	noDesc, noIcon, dupGroups := 0, 0, 0
	seenURL := map[string]int{}
	for _, it := range cc.items {
		if strings.TrimSpace(it.Description) == "" {
			noDesc++
		}
		if !hasIcon(it) {
			noIcon++
		}
		if it.Url != "" {
			k := normalizeURLForDup(it.Url)
			seenURL[k]++
			if seenURL[k] == 2 {
				dupGroups++
			}
		}
	}
	intentDone := false
	switch {
	case regexp.MustCompile(`(?i)(整理|批量处理|批量补|补描述|补全描述)`).MatchString(lastMsg):
		if noDesc == 0 {
			reply = fmt.Sprintf("你的 %d 个收藏描述都齐了，不用补。", len(cc.items))
		} else {
			reply = fmt.Sprintf("查过了：%d 个收藏里 %d 个没描述、%d 个没图标。我直接开始批量补描述，一批 20 个，点确认就跑，跑完报结果。", len(cc.items), noDesc, noIcon)
			action = &aiChatAction{Type: "batch_fill"}
		}
		intentDone = true
	case regexp.MustCompile(`(全部删|都删了|清空收藏|删光)`).MatchString(lastMsg):
		reply = "批量全删我不做，怕误删。要清的话去设置里操作，或者告诉我具体删哪个，我逐个确认。"
		intentDone = true
	case regexp.MustCompile(`(多少站|几个分组|一共收藏|收藏了多少)`).MatchString(lastMsg):
		web, page := 0, 0
		for _, g := range cc.groups {
			if g.GroupType == "webpage" {
				page++
			} else {
				web++
			}
		}
		reply = fmt.Sprintf("你一共收藏了 %d 个站，%d 个网站导航分组、%d 个网页收藏分组。", len(cc.items), web, page)
		intentDone = true
	case regexp.MustCompile(`(重复的站|有没有重复|查重)`).MatchString(lastMsg):
		if dupGroups == 0 {
			reply = "查过了，没有重复的站。"
		} else {
			reply = fmt.Sprintf("查过了，有 %d 组重复站。说「列出重复」我把它们列出来，你确认后逐个删。", dupGroups)
		}
		intentDone = true
	case regexp.MustCompile(`^(今天|明天|现在)?天气(怎么样|如何)?[？?。]?$`).MatchString(strings.TrimSpace(lastMsg)):
		reply = "你想查哪个城市的天气？告诉我城市，我马上联网查。"
		intentDone = true
	case regexp.MustCompile(`(死链|检测链接|链接打不开)`).MatchString(lastMsg):
		reply = cc.checkLinks(50)
		intentDone = true
	}
	for step := 0; !intentDone && step < 8; step++ {
		raw, err := callAIWithTokens(config.chatConfig(), transcript.String()+"助手：", 600)
		if err != nil {
			c.JSON(http.StatusOK, gin.H{"code": -1, "msg": "AI 调用失败: " + err.Error()})
			return
		}
		var call chatToolCall
		start, end := strings.Index(raw, "{"), strings.LastIndex(raw, "}")
		parsed := false
		if start >= 0 && end > start {
			parsed = json.Unmarshal([]byte(raw[start:end+1]), &call) == nil
		}
		if !parsed {
			// 模型 JSON 写坏时，尽量抠出 final 文本，绝不把原始 JSON 甩给用户
			if m := regexp.MustCompile(`"final"\s*:\s*"((?:[^"\\]|\\.)*)"`).FindStringSubmatch(raw); m != nil {
				var unq string
				if json.Unmarshal([]byte(`"`+m[1]+`"`), &unq) == nil && unq != "" {
					reply = unq
					break
				}
			}
			if strings.HasPrefix(strings.TrimSpace(raw), "{") {
				reply = "我没理解对，换个说法再问我一次。"
			} else {
				reply = strings.TrimSpace(raw)
			}
			break
		}
		// 模型只描述不调工具时，后端替它调：final 里出现“建议用 web_search 查询 'xxx'”就真查
		if call.Tool == "" && call.Final != "" {
			if m := regexp.MustCompile(`(web_search|search_sites)[^'"]*['"]([^'"]+)['"]`).FindStringSubmatch(call.Final); m != nil {
				call.Tool = m[1]
				call.Args = map[string]any{"query": m[2]}
				call.Final = ""
			}
		}
		if call.Tool != "" {
			labels := map[string]string{"stats": "正在统计收藏", "list_groups": "正在看分组", "search_sites": "正在查收藏", "find_duplicates": "正在查重", "check_url": "正在查重", "classify_url": "正在看这个站", "group_items": "正在列分组", "web_search": "正在联网搜索", "health_report": "正在做健康报告", "check_links": "正在检测死链", "fetch_page": "正在抓页面", "similar_to": "正在找相似站"}
			if lb, ok := labels[call.Tool]; ok {
				emit("progress", gin.H{"text": lb})
			}
			result := cc.runTool(call.Tool, call.Args)
			fmt.Printf("[ai-chat] step=%d tool=%s args=%v result=%.120s\n", step, call.Tool, call.Args, result)
			fmt.Fprintf(&transcript, "助手：{\"tool\":%q}\n工具结果：%s\n", call.Tool, result)
			if step >= 2 {
				transcript.WriteString("（已查到足够信息，下一轮必须输出 final 回答，不要再调工具。）\n")
			}
			continue
		}
		reply = strings.TrimSpace(call.Final)
		if call.Action != nil {
			act := call.Action
			switch act.Type {
			case "batch_fill":
				action = act
			case "add_item":
				// 后端再查重一次，重复绝不生成添加卡
				exists := false
				for _, it := range cc.items {
					if normalizeURLForDup(it.Url) == normalizeURLForDup(act.URL) {
						exists = true
					}
				}
				if !exists && urlRe.MatchString(act.URL) {
					if _, ok := cc.groupNames[act.GroupID]; ok {
						act.GroupName = cc.groupNames[act.GroupID]
						action = act
					}
				}
			case "delete_item", "move_item":
				for _, it := range cc.items {
					if int(it.ID) == act.ItemID {
						act.ItemTitle = it.Title
						if act.Type == "move_item" {
							if _, ok := cc.groupNames[act.GroupID]; !ok {
								break
							}
							if it.ItemIconGroupId == act.GroupID {
								reply = fmt.Sprintf("《%s》已经在「%s」组了，不用添加，也不用移动。", it.Title, cc.groupNames[act.GroupID])
								break
							}
							act.GroupName = cc.groupNames[act.GroupID]
						}
						action = act
					}
				}
			}
		}
		break
	}
	if reply == "" {
		reply = "我查了几轮还没得出结论，换个说法再问我一次。"
	}
	hits := filterHitsByReply(reply, cc.hits)
	if hits == nil {
		hits = []aiChatHit{}
	}
	if stream {
		emit("final", gin.H{"reply": reply, "hits": hits, "action": action})
		return
	}
	c.JSON(http.StatusOK, gin.H{"code": 0, "data": gin.H{
		"reply": reply, "hits": hits, "action": action,
	}})
}

// filterHitsByReply 卡片只留正文真正提到的站，并按正文出现顺序排；
// 正文没提的检索命中不挂卡，避免卡片与回答对不上、指代错位。
func filterHitsByReply(reply string, hits []aiChatHit) []aiChatHit {
	lower := strings.ToLower(reply)
	type ranked struct {
		hit aiChatHit
		pos int
	}
	var kept []ranked
	for _, h := range hits {
		pos := -1
		if h.Title != "" {
			pos = strings.Index(lower, strings.ToLower(h.Title))
		}
		if pos < 0 && h.URL != "" {
			pos = strings.Index(lower, strings.ToLower(h.URL))
		}
		if pos >= 0 {
			kept = append(kept, ranked{h, pos})
		}
	}
	sort.SliceStable(kept, func(i, j int) bool { return kept[i].pos < kept[j].pos })
	out := []aiChatHit{}
	for _, k := range kept {
		out = append(out, k.hit)
	}
	return out
}

// webSearch 联网搜索（Bing RSS，无需 key）；失败返回提示，模型据此如实说明
func webSearch(query string) string {
	if strings.TrimSpace(query) == "" {
		return "搜索词为空"
	}
	u := "https://www.bing.com/search?format=rss&count=10&q=" + strings.ReplaceAll(query, " ", "+")
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return "搜索失败"
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64)")
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "联网搜索失败（网络不通），请如实告诉用户"
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	re := regexp.MustCompile(`<item><title>([^<]+)</title><link>([^<]+)</link>`)
	seen := map[string]bool{}
	var sb strings.Builder
	n := 0
	for _, m := range re.FindAllStringSubmatch(string(body), -1) {
		title, link := strings.TrimSpace(m[1]), strings.TrimSpace(m[2])
		if seen[link] || title == "" {
			continue
		}
		seen[link] = true
		fmt.Fprintf(&sb, "- %s %s\n", title, link)
		n++
		if n >= 8 {
			break
		}
	}
	if n == 0 {
		return "联网搜索无结果，请如实告诉用户"
	}
	return "联网搜索结果：\n" + sb.String()
}

// checkLinks 死链检测：并发探活，返回打不开的站
func (cc *chatCtx) checkLinks(limit int) string {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	items := cc.items
	if len(items) > limit {
		items = items[:limit]
	}
	type res struct {
		it   models.ItemIcon
		code int
	}
	ch := make(chan res, len(items))
	sem := make(chan struct{}, 10)
	for _, it := range items {
		go func(it models.ItemIcon) {
			sem <- struct{}{}
			defer func() { <-sem }()
			client := &http.Client{Timeout: 8 * time.Second}
			req, err := http.NewRequest("HEAD", it.Url, nil)
			if err != nil {
				ch <- res{it, 0}
				return
			}
			req.Header.Set("User-Agent", "Mozilla/5.0")
			resp, err := client.Do(req)
			if err != nil {
				ch <- res{it, 0}
				return
			}
			resp.Body.Close()
			ch <- res{it, resp.StatusCode}
		}(it)
	}
	var bad []string
	for range items {
		r := <-ch
		if r.code == 0 || r.code >= 400 {
			bad = append(bad, fmt.Sprintf("《%s》id=%d %s 状态=%d", r.it.Title, r.it.ID, r.it.Url, r.code))
		}
	}
	if len(bad) == 0 {
		return fmt.Sprintf("本批检测了 %d/%d 个站，全部能打开。", len(items), len(cc.items))
	}
	return fmt.Sprintf("本批检测了 %d/%d 个站，%d 个打不开（可能是死链，也可能是对方挡探活）：\n%s", len(items), len(cc.items), len(bad), strings.Join(bad, "\n"))
}

// fetchPageText 抓页面正文摘录供模型总结
func fetchPageText(url string) string {
	client := &http.Client{Timeout: 12 * time.Second}
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return "网址无效"
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64)")
	resp, err := client.Do(req)
	if err != nil {
		return "抓取失败：" + err.Error()
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	text := regexp.MustCompile(`(?is)<script.*?</script>|<style.*?</style>`).ReplaceAllString(string(body), " ")
	text = regexp.MustCompile(`(?s)<[^>]+>`).ReplaceAllString(text, " ")
	text = strings.Join(strings.Fields(text), " ")
	if len([]rune(text)) > 3000 {
		text = string([]rune(text)[:3000])
	}
	if text == "" {
		return "页面无可读正文"
	}
	return "页面正文摘录：" + text
}

// similarTo 与某站最相似的收藏（向量邻居，无向量时按同组）
func (cc *chatCtx) similarTo(query string) string {
	hits := cc.searchSites(query)
	if len(hits) == 0 {
		return "没找到这个站"
	}
	target := hits[0]
	tv, ok := cc.vecsLazy()[target.ID]
	if !ok {
		return fmt.Sprintf("《%s》还没有语义向量，无法算相似。可先看同组「%s」的站。", target.Title, target.GroupName)
	}
	type scored struct {
		h aiChatHit
		s float64
	}
	var list []scored
	for _, it := range cc.items {
		if int(it.ID) == target.ID {
			continue
		}
		if v, ok := cc.vecsLazy()[int(it.ID)]; ok {
			list = append(list, scored{aiChatHit{ID: int(it.ID), Title: it.Title, URL: it.Url, GroupName: cc.groupNames[it.ItemIconGroupId]}, cosine(tv, v)})
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].s > list[j].s })
	var sb strings.Builder
	fmt.Fprintf(&sb, "与《%s》最相似的收藏：\n", target.Title)
	for i, x := range list {
		if i >= 8 {
			break
		}
		fmt.Fprintf(&sb, "- 《%s》 %s 分组=%s 相似度=%.2f\n", x.h.Title, x.h.URL, x.h.GroupName, x.s)
	}
	return sb.String()
}

// hasIcon Icon 字段不落库（gorm:"-"），从 IconJson 解析判断
func hasIcon(it models.ItemIcon) bool {
	var ic struct {
		Src  string `json:"src"`
		Text string `json:"text"`
	}
	if json.Unmarshal([]byte(it.IconJson), &ic) != nil {
		return false
	}
	return ic.Src != "" || ic.Text != ""
}

// AIChatBrief GET /panel/ai/brief 打开助手时的主动提醒（重复/无描述/无图标）
func (a *ItemIcon) AIChatBrief(c *gin.Context) {
	userInfo, _ := base.GetCurrentUserInfo(c)
	var items []models.ItemIcon
	global.Db.Where("user_id = ?", userInfo.ID).Find(&items)
	noDesc, noIcon := 0, 0
	seen := map[string]int{}
	dup := 0
	for _, it := range items {
		if strings.TrimSpace(it.Description) == "" {
			noDesc++
		}
		if !hasIcon(it) {
			noIcon++
		}
		if it.Url != "" {
			k := normalizeURLForDup(it.Url)
			seen[k]++
			if seen[k] == 2 {
				dup++
			}
		}
	}
	c.JSON(http.StatusOK, gin.H{"code": 0, "data": gin.H{
		"total": len(items), "duplicates": dup, "noDescription": noDesc, "noIcon": noIcon,
	}})
}
