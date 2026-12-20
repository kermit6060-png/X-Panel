package aichat

// 模型调用：OpenAI 兼容 Chat Completions + 原生 tools + 流式（对应 CF 版 llm.ts）。
// Workers AI 的 /ai/run/{model} 配置会自动换成 /ai/v1/chat/completions。
// 一律走 stream：Workers AI 上 Gemma 4 的非流式响应在长上下文时可能吞掉输出。

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

const DefaultWorkersModel = "@cf/google/gemma-4-26b-a4b-it"

// FallbackWorkersModel 提速版：主模型（如 GLM-4.7-Flash）429/5xx/超时/连续两次空回时，同一个 Workers AI 账号上兜底用的模型
const FallbackWorkersModel = "@cf/google/gemma-4-26b-a4b-it"

// IsGLMModel 模型名里带 glm（@cf/zai-org/glm-4.7-flash 等）：要关思考、不发 top_k/repetition_penalty
func IsGLMModel(model string) bool { return strings.Contains(strings.ToLower(model), "glm") }

// CleanValue 清掉粘贴配置时带进来的首尾空白和引号（BaseURL 末尾多一个 " 曾让 AI 生成报 parse 错、对话模型名带引号）。
func CleanValue(s string) string {
	return strings.Trim(strings.TrimSpace(s), "\"'“”‘’ \t\r\n")
}

// ModelOf 这套配置实际调用的模型名（取不到时为空）
func ModelOf(cfg AIConfig) string {
	ep, err := EndpointOf(cfg)
	if err != nil {
		return ""
	}
	return ep.Model
}

// FallbackConfig 主模型失败后的兜底配置：只有 provider=workers-ai 且主模型不是 Gemma（如 GLM-4.7-Flash）时才有。
// 同一个账号地址（/ai/run/{model} 换成 Gemma，或 /v1 网关只换 model 字段）、同一个 Key。
// 家里网关（openai 等其它 provider）不换模型，沿用原来的重试逻辑。
func FallbackConfig(cfg AIConfig) (AIConfig, bool) {
	if cfg.Provider != "workers-ai" {
		return cfg, false
	}
	cur := ModelOf(cfg)
	// 主模型本身就是 Gemma（任何 gemma 型号）：不换，沿用原来的“精简重试 / 忙时重试”
	if cur == "" || strings.EqualFold(cur, FallbackWorkersModel) || strings.Contains(strings.ToLower(cur), "gemma") {
		return cfg, false
	}
	fb := cfg
	base := strings.TrimRight(CleanValue(cfg.BaseURL), "/")
	if i := strings.LastIndex(base, "/ai/run/"); i >= 0 {
		fb.BaseURL = base[:i] + "/ai/run/" + FallbackWorkersModel
	} else {
		fb.Model = FallbackWorkersModel
	}
	return fb, true
}

// IsEmptyResult 模型既没给文字也没给工具调用（GLM/Gemma 偶发）：按失败处理
func IsEmptyResult(r *ChatResult) bool {
	return r == nil || (strings.TrimSpace(r.Content) == "" && len(r.ToolCalls) == 0)
}

type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function ToolCallFunc `json:"function"`
}

type ToolCallFunc struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type ChatMsg struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	Name       string     `json:"name,omitempty"`
}

// MarshalJSON 带 tool_calls 的 assistant 消息 content 为空时发 null（与 OpenAI 规范一致）。
func (m ChatMsg) MarshalJSON() ([]byte, error) {
	type alias ChatMsg
	if m.Role == "assistant" && len(m.ToolCalls) > 0 && m.Content == "" {
		return json.Marshal(struct {
			alias
			Content *string `json:"content"`
		}{alias: alias(m), Content: nil})
	}
	return json.Marshal(alias(m))
}

type ToolDef struct {
	Type     string      `json:"type"`
	Function ToolDefFunc `json:"function"`
}

type ToolDefFunc struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Parameters  any    `json:"parameters"`
}

type ChatRequest struct {
	Messages    []ChatMsg
	Tools       []ToolDef
	MaxTokens   int
	Temperature *float64
	Timeout     time.Duration
	// IdleTimeout 流式输出开始后，超过这么久没有新数据就判定卡住（0 = 不限）。整次调用仍受 Timeout 约束。
	IdleTimeout time.Duration
}

// TimeoutError 模型调用超时。Partial 是超时前已经收到的内容（可能为空），调用方可以保留已生成的部分（QA r2 #1）。
// Stage: first = 一个字都还没收到；stream = 输出到一半；idle = 输出中途停住超过 IdleTimeout。
type TimeoutError struct {
	Stage   string
	Partial *ChatResult
}

