package aichat

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"time"
)

func itoa(n int) string { return strconv.Itoa(n) }

func nowMs() int64 { return time.Now().UnixMilli() }

// runeSlice 按字符截断（JS 的 slice 对 BMP 内中文等价于按字符）。
func runeSlice(s string, n int) string {
	if n <= 0 {
		return ""
	}
	i := 0
	for pos := range s {
		if i == n {
			return s[:pos]
		}
		i++
	}
	return s
}

func runeLen(s string) int { return len([]rune(s)) }

// toJSON 不转义 & < >：给模型看的工具结果里网址要原样，否则模型会把 \u0026 抄进链接。
func toJSON(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "{}"
	}
	return strings.TrimRight(buf.String(), "\n")
}

func round2(x float64) float64 { return math.Round(x*100) / 100 }

func sha16(text string) string {
	h := sha256.Sum256([]byte(text))
	return hex.EncodeToString(h[:8])
}

const base36 = "0123456789abcdefghijklmnopqrstuvwxyz"

// NewID 形如 s_xxxxxxxxxxxxxx / p_xxxxxxxxxxxxxx（14 位小写字母数字）
func NewID(prefix string) string {
	b := make([]byte, 14)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = base36[int(b[i])%36]
	}
	return prefix + string(b)
}

func safeJSON(s string) any {
	if s == "" {
		return nil
	}
	var v any
	if json.Unmarshal([]byte(s), &v) != nil {
		return nil
	}
	return v
}

// num 把 JSON 里的数字/数字字符串转成正整数，失败返回 0。
func num(v any) int {
	switch x := v.(type) {
	case float64:
		if x > 0 && !math.IsInf(x, 0) {
			return int(math.Trunc(x))
		}
	case int:
		if x > 0 {
			return x
		}
	case int64:
		if x > 0 {
			return int(x)
		}
	case json.Number:
		f, err := x.Float64()
		if err == nil && f > 0 {
			return int(math.Trunc(f))
		}
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		if err == nil && f > 0 && !math.IsInf(f, 0) {
			return int(math.Trunc(f))
		}
	}
	return 0
}

// clampInt 对应 TS 的 int(v, def, min, max)
func clampInt(v any, def, min, max int) int {
	var f float64
	switch x := v.(type) {
	case float64:
		f = x
	case string:
		p, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		if err != nil {
			return def
		}
		f = p
	case nil:
		return def
	default:
		return def
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return def
	}
	n := int(math.Trunc(f))
	if n < min {
		n = min
	}
	if n > max {
		n = max
	}
	return n
}

func str(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		if x {
			return "true"
		}
		return "false"
	default:
		b, _ := json.Marshal(x)
		return string(b)
	}
}

func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case float64:
		return x != 0
	default:
		return true
	}
}
