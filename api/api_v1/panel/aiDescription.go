package panel

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sun-panel/api/api_v1/common/apiReturn"
	"sun-panel/api/api_v1/common/base"
	"sun-panel/api/api_v1/panel/aichat"
	"sun-panel/global"
	"sun-panel/models"
	"time"

	"github.com/gin-gonic/gin"
)

// AIConfig AI 配置
type AIConfig struct {
	Provider string `json:"provider"` // workers-ai, gemini, openai
	APIKey   string `json:"apiKey"`
	BaseURL  string `json:"baseUrl"`
	Model    string `json:"model"`
	// 对话专用模型（可选）：填了则桌面 AI 对话走这套，归类/描述仍走上面
	ChatProvider string `json:"chatProvider"`
	ChatAPIKey   string `json:"chatApiKey"`
	ChatBaseURL  string `json:"chatBaseUrl"`
	ChatModel    string `json:"chatModel"`
	// NewsProxy 新闻/联网搜索代理（v3.4，可选）：http://、https://、socks5://
	NewsProxy string `json:"newsProxy"`
}

// GenerateDescriptionRequest AI 生成描述请求
type GenerateDescriptionRequest struct {
	URL   string `json:"url"`
	Title string `json:"title"`
}

// GenerateDescriptionResponse AI 生成描述响应
type GenerateDescriptionResponse struct {
	Description string `json:"description"`
}

// OpenAIChatRequest OpenAI 兼容的聊天请求
type OpenAIChatRequest struct {
	Model              string              `json:"model"`
	Messages           []OpenAIChatMessage `json:"messages"`
	Stream             bool                `json:"stream"`
	MaxTokens          int                 `json:"max_tokens,omitempty"`
	ChatTemplateKwargs map[string]any      `json:"chat_template_kwargs,omitempty"`
	ReasoningEffort    string              `json:"reasoning_effort,omitempty"`
}

// OpenAIChatMessage OpenAI 聊天消息
type OpenAIChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// OpenAIChatResponse OpenAI 聊天响应
type OpenAIChatResponse struct {
	Choices []struct {
		Message struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"`
		} `json:"message"`
	} `json:"choices"`
}

// GeminiRequest Gemini 请求
type GeminiRequest struct {
	Contents         []GeminiContent         `json:"contents"`
	GenerationConfig *GeminiGenerationConfig `json:"generationConfig,omitempty"`
}

// GeminiGenerationConfig Gemini 生成参数
type GeminiGenerationConfig struct {
	MaxOutputTokens int `json:"maxOutputTokens,omitempty"`
}

// GeminiContent Gemini 内容
type GeminiContent struct {
	Parts []GeminiPart `json:"parts"`
}

// GeminiPart Gemini 部分
type GeminiPart struct {
	Text string `json:"text"`
}

// GeminiResponse Gemini 响应
type GeminiResponse struct {
	Candidates []struct {
		Content struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"content"`
	} `json:"candidates"`
}

// WorkersAIRequest Workers AI 请求
type WorkersAIRequest struct {
	Messages           []OpenAIChatMessage `json:"messages"`
	MaxTokens          int                 `json:"max_tokens,omitempty"`
	ChatTemplateKwargs map[string]bool     `json:"chat_template_kwargs,omitempty"`
}

// WorkersAIResponse Workers AI 响应
type WorkersAIResponse struct {
	Result struct {
		Response string `json:"response"`
		Choices  []struct {
			Message struct {
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
			} `json:"message"`
		} `json:"choices"`
	} `json:"result"`
	Choices []struct {
		Message struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"`
		} `json:"message"`
	} `json:"choices"`
}

