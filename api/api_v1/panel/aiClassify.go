package panel

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sun-panel/api/api_v1/common/apiReturn"
	"sun-panel/api/api_v1/common/base"
	"sun-panel/global"
	"sun-panel/models"
	"time"

	"github.com/gin-gonic/gin"
)

// AI 归类：输入网址，结合用户现有分组，返回建议分组/站名/描述。
// 逻辑源自博客 kermit-ai 的 /classify，改为面板后端原生实现，复用面板 AI 配置，
// 接口走登录/API Key 鉴权，不再是无鉴权公开接口。

type ClassifyRequest struct {
	URL         string `json:"url"`
	Title       string `json:"title"`
	Description string `json:"description"`
}

type ClassifyResponse struct {
	GroupId     uint   `json:"groupId"`
	GroupTitle  string `json:"groupTitle"`
	Title       string `json:"title"`
	Description string `json:"description"`
}

var (
	htmlTitleRe = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	metaDescRe  = regexp.MustCompile(`(?is)<meta[^>]+(?:name|property)=["'](?:description|og:description)["'][^>]+content=["']([^"']*)["']`)
	metaDescRe2 = regexp.MustCompile(`(?is)<meta[^>]+content=["']([^"']*)["'][^>]+(?:name|property)=["'](?:description|og:description)["']`)
	tagRe       = regexp.MustCompile(`(?s)<[^>]+>`)
)

// fetchPageHints 抓目标页的标题与 meta 描述给 AI 参考；抓不到不报错，AI 只凭网址判断。
func fetchPageHints(rawURL string) (title, desc string) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", ""
	}
	client := &http.Client{Timeout: 8 * time.Second}
	req, err := http.NewRequest("GET", rawURL, nil)
	if err != nil {
		return "", ""
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; X-Panel/2.5)")
	resp, err := client.Do(req)
	if err != nil {
		return "", ""
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return "", ""
	}
	html := string(body)
	if m := htmlTitleRe.FindStringSubmatch(html); len(m) > 1 {
		title = strings.TrimSpace(tagRe.ReplaceAllString(m[1], ""))
	}
	if m := metaDescRe.FindStringSubmatch(html); len(m) > 1 {
		desc = strings.TrimSpace(m[1])
	} else if m := metaDescRe2.FindStringSubmatch(html); len(m) > 1 {
		desc = strings.TrimSpace(m[1])
	}
	if r := []rune(title); len(r) > 80 {
		title = string(r[:80])
	}
	if r := []rune(desc); len(r) > 200 {
		desc = string(r[:200])
	}
	return title, desc
}

// parseClassifyResult 从 AI 返回里抠出 JSON 并校验分组必须来自用户现有分组。
func parseClassifyResult(raw string, groups []models.ItemIconGroup) (ClassifyResponse, bool) {
	start := strings.Index(raw, "{")
	end := strings.LastIndex(raw, "}")
	if start < 0 || end <= start {
		// 无大括号：把全文当候选，走后面的正则兜底
		start, end = 0, len(raw)-1
		if end < 0 {
			return ClassifyResponse{}, false
		}
	}
	var parsed struct {
		GroupId     uint   `json:"groupId"`
		GroupTitle  string `json:"groupTitle"`
		Title       string `json:"title"`
		Description string `json:"description"`
	}
	candidate := raw[start : end+1]
	if err := json.Unmarshal([]byte(candidate), &parsed); err != nil {
		// 模型常输出截断 JSON 或带尾逗号：逐级修复再试
		repaired := regexp.MustCompile(`,\s*}`).ReplaceAllString(candidate, "}")
		if err2 := json.Unmarshal([]byte(repaired), &parsed); err2 != nil {
			// 截断修复：补齐未闭合的引号与大括号
			fixed := repaired
			if strings.Count(fixed, "\"")%2 == 1 {
				fixed += "\""
			}
			for strings.Count(fixed, "{") > strings.Count(fixed, "}") {
				fixed += "}"
			}
			if err3 := json.Unmarshal([]byte(fixed), &parsed); err3 != nil {
				// 最后兜底：从任意文本里正则抠字段（模型输出散文时）
				if m := regexp.MustCompile(`"groupTitle"\s*:\s*"([^"]*)"`).FindStringSubmatch(raw); len(m) > 1 {
					parsed.GroupTitle = m[1]
				}
				if m := regexp.MustCompile(`"groupId"\s*:\s*(\d+)`).FindStringSubmatch(raw); len(m) > 1 {
					fmt.Sscanf(m[1], "%d", &parsed.GroupId)
				}
				if m := regexp.MustCompile(`"title"\s*:\s*"([^"]*)"`).FindStringSubmatch(raw); len(m) > 1 {
					parsed.Title = m[1]
				}
				if m := regexp.MustCompile(`"description"\s*:\s*"([^"]*)"`).FindStringSubmatch(raw); len(m) > 1 {
					parsed.Description = m[1]
				}
				if parsed.GroupTitle == "" && parsed.GroupId == 0 && parsed.Title == "" {
					return ClassifyResponse{}, false
				}
			}
		}
	}
	res := ClassifyResponse{
		Title:       strings.TrimSpace(parsed.Title),
		Description: normalizeDescription(parsed.Description),
	}
	for _, g := range groups {
		if g.ID == parsed.GroupId || (parsed.GroupTitle != "" && g.Title == strings.TrimSpace(parsed.GroupTitle)) {
			res.GroupId = g.ID
			res.GroupTitle = g.Title
			break
		}
	}
	return res, true
}

