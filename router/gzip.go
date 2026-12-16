package router

import (
	"compress/gzip"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// gzipMiddleware 对文本类响应（JS/CSS/HTML/JSON/SVG）做 gzip 压缩。
// 前端包约 1.4MB 未压缩，压缩后约 1/4，首开明显快；图片/zip 已压缩格式跳过。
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

func (w *gzipWriter) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if w.skip || w.gz == nil {
		return w.ResponseWriter.Write(b)
	}
	return w.gz.Write(b)
}

func compressibleType(ct string) bool {
	for _, prefix := range []string{"text/", "application/javascript", "application/json", "image/svg+xml", "application/manifest+json"} {
		if strings.HasPrefix(ct, prefix) {
			return true
		}
	}
	return false
}

func gzipMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		// 静态资源走 http.FileServer(ServeContent)，与 gzip 包装不兼容（状态码错乱），跳过；只压 API/页面
		if c.Request.Method == http.MethodHead || strings.HasPrefix(c.Request.URL.Path, "/assets/") || strings.HasPrefix(c.Request.URL.Path, "/static/") || !strings.Contains(c.GetHeader("Accept-Encoding"), "gzip") {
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