// getAIConfig 获取 AI 配置，默认使用 OpenAI 兼容（FREE 网关）
func getAIConfig(c *gin.Context) AIConfig {
	// 默认配置：OpenAI 兼容，指向 VM206 FREE 网关
	config := AIConfig{
		Provider: "workers-ai",
		APIKey:   "",
		BaseURL:  "http://192.168.1.60:3001/v1",
		Model:    "auto",
	}

	// 从数据库读取用户配置 (moduleConfig name="aiConfig")
	// v3.5 #22：AI 设置是面板级的，一律读管理员那一份（和 aichat.PanelConfigOwner 同一口径）。
	// 普通用户自己 module_config 里残留的 aiConfig（v3.5 前可以保存）不再生效，避免被用来指向任意 Base URL。
	userInfo, _ := base.GetCurrentUserInfo(c)
	cfgUser := userInfo.ID
	if owner := aichat.PanelConfigOwner(global.Db); owner > 0 {
		cfgUser = uint(owner)
	}
	if cfgUser != 0 {
		mCfg := models.ModuleConfig{}
		if cfg, err := mCfg.GetConfigByUserIdAndName(global.Db, cfgUser, "aiConfig"); err == nil && cfg != nil {
			if v, ok := cfg["provider"]; ok {
				if s, ok := v.(string); ok && s != "" {
					config.Provider = s
				}
			}
			if v, ok := cfg["apiKey"]; ok {
				if s, ok := v.(string); ok {
					config.APIKey = s
				}
			}
			if v, ok := cfg["baseUrl"]; ok {
				if s, ok := v.(string); ok && s != "" {
					config.BaseURL = s
				}
			}
			if v, ok := cfg["model"]; ok {
				if s, ok := v.(string); ok && s != "" {
					config.Model = s
				}
			}
			for key, dst := range map[string]*string{
				"chatProvider": &config.ChatProvider, "chatApiKey": &config.ChatAPIKey,
				"chatBaseUrl": &config.ChatBaseURL, "chatModel": &config.ChatModel,
				"newsProxy": &config.NewsProxy,
			} {
				if v, ok := cfg[key]; ok {
					if s, ok := v.(string); ok {
						*dst = s
					}
				}
			}
		}
	}

	// 粘贴时带进来的首尾引号/空白一律清掉，免得 BaseURL 末尾多一个引号就全线报错
	config.Provider = aichat.CleanValue(config.Provider)
	config.APIKey = aichat.CleanValue(config.APIKey)
	config.BaseURL = aichat.CleanValue(config.BaseURL)
	config.Model = aichat.CleanValue(config.Model)
	config.ChatProvider = aichat.CleanValue(config.ChatProvider)
	config.ChatAPIKey = aichat.CleanValue(config.ChatAPIKey)
	config.ChatBaseURL = aichat.CleanValue(config.ChatBaseURL)
	config.ChatModel = aichat.CleanValue(config.ChatModel)
	config.NewsProxy = aichat.CleanValue(config.NewsProxy)
	return config
}

// chatConfig 对话模型配置：填了对话专用就用它，否则跟随主配置
func (c AIConfig) chatConfig() AIConfig {
	if c.ChatProvider == "" && c.ChatBaseURL == "" && c.ChatModel == "" {
		return c
	}
	out := c
	if c.ChatProvider != "" {
		out.Provider = c.ChatProvider
	}
	if c.ChatBaseURL != "" {
		out.BaseURL = c.ChatBaseURL
	}
	if c.ChatModel != "" {
		out.Model = c.ChatModel
	}
	if c.ChatAPIKey != "" {
		out.APIKey = c.ChatAPIKey
	}
	return out
}

// callAI 调用 AI 生成描述
func callAI(config AIConfig, prompt string) (string, error) {
	return callAIWithTokens(config, prompt, 120)
}

// callAIWithTokens 同 callAI，可指定输出 token 上限（归类返回 JSON 需要更大额度）
func callAIWithTokens(config AIConfig, prompt string, maxTokens int) (string, error) {
	switch config.Provider {
	case "gemini":
		return callGemini(config, prompt, maxTokens)
	case "workers-ai":
		return callWorkersAI(config, prompt, maxTokens)
	default: // openai
		return callOpenAI(config, prompt, maxTokens)
	}
}

