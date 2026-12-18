package router

import (
	"bufio"
	"compress/gzip"
	"net"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// gzipMiddleware 对文本类响应（JS/CSS/HTML/JSON/SVG）做 gzip 压缩。
// 前端包约 1.4MB 未压缩，压缩后约 1/4，首开明显快；图片/zip 已压缩格式跳过。
//
// v3.4：SSE（text/event-stream）一律不压缩。原来 Content-Type "text/event-stream" 命中 "text/" 前缀被 gzip 包住，
// 而 gzipWriter 继承的 Flush() 只刷底层连接、不刷 gzip 缓冲区，AI 回答的每个 delta 都卡在 gzip 缓冲里，
// 直到整轮结束才一次性吐出（QA：回答整块出现、停止按钮只在“思考中”有效）。
type gzipWriter struct {
	gin.ResponseWriter
	gz          *gzip.Writer
	wroteHeader bool
	skip        bool
}

func (w *gzipWriter) WriteHeader(code int) {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	ct := w.Header().Get("Content-Type")
	if code != http.StatusOK || w.Header().Get("Content-Encoding") != "" || !compressibleType(ct) {
		w.skip = true
		w.ResponseWriter.WriteHeader(code)
		return
	}
	w.Header().Set("Content-Encoding", "gzip")
	w.Header().Del("Content-Length")
	w.Header().Add("Vary", "Accept-Encoding")
	w.gz = gzip.NewWriter(w.ResponseWriter)
	w.ResponseWriter.WriteHeader(code)
}

// WriteHeaderNow gin 在 c.Status / 空响应时会调；要先走我们的 WriteHeader 决定压不压缩
func (w *gzipWriter) WriteHeaderNow() {
	if !w.wroteHeader {
		w.WriteHeader(w.ResponseWriter.Status())
	}
	w.ResponseWriter.WriteHeaderNow()
}

func (w *gzipWriter) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if w.skip || w.gz == nil {
		return w.ResponseWriter.Write(b)
	}
	return w.gz.Write(b)
}

// WriteString 不能用嵌入的实现：那会绕过 gzip 直接写底层，压缩流里混进明文
func (w *gzipWriter) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

// Flush 先把 gzip 缓冲区刷进底层，再刷连接（流式响应不会再卡在 gzip 缓冲里）
func (w *gzipWriter) Flush() {
	if w.gz != nil {
		_ = w.gz.Flush()
	}
	w.ResponseWriter.Flush()
}

// Hijack WebSocket 等场景透传
func (w *gzipWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return w.ResponseWriter.Hijack()
}

func compressibleType(ct string) bool {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(ct)), "text/event-stream") {
		return false
	}
	for _, prefix := range []string{"text/", "application/javascript", "application/json", "image/svg+xml", "application/manifest+json"} {
		if strings.HasPrefix(ct, prefix) {
			return true
		}
	}
	return false
}

func gzipMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		// 静态资源走 http.FileServer(ServeContent)，与 gzip 包装不兼容（状态码错乱），跳过；只压 API/页面。
		// 请求 SSE 的（Accept: text/event-stream）整个跳过，流式数据原样逐条下发。
		if c.Request.Method == http.MethodHead || strings.HasPrefix(c.Request.URL.Path, "/assets/") || strings.HasPrefix(c.Request.URL.Path, "/static/") ||
			!strings.Contains(c.GetHeader("Accept-Encoding"), "gzip") || strings.Contains(c.GetHeader("Accept"), "text/event-stream") {
			c.Next()
			return
		}
		gw := &gzipWriter{ResponseWriter: c.Writer}
		c.Writer = gw
		c.Next()
		if gw.gz != nil {
			_ = gw.gz.Close()
		}
	}
}
