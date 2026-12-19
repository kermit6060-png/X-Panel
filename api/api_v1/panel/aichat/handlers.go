package aichat

// gin 入口。响应信封与 apiReturn 完全一致：成功 {code:0,msg:"OK",data}，失败 {code:-1,msg}。
// 这里不 import apiReturn/global，是为了让本包能脱离全局状态单测。

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"sun-panel/models"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// Deps 与全局状态的接线（由 api/api_v1/panel/aiV3.go 提供）。
type Deps struct {
	DB     func() *gorm.DB
	Who    func(c *gin.Context) Identity
	Config func(userID int) (chat AIConfig, base AIConfig)
}

type Handlers struct {
	Deps       Deps
	TurnBudget time.Duration
}

func NewHandlers(d Deps) *Handlers { return &Handlers{Deps: d} }

// OK / Fail 与 apiReturn.SuccessData / apiReturn.Error 同形
func OK(c *gin.Context, data any) {
	out := gin.H{"code": 0, "msg": "OK"}
	if data != nil {
		out["data"] = data
	}
	c.JSON(http.StatusOK, out)
}

func Fail(c *gin.Context, msg string) {
	c.JSON(http.StatusOK, gin.H{"code": -1, "msg": msg})
}

func readBody(c *gin.Context) map[string]any {
	b, _ := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
	var m map[string]any
	if json.Unmarshal(b, &m) != nil || m == nil {
		m = map[string]any{}
	}
	return m
}

func (h *Handlers) svc() *Service {
	return &Service{DB: h.Deps.DB(), TurnBudget: h.TurnBudget}
}

func (h *Handlers) ready(c *gin.Context) bool {
	if h.Deps.DB() == nil {
		Fail(c, "数据库未就绪")
		return false
	}
	return true
}

// Chat POST /panel/ai/chat（Accept: text/event-stream 时 SSE，否则 JSON）
func (h *Handlers) Chat(c *gin.Context) {
	if !h.ready(c) {
		return
	}
	who := h.Deps.Who(c)
	body := readBody(c)
	// 兼容旧前端：{messages:[...]} 取最后一条用户消息
	text := str(body["message"])
	if _, has := body["message"]; !has {
		if msgs, ok := body["messages"].([]any); ok {
			for i := len(msgs) - 1; i >= 0; i-- {
				if m, ok := msgs[i].(map[string]any); ok && m["role"] == "user" {
					text = str(m["content"])
					break
				}
			}
		}
	}
	chatCfg, baseCfg := h.Deps.PanelConfig(who.UserID)
	in := TurnInput{Who: who, Message: text, SessionID: str(body["sessionId"]), Debug: truthy(body["debug"]), Chat: chatCfg, Base: baseCfg}
	svc := h.svc()
	ctx := c.Request.Context()

	if !strings.Contains(c.GetHeader("Accept"), "text/event-stream") {
		// v3.6：非流式入口也走同一个看门狗
		res, err := svc.TurnWithWatchdog(ctx, in, nil)
		if res == nil && err == nil {
			return // 客户端已断开
		}
		if err != nil {
			Fail(c, FriendlyErr(err))
			return
		}
		OK(c, res)
		return
	}

	w := c.Writer
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	var mu sync.Mutex
	closed := false
	send := func(event string, data any) {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			return
		}
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, toJSON(data))
		w.Flush()
	}
	// 心跳：模型思考期间每 8 秒（XPANEL_SSE_HEARTBEAT，3~15 秒）发一条 progress 事件，防止反代/Funnel/浏览器因空闲断开
	// （QA #7 “Failed to fetch”；QA r3 #3：部署版用 55 秒心跳，51 秒的一轮照样 network error —— 第一次心跳必须在 ≤8 秒内）
	stop := make(chan struct{})
	hb := HeartbeatInterval()
	go func() {
		t := time.NewTicker(hb)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ctx.Done():
				return
			case <-t.C:
				mu.Lock()
				if !closed {
					// v3.5 #3：SSE 注释行保活（反代/CDN 只认字节流），再加一条前端认识的 progress 心跳（前端据此重置空闲计时）
					fmt.Fprint(w, ": keepalive\n\n")
					fmt.Fprintf(w, "event: progress\ndata: %s\n\n", toJSON(J{"text": "思考中", "heartbeat": true}))
					w.Flush()
				}
				mu.Unlock()
			}
		}
	}()
	defer func() {
		close(stop)
		mu.Lock()
		closed = true
		mu.Unlock()
	}()
	send("progress", J{"text": "思考中"})
	// v3.5 #2/#3：看门狗。Turn 内部已按 XPANEL_AI_TURN_BUDGET 收尾；万一某个环节没响应 ctx（数据库锁、第三方库），
	// 到「预算 + WatchdogSlack」也一定发出 done 事件结束这条流，前端不会永远停在“思考中”。
	// v3.6：看门狗只有一份（TurnWithWatchdog），SSE 和非流式两个入口共用。
	res, err := svc.TurnWithWatchdog(ctx, in, send)
	if ctx.Err() != nil && res == nil && err == nil {
		return
	}
	if err != nil {
		send("error", J{"message": FriendlyErr(err)})
		return
	}
	send("done", res)
}