// callOpenAI 调用 OpenAI 兼容接口
func callOpenAI(config AIConfig, prompt string, maxTokens int) (string, error) {
	aiReq := OpenAIChatRequest{
		Model:              config.Model,
		Stream:             false,
		MaxTokens:          maxTokens,
		ChatTemplateKwargs: map[string]any{"enable_thinking": false},
		ReasoningEffort:    "low",
		Messages: []OpenAIChatMessage{
			{Role: "user", Content: prompt},
		},
	}

	jsonData, err := json.Marshal(aiReq)
	if err != nil {
		return "", fmt.Errorf("构造请求失败: %v", err)
	}

	client := &http.Client{Timeout: 120 * time.Second}
	url := strings.Trim(strings.TrimSpace(config.BaseURL), "\"'") + "/chat/completions"
	if config.BaseURL == "" {
		url = "http://192.168.1.60:3001/v1/chat/completions"
	}

	req, err := http.NewRequest("POST", url, bytes.NewBuffer(jsonData))
	if err != nil {
		return "", fmt.Errorf("构造请求失败: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if config.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+config.APIKey)
	}

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("调用 AI 服务失败: %v", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("读取 AI 响应失败: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("AI 服务返回错误: %d", resp.StatusCode)
	}

	var aiResp OpenAIChatResponse
	if err := json.Unmarshal(body, &aiResp); err != nil {
		return "", fmt.Errorf("解析 AI 响应失败: %v", err)
	}

	if len(aiResp.Choices) == 0 {
		return "", fmt.Errorf("AI 未返回描述")
	}

	content := aiResp.Choices[0].Message.Content
	if content == "" {
		// 推理型模型可能把输出全放在 reasoning_content
		content = aiResp.Choices[0].Message.ReasoningContent
	}
	return content, nil
}

// callGemini 调用 Google Gemini
func callGemini(config AIConfig, prompt string, maxTokens int) (string, error) {
	model := config.Model
	if model == "" {
		model = "gemini-2.0-flash"
	}

	gemReq := GeminiRequest{
		GenerationConfig: &GeminiGenerationConfig{MaxOutputTokens: maxTokens},
		Contents: []GeminiContent{
			{Parts: []GeminiPart{{Text: prompt}}},
		},
	}

	jsonData, err := json.Marshal(gemReq)
	if err != nil {
		return "", fmt.Errorf("构造请求失败: %v", err)
	}

	client := &http.Client{Timeout: 120 * time.Second}
	url := fmt.Sprintf("https://generativelanguage.googleapis.com/v1beta/models/%s:generateContent?key=%s", model, config.APIKey)

	req, err := http.NewRequest("POST", url, bytes.NewBuffer(jsonData))
	if err != nil {
		return "", fmt.Errorf("构造请求失败: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("调用 Gemini 失败: %v", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("读取响应失败: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("Gemini 返回错误: %d", resp.StatusCode)
	}

	var gemResp GeminiResponse
	if err := json.Unmarshal(body, &gemResp); err != nil {
		return "", fmt.Errorf("解析响应失败: %v", err)
	}

	if len(gemResp.Candidates) == 0 || len(gemResp.Candidates[0].Content.Parts) == 0 {
		return "", fmt.Errorf("Gemini 未返回描述")
	}

	return gemResp.Candidates[0].Content.Parts[0].Text, nil
}

// callWorkersAI 调用 Cloudflare Workers AI
func callWorkersAI(config AIConfig, prompt string, maxTokens int) (string, error) {
	model := config.Model
	if model == "" {
		model = "@cf/google/gemma-4-26b-a4b-it"
	}

	// Workers AI 需要 Account ID 和 API Token
	// BaseURL 格式: https://api.cloudflare.com/client/v4/accounts/{account_id}/ai/run/{model}
	// APIKey 是 Cloudflare API Token
	aiReq := WorkersAIRequest{
		MaxTokens: maxTokens,
		Messages: []OpenAIChatMessage{
			{Role: "user", Content: prompt},
		},
	}
	// Gemma 4 / GLM 都是推理模型，默认开思考，推理会吃掉 max_tokens、
	// content 回空、思考内容被当描述。与 π-Panel Worker 版一致：
	// URL 或模型名命中 gemma-4 / glm 就关思考，其他模型不加这个参数。
	target := strings.ToLower(config.BaseURL + " " + model)
	if strings.Contains(target, "gemma-4") || strings.Contains(target, "glm") {
		aiReq.ChatTemplateKwargs = map[string]bool{"enable_thinking": false}
	}

	jsonData, err := json.Marshal(aiReq)
	if err != nil {
		return "", fmt.Errorf("构造请求失败: %v", err)
	}

	client := &http.Client{Timeout: 120 * time.Second}
	url := strings.Trim(strings.TrimSpace(config.BaseURL), "\"'")
	if url == "" {
		return "", fmt.Errorf("请配置 Workers AI 的 BaseURL (格式: https://api.cloudflare.com/client/v4/accounts/{account_id}/ai/run/{model})")
	}

	req, err := http.NewRequest("POST", url, bytes.NewBuffer(jsonData))
	if err != nil {
		return "", fmt.Errorf("构造请求失败: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+config.APIKey)

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("调用 Workers AI 失败: %v", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("读取响应失败: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("Workers AI 返回错误: %d", resp.StatusCode)
	}

	var wResp WorkersAIResponse
	if err := json.Unmarshal(body, &wResp); err != nil {
		return "", fmt.Errorf("解析响应失败: %v", err)
	}

	// Workers AI 返回形状因模型而异：result.response / result.choices / 顶层 choices 都要取
	// 只取正文，绝不拿 reasoning_content 兜底（与 π-Panel 一致）：
	// 思考内容一旦被当描述，就会把“分析请求：”这类推理漏进描述框。
	text := wResp.Result.Response
	if text == "" && len(wResp.Result.Choices) > 0 {
		text = wResp.Result.Choices[0].Message.Content
	}
	if text == "" && len(wResp.Choices) > 0 {
		text = wResp.Choices[0].Message.Content
	}
	if text == "" {
		return "", fmt.Errorf("Workers AI 未返回描述")
	}

	return text, nil
}

// normalizeDescription 把 AI 返回规范化到 25 字以内：跳过开场白行（“以下是…”、
// 以冒号结尾的引导行），取第一行有效内容，去首尾引号与空白；超长按标点收尾，不截半截话。
func normalizeDescription(s string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasSuffix(line, "：") || strings.HasSuffix(line, ":") || strings.Contains(line, "以下是") {
			continue
		}
		line = strings.Trim(line, "\"'“”‘’")
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if idx := strings.Index(line, "："); idx > 0 && idx < len(line) && (strings.HasPrefix(line, "描述") || strings.HasPrefix(line, "网站描述")) {
			line = strings.TrimSpace(line[idx+len("："):])
		}
		runes := []rune(line)
		if len(runes) > 25 {
			// 超长时按标点收尾，不硬截半截话：优先在 25 字内最后一个句读处断，
			// 其次逗号处断（保留至少 10 字），都没有才硬截并去掉尾部虚词。
			cut := -1
			for i := 24; i >= 10; i-- {
				if strings.ContainsRune("。！？；", runes[i]) {
					cut = i
					break
				}
			}
			if cut < 0 {
				for i := 24; i >= 10; i-- {
					if strings.ContainsRune("，、", runes[i]) {
						cut = i
						break
					}
				}
			}
			if cut >= 0 {
				line = string(runes[:cut])
			} else {
				line = strings.TrimRight(string(runes[:25]), "的了和与及让把被在为、，：；")
			}
		}
		return strings.TrimSpace(strings.TrimRight(line, "。！？；，、"))
	}
	return ""
}

// GenerateDescription AI 生成网站描述
// @Summary AI 生成网站描述
// @Description 根据网址和标题，使用 AI 生成网站描述
// @Tags Panel
// @Accept json
// @Produce json
// @Param body body GenerateDescriptionRequest true "网址和标题"
// @Success 200 {object} apiReturn.Response{data=GenerateDescriptionResponse}
// @Router /panel/item/generateDescription [post]
func (i *ItemIcon) GenerateDescription(c *gin.Context) {
	var req GenerateDescriptionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		apiReturn.ErrorParamFomat(c, "参数错误")
		return
	}

	if req.URL == "" && req.Title == "" {
		apiReturn.ErrorParamFomat(c, "网址和标题不能都为空")
		return
	}

	// 构造 AI 提示词：25 字以内，只输出描述本身（不要解释、不要加引号、不要加多余文字）
	prompt := fmt.Sprintf("请为以下网站生成一句简短的中文描述（15到20字，必须是完整的一句话，不要半截话，只输出描述本身，不要解释、不要加引号、不要加多余文字）：\n网址：%s\n标题：%s", req.URL, req.Title)

	// 获取 AI 配置并调用
	config := getAIConfig(c)
	description, err := callAI(config, prompt)
	if err != nil {
		apiReturn.Error(c, err.Error())
		return
	}

	// 硬上限：模型常不遵守字数要求，返回后统一规范化到 25 字以内
	description = normalizeDescription(description)

	if description == "" {
		apiReturn.Error(c, "AI 返回的描述为空")
		return
	}

	apiReturn.SuccessData(c, GenerateDescriptionResponse{
		Description: description,
	})
}

// BatchGenerateResponse 批量生成响应
type BatchGenerateResponse struct {
	Total     int `json:"total"`
	Success   int `json:"success"`
	Failed    int `json:"failed"`
	Skipped   int `json:"skipped"`
	Remaining int `json:"remaining"`
}

// BatchGenerateDescriptions 批量为没有描述的链接生成描述
// @Summary 批量生成描述
// @Description 扫描所有没有描述的链接，调用 AI 生成简介
// @Tags Panel
// @Produce json
// @Success 200 {object} apiReturn.Response{data=BatchGenerateResponse}
// @Router /panel/item/batchGenerateDescriptions [post]
func (i *ItemIcon) BatchGenerateDescriptions(c *gin.Context) {
	userInfo, _ := base.GetCurrentUserInfo(c)
	if userInfo.ID == 0 {
		apiReturn.Error(c, "未登录")
		return
	}

	// 查找所有没有描述的项目
	var items []models.ItemIcon
	if err := global.Db.Raw("SELECT * FROM item_icon WHERE user_id = ? AND (description IS NULL OR TRIM(description) = '') AND deleted_at IS NULL LIMIT 20", userInfo.ID).Scan(&items).Error; err != nil {
		apiReturn.Error(c, "查询失败: "+err.Error())
		return
	}

	if len(items) == 0 {
		apiReturn.SuccessData(c, BatchGenerateResponse{Total: 0, Success: 0, Failed: 0, Skipped: 0})
		return
	}

	config := getAIConfig(c)
	result := BatchGenerateResponse{Total: len(items)}

	for _, item := range items {
		if item.Url == "" && item.Title == "" {
			result.Skipped++
			continue
		}

		prompt := fmt.Sprintf("请为以下网站生成一句简短的中文描述（15到20字，必须是完整的一句话，不要半截话，只输出描述本身，不要解释、不要加引号、不要加多余文字）：\n网址：%s\n标题：%s", item.Url, item.Title)
		description, err := callAI(config, prompt)
		if err != nil {
			result.Failed++
			continue
		}

		description = normalizeDescription(description)
		if description == "" {
			result.Failed++
			continue
		}

		// 更新数据库
		if err := global.Db.Model(&models.ItemIcon{}).Where("id = ?", item.ID).Update("description", description).Error; err != nil {
			result.Failed++
			continue
		}

		result.Success++
	}
	var remain int64
	global.Db.Raw("SELECT COUNT(*) FROM item_icon WHERE user_id = ? AND (description IS NULL OR TRIM(description) = '') AND deleted_at IS NULL", userInfo.ID).Scan(&remain)
	result.Remaining = int(remain)
	apiReturn.SuccessData(c, result)
}

// CountMissingDescriptionsResponse 缺少描述的链接数量
type CountMissingDescriptionsResponse struct {
	Count int `json:"count"`
}

// CountMissingDescriptions 统计缺少描述的链接数量
// @Summary 统计缺少描述的链接
// @Tags Panel
// @Produce json
// @Success 200 {object} apiReturn.Response{data=CountMissingDescriptionsResponse}
// @Router /panel/item/countMissingDescriptions [post]
func (i *ItemIcon) CountMissingDescriptions(c *gin.Context) {
	userInfo, _ := base.GetCurrentUserInfo(c)
	if userInfo.ID == 0 {
		apiReturn.Error(c, "未登录")
		return
	}

	var count int64
	if err := global.Db.Raw("SELECT COUNT(*) FROM item_icon WHERE (description IS NULL OR TRIM(description) = '') AND deleted_at IS NULL").Scan(&count).Error; err != nil {
		apiReturn.Error(c, "查询失败: "+err.Error())
		return
	}

	apiReturn.SuccessData(c, CountMissingDescriptionsResponse{Count: int(count)})
}
