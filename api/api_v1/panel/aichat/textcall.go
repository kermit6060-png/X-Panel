package aichat

// 文本形式的工具调用兜底（QA 2026-12-17 #4）。
//
// Gemma 等模型在 Workers AI 上偶尔不走原生 tool_calls，而是把调用写进正文，例如：
//
//	TOOL_CALL
//	function=propose_changes
//	parameter description: 删除 Github……
//	operations: [{"type":"delete","item_id":59}]
//
// 以前这段原样流给了用户，也没有确认卡。这里做两件事：
//  1. StreamGuard：流式输出时一旦看到工具调用标记就不再往前端推，标记之前的正常文字照常推；
//  2. ParseTextToolCalls：从正文里解析出工具调用，交给编排层按原生调用处理，正文里的调用文本删掉。

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// 工具调用标记（不区分大小写）。顺序无关，取最早出现的位置。
var textCallMarkers = []string{
	"tool_call", "<tool_call", "<|tool_call", "```tool", "function=", "function_call", "<function",
}

func markerIndex(s string) int {
	low := strings.ToLower(s)
	best := -1
	for _, m := range textCallMarkers {
		if i := strings.Index(low, m); i >= 0 && (best < 0 || i < best) {
			best = i
		}
	}
	return best
}

// maxMarkerLen 用于判断缓冲尾部是否可能是半个标记
var maxMarkerLen = func() int {
	n := 0
	for _, m := range textCallMarkers {
		if len(m) > n {
			n = len(m)
		}
	}
	return n
}()

// StreamGuard 包一层 onDelta：看到工具调用标记后吞掉剩余输出。
type StreamGuard struct {
	out     func(string)
	pending string
	blocked bool
}

func NewStreamGuard(out func(string)) *StreamGuard { return &StreamGuard{out: out} }

func (g *StreamGuard) Write(t string) {
	if g.blocked || g.out == nil {
		return
	}
	g.pending += t
	if i := markerIndex(g.pending); i >= 0 {
		if pre := strings.TrimRight(g.pending[:i], " \n\t`"); pre != "" {
			g.out(pre)
		}
		g.pending = ""
		g.blocked = true
		return
	}
	// 只扣住“可能是半个标记”的尾巴（v3.4：原来固定扣住最后 14 字节，短句要等整轮结束才出来）
	hold := markerPrefixTail(g.pending)
	cut := len(g.pending) - hold
	for cut > 0 && cut < len(g.pending) && !utf8Start(g.pending[cut]) {
		cut--
	}
	if cut > 0 {
		g.out(g.pending[:cut])
		g.pending = g.pending[cut:]
	}
}

// markerPrefixTail s 的最长后缀、且是某个工具调用标记的前缀，返回其长度（不区分大小写）
func markerPrefixTail(s string) int {
	low := strings.ToLower(s)
	best := 0
	for _, m := range textCallMarkers {
		for n := len(m) - 1; n > best; n-- {
			if n <= len(low) && strings.HasSuffix(low, m[:n]) {
				best = n
				break
			}
		}
	}
	return best
}

// Flush 本次模型调用结束：没被拦截就把剩下的推出去。
func (g *StreamGuard) Flush() {
	if !g.blocked && g.pending != "" && g.out != nil {
		g.out(g.pending)
	}
	g.pending = ""
}

// Blocked 本次输出里出现过工具调用标记。
func (g *StreamGuard) Blocked() bool { return g.blocked }

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

var (
	reFuncName   = regexp.MustCompile(`(?i)(?:function\s*[=:]\s*|"name"\s*:\s*"|call:\s*|<function=)([a-z_][a-z0-9_]*)`)
	reParamLine  = regexp.MustCompile(`(?m)^\s*(?:parameter\s+|param\s+|-\s*)?([a-zA-Z_][a-zA-Z0-9_]*)\s*[:=]\s*(.+?)\s*$`)
	reJSONObject = regexp.MustCompile(`(?s)\{.*\}`)
)

// ParseTextToolCalls 从正文里解析工具调用。只认 allowed 里的工具名。
// 返回解析出的调用，以及去掉调用文本后的正文（标记之前的部分）。
func ParseTextToolCalls(content string, allowed map[string]bool) ([]ToolCall, string) {
	i := markerIndex(content)
	if i < 0 {
		return nil, content
	}
	before := strings.TrimRight(content[:i], " \n\t`")
	body := content[i:]
	m := reFuncName.FindStringSubmatch(body)
	if m == nil || !allowed[m[1]] {
		// 有标记但认不出工具：不给用户看调用文本，交给上层当空回处理
		return nil, before
	}
	name := m[1]
	args := map[string]any{}

	// 1) 整段是 JSON：{"name":..,"arguments":{..}} 或 {"arguments":"..."} 或直接是参数对象
	if js := reJSONObject.FindString(body); js != "" {
		var obj map[string]any
		if json.Unmarshal([]byte(js), &obj) == nil {
			switch a := obj["arguments"].(type) {
			case map[string]any:
				args = a
			case string:
				_ = json.Unmarshal([]byte(a), &args)
			default:
				if p, ok := obj["parameters"].(map[string]any); ok {
					args = p
				} else if _, hasName := obj["name"]; !hasName {
					args = obj
				}
			}
		}
	}
	// 2) key: value 逐行（value 能解析成 JSON 就用 JSON）
	if len(args) == 0 {
		lines := strings.Split(body, "\n")
		for k := 0; k < len(lines); k++ {
			pm := reParamLine.FindStringSubmatch(lines[k])
			if pm == nil {
				continue
			}
			key, val := pm[1], pm[2]
			if strings.EqualFold(key, "function") || strings.EqualFold(key, "tool_call") {
				continue
			}
			// 跨行的 JSON 数组/对象：一直拼到能解析为止
			if strings.HasPrefix(val, "[") || strings.HasPrefix(val, "{") {
				buf := val
				var v any
				for json.Unmarshal([]byte(buf), &v) != nil && k+1 < len(lines) {
					k++
					buf += "\n" + lines[k]
				}
				if json.Unmarshal([]byte(buf), &v) == nil {
					args[key] = v
					continue
				}
			}
			var v any
			if json.Unmarshal([]byte(val), &v) == nil {
				args[key] = v
			} else {
				args[key] = strings.Trim(val, `"'`)
			}
		}
	}
	b, _ := json.Marshal(args)
	call := ToolCall{ID: fmt.Sprintf("txt_%d", time.Now().UnixNano()), Type: "function", Function: ToolCallFunc{Name: name, Arguments: string(b)}}
	return []ToolCall{call}, before
}