// TurnWithWatchdog 一轮对话 + 入口看门狗（v3.5 设计，v3.6 抽成一个函数给 SSE / 非流式共用）：
// 硬上限（HardLimit）+ WatchdogSlack 到了 Turn 还没返回，直接给用户兜底回答（WatchdogReply，带会话 id），
// 并取消后台那一轮；之后那一轮再推的事件一律丢弃，不会写到已经结束的流里。
func (s *Service) TurnWithWatchdog(ctx context.Context, in TurnInput, emit func(event string, data any)) (*TurnResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if emit == nil {
		emit = func(string, any) {}
	}
	var mu sync.Mutex
	sid := in.SessionID
	gone := false
	track := func(event string, data any) {
		mu.Lock()
		if gone {
			mu.Unlock()
			return
		}
		if event == "session" {
			if m, ok := data.(J); ok {
				if v, ok := m["sessionId"].(string); ok {
					sid = v
				}
			}
		}
		mu.Unlock()
		emit(event, data)
	}
	tctx, cancel := context.WithCancel(ctx)
	type turnOut struct {
		res *TurnResult
		err error
	}
	ch := make(chan turnOut, 1)
	go func() {
		res, err := s.Turn(tctx, in, track)
		ch <- turnOut{res, err}
	}()
	timer := time.NewTimer(s.HardLimit() + WatchdogSlack)
	defer timer.Stop()
	select {
	case o := <-ch:
		cancel()
		return o.res, o.err
	case <-timer.C:
		mu.Lock()
		gone = true
		cur := sid
		mu.Unlock()
		cancel()
		return &TurnResult{SessionID: cur, Reply: WatchdogReply, Sites: []SiteRef{}, Hits: []SiteRef{}}, nil
	case <-ctx.Done():
		mu.Lock()
		gone = true
		mu.Unlock()
		cancel()
		return nil, nil
	}
}

// WatchdogSlack 看门狗在整轮预算之外多等的时间
var WatchdogSlack = 8 * time.Second

// WatchdogReply 看门狗兜底时的回答
const WatchdogReply = "这次处理太久了（超过了单轮时限），先停在这里。可以说「继续」重试，或换个说法；「健康报告」「检测死链」「查重」「有哪些视频网站」这类说法不需要模型。"

// HardLimit 一轮的硬上限（和 Turn 里的口径一致）
func (s *Service) HardLimit() time.Duration {
	if s.TurnBudget > 0 {
		return s.TurnBudget + TurnGrace
	}
	return HardTurnBudget
}

// 心跳间隔（QA r3 #3）。55 秒这种间隔对反代（nginx proxy_read_timeout 默认 60 秒、部分 CDN 30 秒）和
// Tailscale Funnel 的空闲超时来说太长：两次心跳之间的空档就会被当成空闲连接掐掉。
const (
	DefaultHeartbeat = 8 * time.Second
	MinHeartbeat     = 3 * time.Second
	MaxHeartbeat     = 15 * time.Second
)

// HeartbeatInterval 读 XPANEL_SSE_HEARTBEAT（"8s"、"5"（秒）、"4500ms"），默认 8 秒，夹在 3~15 秒之间。
func HeartbeatInterval() time.Duration {
	return parseHeartbeat(os.Getenv("XPANEL_SSE_HEARTBEAT"))
}

func parseHeartbeat(raw string) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultHeartbeat
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		n, err2 := strconv.ParseFloat(raw, 64)
		if err2 != nil {
			return DefaultHeartbeat
		}
		d = time.Duration(n * float64(time.Second))
	}
	if d < MinHeartbeat {
		d = MinHeartbeat
	}
	if d > MaxHeartbeat {
		d = MaxHeartbeat
	}
	return d
}

func intList(v any) ([]int, bool) {
	arr, ok := v.([]any)
	if !ok {
		return nil, false
	}
	out := make([]int, 0, len(arr))
	for _, x := range arr {
		switch n := x.(type) {
		case float64:
			out = append(out, int(n))
		case string:
			var k int
			if _, err := fmt.Sscanf(n, "%d", &k); err == nil {
				out = append(out, k)
			}
		}
	}
	return out, true
}

// Claim POST /panel/ai/proposal/:id/claim
func (h *Handlers) Claim(c *gin.Context) {
	if !h.ready(c) {
		return
	}
	body := readBody(c)
	idx, has := intList(body["indexes"])
	res, err := h.svc().ClaimExec(h.Deps.Who(c), c.Param("id"), idx, has, truthy(body["execute"]))
	if err != nil {
		Fail(c, err.Error())
		return
	}
	OK(c, res)
}