func (e *TimeoutError) Error() string { return "模型响应超时" }

// ProviderError 模型服务返回了非 2xx（或根本连不上，Status=0）。
// Error() 只给用户看的中文说明；原始响应体只在 Chat 里写进服务端日志，绝不回给前端（QA r3 #2：
// 普通用户在对话里直接看到了 401 "Invalid API key" / authentication_error）。
type ProviderError struct {
	Status int
	Quota  bool // 响应体提到额度（Workers AI neurons / quota / daily limit）
}

// MsgModelConfig 模型配置有误（密钥无效、没有权限、地址或模型名不对）时给用户的话
const MsgModelConfig = "AI 服务暂时不可用（模型配置有误），请联系管理员"

func (e *ProviderError) Error() string {
	switch {
	case e.Quota:
		return "今天的 AI 额度用完了，明天自动恢复；急用请联系管理员"
	case e.Status == 0:
		return "暂时连不上 AI 服务，请稍后再试；多次出现请联系管理员"
	case e.Status == 401 || e.Status == 403 || e.Status == 404:
		return MsgModelConfig
	case e.Status == 429:
		return "AI 服务这会儿太忙，过一分钟再试"
	case e.Status >= 500:
		return "AI 服务暂时出错了，稍后再发一次试试"
	}
	return "AI 服务拒绝了这次请求，再发一次试试；多次出现请联系管理员"
}

var reLogSecret = regexp.MustCompile(`(?i)(bearer\s+|api[_-]?key["':=\s]+|sk-|key=)[A-Za-z0-9_\-\.]{6,}`)

// logSafe 日志里的响应体：去换行、截断、抹掉可能回显的密钥
func logSafe(s string) string {
	s = strings.NewReplacer("\n", " ", "\r", " ").Replace(s)
	s = reLogSecret.ReplaceAllString(s, "${1}***")
	return runeSlice(s, 300)
}

// IsTimeout 是不是模型超时
func IsTimeout(err error) (*TimeoutError, bool) {
	var te *TimeoutError
	if errors.As(err, &te) {
		return te, true
	}
	return nil, false
}

type ChatResult struct {
	Content      string
	ToolCalls    []ToolCall
	FinishReason string
}

// LLMClient 调模型用的 HTTP 客户端（不走 SSRF 防护：模型地址是主人在 AI 设置里配的，可能是局域网网关）。
var LLMClient = &http.Client{}

type Endpoint struct{ URL, Model, Key string }

// EndpointOf 把面板 AI 设置换算成 chat/completions 地址。
//   - workers-ai + .../ai/run/{model} → .../ai/v1/chat/completions，model 取路径里的
//   - gemini + generativelanguage 地址 → Google 的 OpenAI 兼容端点
//   - 其余（openai、本地网关、workers-ai 但填的是 /v1 网关）→ {base}/chat/completions
func EndpointOf(cfg AIConfig) (Endpoint, error) {
	base := strings.TrimRight(CleanValue(cfg.BaseURL), "/")
	if base == "" {
		return Endpoint{}, errors.New("AI 还没有配置好，请联系管理员在面板 AI 设置里填写模型地址")
	}
	if cfg.Provider == "workers-ai" {
		if i := strings.LastIndex(base, "/ai/run/"); i >= 0 {
			return Endpoint{URL: base[:i] + "/ai/v1/chat/completions", Model: CleanValue(base[i+len("/ai/run/"):]), Key: CleanValue(cfg.APIKey)}, nil
		}
	}
	if cfg.Provider == "gemini" && strings.Contains(base, "generativelanguage.googleapis.com") && !strings.Contains(base, "/openai") {
		model := cfg.Model
		if model == "" {
			model = "gemini-2.0-flash"
		}
		return Endpoint{URL: "https://generativelanguage.googleapis.com/v1beta/openai/chat/completions", Model: model, Key: CleanValue(cfg.APIKey)}, nil
	}
	root := strings.TrimSuffix(base, "/chat/completions")
	model := CleanValue(cfg.Model)
	if model == "" && cfg.Provider == "workers-ai" {
		model = DefaultWorkersModel
	}
	return Endpoint{URL: root + "/chat/completions", Model: model, Key: CleanValue(cfg.APIKey)}, nil
}