func (i *ItemIcon) Classify(c *gin.Context) {
	var req ClassifyRequest
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.URL) == "" {
		apiReturn.ErrorParamFomat(c, "网址不能为空")
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	if !strings.HasPrefix(req.URL, "http://") && !strings.HasPrefix(req.URL, "https://") {
		req.URL = "https://" + req.URL
	}

	userInfo, _ := base.GetCurrentUserInfo(c)
	var groups []models.ItemIconGroup
	if err := global.Db.Where("user_id = ?", userInfo.ID).Order("sort asc, id asc").Find(&groups).Error; err != nil {
		apiReturn.ErrorDatabase(c, err.Error())
		return
	}

	pageTitle, pageDesc := fetchPageHints(req.URL)
	if pageTitle == "" {
		pageTitle = strings.TrimSpace(req.Title)
	}
	if pageDesc == "" {
		pageDesc = strings.TrimSpace(req.Description)
	}

	// 每组带几个已有站点名作样本，模型按「和哪组现有站点最像」判断，
	// 避免只看分组名把站点塞进「网络工具」这类通用组。
	var groupLines []string
	for _, g := range groups {
		var titles []string
		global.Db.Model(&models.ItemIcon{}).
			Where("user_id = ? AND item_icon_group_id = ?", userInfo.ID, g.ID).
			Order("sort asc, id asc").Limit(10).Pluck("title", &titles)
		line := fmt.Sprintf("- id=%d 名称=%s", g.ID, g.Title)
		if len(titles) > 0 {
			line += "（已有站点：" + strings.Join(titles, "、") + "）"
		}
		groupLines = append(groupLines, line)
	}
	prompt := fmt.Sprintf(`你是导航站的归类助手。根据网址信息，从现有分组里选最合适的一个，并给出站名和一句描述。
判断规则：
1. 先看这个站点的核心功能，再对照每组已有站点样本，选功能最接近的一组。
2. 「网络工具」「常用工具」这类通用组是最后选择：只有当没有任何功能明确的分组适合时才选它。AI 对话、AI 绘图等人工智能站点应进人工智能相关分组，不要进网络工具。
3. 站名和页面标题是最强信号，网址域名次之。
只输出一个 JSON 对象，不要解释、不要代码块，格式：
{"groupId": 数字, "groupTitle": "分组名", "title": "站名", "description": "15到20字的完整中文描述，不要半截话"}
网址：%s
页面标题：%s
页面描述：%s
现有分组：
%s`, req.URL, pageTitle, pageDesc, strings.Join(groupLines, "\n"))

	config := getAIConfig(c)
	var res ClassifyResponse
	ok := false
	for attempt := 0; attempt < 2 && !ok; attempt++ {
		p := prompt
		if attempt == 1 {
			p = prompt + "\n注意：上次输出无法解析。这次只输出一行 JSON，不要任何解释、不要代码块、不要换行。"
		}
		raw, err := callAIWithTokens(config, p, 800)
		if err != nil {
			apiReturn.Error(c, err.Error())
			return
		}
		res, ok = parseClassifyResult(raw, groups)
		if !ok {
			preview := raw
			if r := []rune(preview); len(r) > 500 {
				preview = string(r[:500])
			}
			fmt.Printf("[classify] parse failed attempt=%d raw=%q\n", attempt, preview)
		}
	}
	if !ok {
		apiReturn.Error(c, "AI 归类结果无法解析，请重试")
		return
	}
	if res.Title == "" {
		res.Title = pageTitle
	}
	if res.Description == "" && pageDesc != "" {
		res.Description = normalizeDescription(pageDesc)
	}
	apiReturn.SuccessData(c, res)
}
