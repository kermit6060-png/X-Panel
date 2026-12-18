package router

import (
	"bufio"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// SSE 经过 gzip 中间件：每个事件必须在下一个事件写出之前就能读到（不能整轮结束才一次性到达）
func TestGzipSkipsEventStreamAndFlushesEachEvent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(gzipMiddleware())
	release := make(chan struct{})
	r.GET("/sse", func(c *gin.Context) {
		c.Writer.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		c.Writer.WriteHeader(200)
		_, _ = c.Writer.Write([]byte("event: delta\ndata: {\"text\":\"a\"}\n\n"))
		c.Writer.Flush()
		<-release // 第二个事件要等客户端读到第一个之后才写
		_, _ = c.Writer.Write([]byte("event: done\ndata: {}\n\n"))
		c.Writer.Flush()
	})
	srv := httptest.NewServer(r)
	defer srv.Close()
	req, _ := http.NewRequest("GET", srv.URL+"/sse", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	req.Header.Set("Accept", "text/event-stream")
	tr := &http.Transport{DisableCompression: true}
	resp, err := (&http.Client{Transport: tr, Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ce := resp.Header.Get("Content-Encoding"); ce != "" {
		t.Fatalf("SSE 不应压缩，Content-Encoding=%q", ce)
	}
	rd := bufio.NewReader(resp.Body)
	got := make(chan string, 1)
	go func() {
		line, _ := rd.ReadString('\n')
		got <- line
	}()
	select {
	case line := <-got:
		if !strings.Contains(line, "event: delta") {
			t.Fatalf("第一行 = %q", line)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("第一个事件没有及时到达（被缓冲）")
	}
	close(release)
	rest, _ := io.ReadAll(rd)
	if !strings.Contains(string(rest), "event: done") {
		t.Fatalf("后续事件缺失：%q", rest)
	}
}

// 即使 Accept 没写 event-stream（老前端），响应头是 SSE 也不压缩
func TestGzipSkipsEventStreamByContentType(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(gzipMiddleware())
	r.GET("/sse", func(c *gin.Context) {
		c.Writer.Header().Set("Content-Type", "text/event-stream")
		c.Writer.WriteHeader(200)
		_, _ = c.Writer.WriteString("data: x\n\n")
		c.Writer.Flush()
	})
	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/sse", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	r.ServeHTTP(w, req)
	if w.Header().Get("Content-Encoding") != "" || w.Body.String() != "data: x\n\n" {
		t.Fatalf("SSE 被压缩了：enc=%q body=%q", w.Header().Get("Content-Encoding"), w.Body.String())
	}
}

// JSON 仍然压缩；Flush 刷 gzip 缓冲；WriteString 不绕过 gzip
func TestGzipJSONStillCompressedAndFlushWorks(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(gzipMiddleware())
	r.GET("/j", func(c *gin.Context) {
		c.Writer.Header().Set("Content-Type", "application/json")
		c.Writer.WriteHeader(200)
		_, _ = c.Writer.WriteString(`{"a":`)
		c.Writer.Flush()
		_, _ = c.Writer.Write([]byte(`1}`))
	})
	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/j", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	r.ServeHTTP(w, req)
	if w.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("JSON 应该压缩")
	}
	zr, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(zr)
	if string(b) != `{"a":1}` {
		t.Fatalf("解压后 = %q（WriteString 绕过了 gzip？）", b)
	}
}