// Chat 调一次模型。onDelta 收到可见文字增量。
func Chat(ctx context.Context, cfg AIConfig, req ChatRequest, onDelta func(string)) (*ChatResult, error) {
	ep, err := EndpointOf(cfg)
	if err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := req.Timeout
	if timeout == 0 {
		timeout = 60 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	maxTokens := req.MaxTokens
	if maxTokens == 0 {
		maxTokens = 1200
	}
	temp := 0.6
	if req.Temperature != nil {
		temp = *req.Temperature
	}
	body := map[string]any{
		"model":       ep.Model,
		"messages":    req.Messages,
		"max_tokens":  maxTokens,
		"temperature": temp,
		"stream":      true,
	}
	// 提速版：GLM-4.7-Flash 默认会先“思考”（reasoning_content），首字要等十几秒。导航对话不需要，关掉。
	// GLM 不接受 top_k / repetition_penalty（这里本来也不发，写明以免以后加参数时误加）。
	if IsGLMModel(ep.Model) {
		body["chat_template_kwargs"] = map[string]any{"enable_thinking": false}
		delete(body, "top_k")
		delete(body, "repetition_penalty")
	}
	if len(req.Tools) > 0 {
		body["tools"] = req.Tools
		body["tool_choice"] = "auto"
	}
	payload, _ := json.Marshal(body)
	hreq, err := http.NewRequestWithContext(ctx, "POST", ep.URL, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("模型地址不合法：%v", err)
	}
	hreq.Header.Set("Content-Type", "application/json")
	hreq.Header.Set("Accept", "text/event-stream")
	if ep.Key != "" {
		hreq.Header.Set("Authorization", "Bearer "+ep.Key)
	}
	resp, err := LLMClient.Do(hreq)
	if err != nil {
		if ctx.Err() != nil {
			return nil, &TimeoutError{Stage: "first"}
		}
		// 细节（地址、底层错误）只进服务端日志，不给用户（QA r3 #2）
		log.Printf("[ai-v3] model request failed: model=%s err=%s", ep.Model, shortErr(err))
		return nil, &ProviderError{Status: 0}
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		t, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
		pe := &ProviderError{Status: resp.StatusCode, Quota: reErrQuota.Match(t)}
		// 原始报错（401 Invalid API key 之类）只记服务端日志；不记密钥、不记请求体（QA r3 #2）
		log.Printf("[ai-v3] model provider error: status=%d model=%s body=%s", resp.StatusCode, ep.Model, logSafe(string(t)))
		return nil, pe
	}
	if !strings.Contains(resp.Header.Get("Content-Type"), "event-stream") {
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if err != nil {
			if ctx.Err() != nil {
				return nil, &TimeoutError{Stage: "first"}
			}
			return nil, err
		}
		return fromJSON(raw, onDelta), nil
	}

	type acc struct{ id, name, args string }
	var calls []*acc
	content := strings.Builder{}
	finish := ""
	rd := bufio.NewReaderSize(resp.Body, 64*1024)
	// 空闲看门狗：第一条数据到了以后才开始计时（首字慢是 Gemma 在处理长上下文，正常；中途停住才是卡死）
	var idle *time.Timer
	idleFired := make(chan struct{})
	var idleOnce sync.Once
	if req.IdleTimeout > 0 {
		defer func() {
			if idle != nil {
				idle.Stop()
			}
		}()
	}
	got := false
	for {
		line, err := rd.ReadString('\n')
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "data:") && req.IdleTimeout > 0 {
			if idle == nil {
				idle = time.AfterFunc(req.IdleTimeout, func() { idleOnce.Do(func() { close(idleFired) }); cancel() })
			} else {
				idle.Reset(req.IdleTimeout)
			}
		}
		if strings.HasPrefix(line, "data:") {
			got = true
			data := strings.TrimSpace(line[5:])
			if data != "" && data != "[DONE]" {
				var j struct {
					Response *string `json:"response"`
					Choices  []struct {
						Delta        *streamDelta `json:"delta"`
						Message      *streamDelta `json:"message"`
						FinishReason *string      `json:"finish_reason"`
					} `json:"choices"`
				}
				if json.Unmarshal([]byte(data), &j) == nil {
					if len(j.Choices) == 0 {
						// 少数情况下 Workers AI 回原生格式 {response, tool_calls}
						if j.Response != nil && *j.Response != "" {
							content.WriteString(*j.Response)
							if onDelta != nil {
								onDelta(*j.Response)
							}
						}
					} else {
						ch := j.Choices[0]
						d := ch.Delta
						if d == nil {
							d = ch.Message
						}
						if d != nil {
							if d.Content != "" {
								content.WriteString(d.Content)
								if onDelta != nil {
									onDelta(d.Content)
								}
							}
							for _, tc := range d.ToolCalls {
								idx := len(calls)
								if tc.Index != nil {
									idx = *tc.Index
								}
								for len(calls) <= idx {
									calls = append(calls, nil)
								}
								if calls[idx] == nil {
									calls[idx] = &acc{}
								}
								cur := calls[idx]
								if tc.ID != "" {
									cur.id = tc.ID
								}
								cur.name += tc.Function.Name
								cur.args += rawArgs(tc.Function.Arguments)
							}
						}
						if ch.FinishReason != nil && *ch.FinishReason != "" {
							finish = *ch.FinishReason
						}
					}
				}
			}
		}
		if err != nil {
			if err != io.EOF && ctx.Err() != nil {
				stage := "stream"
				select {
				case <-idleFired:
					stage = "idle"
				default:
					if !got {
						stage = "first"
					}
				}
				// 只保留已经收到的文字；没收完的工具调用参数是半截 JSON，丢掉
				return nil, &TimeoutError{Stage: stage, Partial: &ChatResult{Content: content.String(), FinishReason: "timeout"}}
			}
			break
		}
	}
	out := &ChatResult{Content: content.String(), FinishReason: finish}
	for i, c := range calls {
		if c == nil || c.name == "" {
			continue
		}
		id := c.id
		if id == "" {
			id = fmt.Sprintf("call_%d_%d", time.Now().UnixMilli(), i)
		}
		args := c.args
		if args == "" {
			args = "{}"
		}
		out.ToolCalls = append(out.ToolCalls, ToolCall{ID: id, Type: "function", Function: ToolCallFunc{Name: c.name, Arguments: args}})
	}
	return out, nil
}