// Undo POST /panel/ai/proposal/:id/undo 撤销服务端执行过的改动（QA r4）
func (h *Handlers) Undo(c *gin.Context) {
	if !h.ready(c) {
		return
	}
	res, err := h.svc().Undo(h.Deps.Who(c), c.Param("id"))
	if err != nil {
		Fail(c, err.Error())
		return
	}
	OK(c, gin.H{"results": res})
}

// Result POST /panel/ai/proposal/:id/result
func (h *Handlers) Result(c *gin.Context) {
	if !h.ready(c) {
		return
	}
	body := readBody(c)
	var results []ResultItem
	if arr, ok := body["results"].([]any); ok {
		for _, x := range arr {
			m, ok := x.(map[string]any)
			if !ok {
				continue
			}
			idx := -1
			if f, ok := m["index"].(float64); ok {
				idx = int(f)
			}
			results = append(results, ResultItem{Index: idx, OK: truthy(m["ok"]), Error: str(m["error"]), Undone: truthy(m["undone"])})
		}
	}
	if err := h.svc().Result(h.Deps.Who(c), c.Param("id"), truthy(body["cancelled"]), results); err != nil {
		Fail(c, err.Error())
		return
	}
	OK(c, nil)
}

// Session GET /panel/ai/session/:id
func (h *Handlers) Session(c *gin.Context) {
	if !h.ready(c) {
		return
	}
	who := h.Deps.Who(c)
	// v3.5 #25：先判登录，再查会话（访客/未登录不暴露“会话存不存在”）
	if who.Guest || who.UserID <= 0 {
		Fail(c, MsgLoginRequired)
		return
	}
	msgs := SessionMessages(h.Deps.DB(), c.Param("id"), who.UserID, who.Actor())
	if msgs == nil {
		Fail(c, "会话不存在")
		return
	}
	OK(c, gin.H{"messages": msgs})
}

// Brief GET /panel/ai/brief
func (h *Handlers) Brief(c *gin.Context) {
	if !h.ready(c) {
		return
	}
	res, err := h.svc().Brief(h.Deps.Who(c))
	if err != nil {
		Fail(c, "读取面板数据失败")
		return
	}
	// 数字随面板变化（QA r2 #6/#7：简报数字不刷新），禁止浏览器/反代/Service Worker 缓存
	c.Header("Cache-Control", "no-store")
	OK(c, res)
}

// BriefAnonymous 没登录、公开模式拦截器也没放行（未开公开模式 / 带了过期 token）时的 brief：
// 返回成功 + 空数据（anonymous=true），不给任何面板数据，也不回 1001 —— 否则 SPA 会把访客当成登录过期踢去登录页（QA r2 #5）。
func BriefAnonymous(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	OK(c, gin.H{"total": 0, "bookmarks": 0, "duplicates": 0, "noDescription": 0, "noIcon": 0, "role": 0, "username": "",
		"groups": 0, "privateGroups": 0, "guest": true, "anonymous": true})
}

// captureWriter 吞掉被包住的中间件写出的响应（用来判断它是放行还是拒绝）
type captureWriter struct {
	gin.ResponseWriter
	status int
	buf    []byte
}

func (w *captureWriter) WriteHeader(code int)        { w.status = code }
func (w *captureWriter) WriteHeaderNow()             {}
func (w *captureWriter) Write(b []byte) (int, error) { w.buf = append(w.buf, b...); return len(b), nil }
func (w *captureWriter) WriteString(s string) (int, error) {
	w.buf = append(w.buf, s...)
	return len(s), nil
}
func (w *captureWriter) Written() bool { return len(w.buf) > 0 || w.status != 0 }
func (w *captureWriter) Status() int   { return w.status }
func (w *captureWriter) Size() int     { return len(w.buf) }
func (w *captureWriter) Flush()        {}

// GuestTolerant 只读、访客可用的接口（/ai/brief、/smart/index）用：先跑原有的公开模式拦截器；
//   - 拦截器放行（主人已登录，或公开模式访客）→ 正常处理（访客照样只拿到公开数据，口径在 LoadPanel 里）
//   - 拦截器拒绝（回 1001：没开公开模式、或带了过期/无效 token）→ 不把 1001 透传，改回 anon（成功 + 空数据）
//
// 这样首页这两个附属请求不会再触发 SPA 的“登录过期”跳转（QA r2 #5）；真正需要登录的接口仍按原样回 1001。
// 这里不泄露任何数据：anon 里没有面板内容。
func GuestTolerant(interceptor gin.HandlerFunc, h gin.HandlerFunc, anon gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		orig := c.Writer
		cw := &captureWriter{ResponseWriter: orig}
		c.Writer = cw
		interceptor(c)
		c.Writer = orig
		if c.IsAborted() || len(cw.buf) > 0 {
			anon(c)
			return
		}
		h(c)
	}
}

func isSoftDeleted(db *gorm.DB, userID, itemID int) bool {
	var n int64
	db.Unscoped().Model(&models.ItemIcon{}).Where("id = ? AND user_id = ? AND deleted_at IS NOT NULL", itemID, userID).Count(&n)
	return n > 0
}