type streamDelta struct {
	Content string `json:"content"`
	// ReasoningContent GLM 等推理模型的思考过程：只解析、不拼进回答、不推给前端（提速版：丢弃）
	ReasoningContent string `json:"reasoning_content"`
	ToolCalls        []struct {
		Index    *int   `json:"index"`
		ID       string `json:"id"`
		Name     string `json:"name"`
		Function struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		} `json:"function"`
		Arguments json.RawMessage `json:"arguments"`
	} `json:"tool_calls"`
}

// rawArgs arguments 可能是字符串，也可能是对象（个别模型），统一成字符串。
func rawArgs(r json.RawMessage) string {
	if len(r) == 0 || string(r) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(r, &s) == nil {
		return s
	}
	return string(r)
}

func fromJSON(raw []byte, onDelta func(string)) *ChatResult {
	var j struct {
		Choices []struct {
			Message      streamDelta `json:"message"`
			FinishReason string      `json:"finish_reason"`
		} `json:"choices"`
		Result struct {
			Response  string `json:"response"`
			ToolCalls []struct {
				ID        string          `json:"id"`
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
				Function  struct {
					Name      string          `json:"name"`
					Arguments json.RawMessage `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"result"`
	}
	_ = json.Unmarshal(raw, &j)
	out := &ChatResult{}
	type tc struct {
		id, name string
		args     json.RawMessage
	}
	var list []tc
	if len(j.Choices) > 0 {
		out.Content = j.Choices[0].Message.Content
		out.FinishReason = j.Choices[0].FinishReason
		for _, c := range j.Choices[0].Message.ToolCalls {
			name, args := c.Function.Name, c.Function.Arguments
			if name == "" {
				name, args = c.Name, c.Arguments
			}
			list = append(list, tc{c.ID, name, args})
		}
	}
	if out.Content == "" {
		out.Content = j.Result.Response
	}
	if len(list) == 0 {
		for _, c := range j.Result.ToolCalls {
			name, args := c.Function.Name, c.Function.Arguments
			if name == "" {
				name, args = c.Name, c.Arguments
			}
			list = append(list, tc{c.ID, name, args})
		}
	}
	if out.Content != "" && onDelta != nil {
		onDelta(out.Content)
	}
	for i, c := range list {
		if c.name == "" {
			continue
		}
		id := c.id
		if id == "" {
			id = fmt.Sprintf("call_%d_%d", time.Now().UnixMilli(), i)
		}
		a := rawArgs(c.args)
		if a == "" {
			a = "{}"
		}
		out.ToolCalls = append(out.ToolCalls, ToolCall{ID: id, Type: "function", Function: ToolCallFunc{Name: c.name, Arguments: a}})
	}
	return out
}
