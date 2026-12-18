package aichat

// v3.4.1 死链误报修复的回归测试：全部用 httptest 服务器 + 可替换的 DNS，不连外网。

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"sun-panel/models"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

type linkEnv struct {
	mu       sync.Mutex
	plain    *httptest.Server
	tls      *httptest.Server
	handlers map[string]http.HandlerFunc // host -> handler
	dns      map[string]func(n int) ([]net.IP, error)
	dnsCalls map[string]int
	reqs     map[string]int
	lastUA   string
	lastAL   string
	methods  []string
}

func newLinkEnv(t *testing.T) *linkEnv {
	t.Helper()
	e := &linkEnv{handlers: map[string]http.HandlerFunc{}, dns: map[string]func(int) ([]net.IP, error){}, dnsCalls: map[string]int{}, reqs: map[string]int{}}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if hh, _, err := net.SplitHostPort(host); err == nil {
			host = hh
		}
		e.mu.Lock()
		e.reqs[host]++
		e.lastUA, e.lastAL = r.Header.Get("User-Agent"), r.Header.Get("Accept-Language")
		e.methods = append(e.methods, r.Method)
		fn := e.handlers[host]
		e.mu.Unlock()
		if fn == nil {
			w.WriteHeader(200)
			fmt.Fprint(w, "<html>ok</html>")
			return
		}
		fn(w, r)
	})
	e.plain = httptest.NewServer(h)
	e.tls = httptest.NewTLSServer(h)
	t.Cleanup(func() { e.plain.Close(); e.tls.Close() })

	oldL, oldM, oldAlt, oldT, oldD := LookupIP, FakeIPMode, AltLookupIP, OutboundTransport, LinkRetryDelay
	t.Cleanup(func() {
		LookupIP, FakeIPMode, AltLookupIP, OutboundTransport, LinkRetryDelay = oldL, oldM, oldAlt, oldT, oldD
		resetFakeIPProbe()
	})
	FakeIPMode = "dns"
	LinkRetryDelay = 0
	LookupIP = func(_ context.Context, host string) ([]net.IP, error) {
		e.mu.Lock()
		e.dnsCalls[host]++
		n := e.dnsCalls[host]
		fn := e.dns[host]
		e.mu.Unlock()
		if fn != nil {
			return fn(n)
		}
		return []net.IP{net.ParseIP("93.184.216.34")}, nil
	}
	AltLookupIP = func(context.Context, string) ([]net.IP, error) {
		return nil, &net.DNSError{Err: "no such host", Name: "x", IsNotFound: true}
	}
	// 测试用 Transport：照常走 ResolveForDial（DNS 钩子 + fake-ip 规则 + 内网拦截），只是最后连到本机测试服务器
	tr := &http.Transport{Proxy: nil}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, ErrBlockedPrivate
		}
		if _, err := ResolveForDial(ctx, host); err != nil {
			return nil, err
		}
		target := e.plain.Listener.Addr().String()
		if port == "443" {
			target = e.tls.Listener.Addr().String()
		}
		var d net.Dialer
		return d.DialContext(ctx, network, target)
	}
	OutboundTransport = tr
	return e
}

func (e *linkEnv) handle(host string, fn http.HandlerFunc) {
	e.mu.Lock()
	e.handlers[host] = fn
	e.mu.Unlock()
}

func (e *linkEnv) count(host string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.reqs[host]
}

func status(code int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(code)
		fmt.Fprint(w, body)
	}
}

func linkDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := models.MigrateAIV3(db); err != nil {
		t.Fatal(err)
	}
	return db
}

// 大站返回 404（微博 / 抖音 / 小红书的真实情况）→ 可能拦截探测，不是死链
func TestV341MajorSite404NotDead(t *testing.T) {
	e := newLinkEnv(t)
	for _, h := range []string{"weibo.com", "www.douyin.com", "www.xiaohongshu.com"} {
		e.handle(h, status(404, "not found"))
		r := ProbeLink(context.Background(), "http://"+h+"/", LinkProbeOptions{})
		if r.Class != LinkBlocked || r.Status != 404 {
			t.Errorf("%s: want blocked/404, got %+v", h, r)
		}
	}
	// 请求像浏览器：GET + Chrome UA（不带 XPanelBot）+ Accept-Language
	for _, m := range e.methods {
		if m != "GET" {
			t.Errorf("probe must use GET, got %s", m)
		}
	}
	if !strings.Contains(e.lastUA, "Chrome/") || strings.Contains(e.lastUA, "XPanelBot") || !strings.HasPrefix(e.lastAL, "zh-CN") {
		t.Errorf("browser headers: UA=%q AL=%q", e.lastUA, e.lastAL)
	}
	if !IsMajorDomain("m.weibo.cn") || !IsMajorDomain("WWW.BILIBILI.COM") || IsMajorDomain("notweibo.com") {
		t.Errorf("major domain matching")
	}
}

// 403 风控页 → 可能拦截探测
func TestV341BotWall403(t *testing.T) {
	e := newLinkEnv(t)
	e.handle("small-site.example.org", status(403, "<html>Access Denied - captcha</html>"))
	r := ProbeLink(context.Background(), "http://small-site.example.org/", LinkProbeOptions{})
	if r.Class != LinkBlocked {
		t.Fatalf("want blocked, got %+v", r)
	}
	// 小站 404 但返回的是验证页 → 也算拦截
	e.handle("waf.example.org", status(404, "<title>安全验证</title> 请完成滑块验证"))
	if r := ProbeLink(context.Background(), "http://waf.example.org/", LinkProbeOptions{}); r.Class != LinkBlocked {
		t.Errorf("bot page 404 → blocked, got %+v", r)
	}
}

// 重定向到登录页 → 不是死链；Cookie 罐在跳转间保持
func TestV341RedirectToLogin(t *testing.T) {
	e := newLinkEnv(t)
	sawCookie := false
	e.handle("app.example.org", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: "1", Path: "/"})
			http.Redirect(w, r, "/step2", http.StatusFound)
		case "/step2":
			if c, err := r.Cookie("sid"); err == nil && c.Value == "1" {
				sawCookie = true
			}
			http.Redirect(w, r, "http://passport.example.org/login?next=%2F", http.StatusFound)
		}
	})
	e.handle("passport.example.org", status(404, "nope"))
	r := ProbeLink(context.Background(), "http://app.example.org/", LinkProbeOptions{})
	if r.Class != LinkBlocked || !strings.Contains(r.Reason, "登录") {
		t.Fatalf("redirect to login must be blocked (not dead): %+v", r)
	}
	if !sawCookie {
		t.Errorf("cookie jar must carry cookies across redirects")
	}
	// 普通重定向到正常页 → ok，最多跟 10 跳
	n := 0
	e.handle("hops.example.org", func(w http.ResponseWriter, r *http.Request) {
		if n < 8 {
			n++
			http.Redirect(w, r, fmt.Sprintf("/p%d", n), http.StatusFound)
			return
		}
		w.WriteHeader(200)
	})
	if r := ProbeLink(context.Background(), "http://hops.example.org/", LinkProbeOptions{}); r.Class != LinkOK {
		t.Errorf("8 redirects must be followed: %+v", r)
	}
}

// 小站真 404：一轮里 GET 两次都是 404 → fail；连续两轮 → 死链（落库 + 待整理 dead + 报告里在死链）
func TestV341Real404TwiceIsDead(t *testing.T) {
	e := newLinkEnv(t)
	e.handle("gone.example.org", status(404, "Not Found"))
	r := ProbeLink(context.Background(), "http://gone.example.org/old", LinkProbeOptions{})
	if r.Class != LinkFail || e.count("gone.example.org") != 2 {
		t.Fatalf("want fail after two GETs, got %+v (requests=%d)", r, e.count("gone.example.org"))
	}
	db := linkDB(t)
	it := Item{ID: 5, Title: "Gone", URL: "http://gone.example.org/old"}
	rec := ProbeAndRecordVia(context.Background(), db, 1, []Item{it}, nil, "")
	if rec[0].Fails != 1 {
		t.Fatalf("first round: %+v", rec)
	}
	rec = ProbeAndRecordVia(context.Background(), db, 1, []Item{it}, nil, "")
	if rec[0].Fails != 2 || rec[0].Class != LinkFail {
		t.Fatalf("second round: %+v", rec)
	}
	var f models.HkFinding
	db.Where("user_id = 1 AND kind = 'dead' AND item_id = 5").Find(&f)
	if f.ID == 0 || f.Status != "open" {
		t.Errorf("dead finding expected")
	}
	h := HealthOf(db, 1, []int{5})[5]
	if cl, _, legacy := HealthClass(h, it.URL); cl != LinkFail || legacy {
		t.Errorf("stored class: %s legacy=%v (%q)", cl, legacy, h.Error)
	}
	// 一次 404、一次正常 → 不是 fail
	k := 0
	e.handle("flaky.example.org", func(w http.ResponseWriter, _ *http.Request) {
		k++
		if k == 1 {
			w.WriteHeader(404)
			return
		}
		w.WriteHeader(200)
	})
	if r := ProbeLink(context.Background(), "http://flaky.example.org/", LinkProbeOptions{}); r.Class != LinkOK {
		t.Errorf("404 then 200 → ok, got %+v", r)
	}
	// 小站 5xx → 疑似（临时），永远不会累计成死链
	e.handle("down.example.org", status(502, "bad gateway"))
	rec = ProbeAndRecordVia(context.Background(), db, 1, []Item{{ID: 6, URL: "http://down.example.org/"}}, nil, "")
	rec = ProbeAndRecordVia(context.Background(), db, 1, []Item{{ID: 6, URL: "http://down.example.org/"}}, nil, "")
	if rec[0].Class != LinkError || rec[0].Fails != 0 {
		t.Errorf("5xx must stay suspect: %+v", rec)
	}
}

// 证书错误：两次都失败 → 证书警告（不是死链），并说明是不是代理造成的
func TestV341TLSBadCertIsCertWarning(t *testing.T) {
	e := newLinkEnv(t)
	r := ProbeLink(context.Background(), "https://ip-score.com/", LinkProbeOptions{})
	if r.Class != LinkCert {
		t.Fatalf("want cert warning, got %+v", r)
	}
	if e.count("ip-score.com") != 0 {
		t.Errorf("handshake must fail before any request reaches the handler")
	}
	// 同样的错误，但本机 DNS 是 fake-ip（流量进 Clash TUN）→ 原因里点明代理
	e.dns["ip-score.com"] = func(int) ([]net.IP, error) { return []net.IP{net.ParseIP("198.18.3.4")}, nil }
	r = ProbeLink(context.Background(), "https://ip-score.com/", LinkProbeOptions{})
	if r.Class != LinkCert || !strings.Contains(r.Reason, "fake-ip") {
		t.Errorf("fake-ip cert failure should mention the proxy: %+v", r)
	}
	if !reMITM.MatchString("Clash Root CA") || reMITM.MatchString("R11 / Let's Encrypt") {
		t.Errorf("MITM issuer detection")
	}
}

// DNS 第一次失败、第二次正常 → ok
func TestV341DNSFailOnceThenOK(t *testing.T) {
	e := newLinkEnv(t)
	e.dns["ipw.cn"] = func(n int) ([]net.IP, error) {
		if n == 1 {
			return nil, &net.DNSError{Err: "no such host", Name: "ipw.cn", IsNotFound: true}
		}
		return []net.IP{net.ParseIP("1.2.3.4")}, nil
	}
	r := ProbeLink(context.Background(), "http://ipw.cn/", LinkProbeOptions{})
	if r.Class != LinkOK || !strings.Contains(r.Reason, "重试正常") {
		t.Fatalf("want ok after retry, got %+v", r)
	}
}

// 两次 NXDOMAIN：系统解析器也解析不了 → fail；系统解析器能解析 → 疑似（不是死链）；配了代理且代理能通 → ok
func TestV341DNSNXDomain(t *testing.T) {
	e := newLinkEnv(t)
	nx := func(int) ([]net.IP, error) {
		return nil, &net.DNSError{Err: "no such host", Name: "nx", IsNotFound: true}
	}
	e.dns["no-such-domain.example.org"] = nx
	if r := ProbeLink(context.Background(), "http://no-such-domain.example.org/", LinkProbeOptions{}); r.Class != LinkFail {
		t.Errorf("NXDOMAIN twice → fail, got %+v", r)
	}
	AltLookupIP = func(context.Context, string) ([]net.IP, error) { return []net.IP{net.ParseIP("1.2.3.4")}, nil }
	if r := ProbeLink(context.Background(), "http://no-such-domain.example.org/", LinkProbeOptions{}); r.Class != LinkError {
		t.Errorf("system resolver resolves → suspect only, got %+v", r)
	}
	// DNS 临时故障（SERVFAIL / 超时）→ 疑似
	e.dns["tmp.example.org"] = func(int) ([]net.IP, error) {
		return nil, &net.DNSError{Err: "server misbehaving", Name: "tmp", IsTemporary: true}
	}
	if r := ProbeLink(context.Background(), "http://tmp.example.org/", LinkProbeOptions{}); r.Class != LinkError {
		t.Errorf("temporary DNS failure → suspect, got %+v", r)
	}
	// 经代理：代理替我们解析，能通就算正常
	AltLookupIP = func(context.Context, string) ([]net.IP, error) { return nil, &net.DNSError{IsNotFound: true} }
	e.dns["ipw.cn"] = nx
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host != "ipw.cn" {
			w.WriteHeader(502)
			return
		}
		w.WriteHeader(200)
	}))
	defer proxy.Close()
	r := ProbeLink(context.Background(), "http://ipw.cn/", LinkProbeOptions{Proxy: proxy.URL})
	if r.Class != LinkOK || !r.ViaProxy || !strings.Contains(r.Reason, "经代理") {
		t.Errorf("proxy fallback: %+v", r)
	}
}

// Fake-IP：解析到 198.18.0.0/15 按 v3.4 XPANEL_FAKEIP 策略放行；block 时不探测（不算死链）
func TestV341FakeIPAllowed(t *testing.T) {
	e := newLinkEnv(t)
	e.dns["www.example-fake.org"] = func(int) ([]net.IP, error) { return []net.IP{net.ParseIP("198.18.0.42")}, nil }
	if r := ProbeLink(context.Background(), "http://www.example-fake.org/", LinkProbeOptions{}); r.Class != LinkOK {
		t.Fatalf("fake-ip resolution must be dialable in dns mode: %+v", r)
	}
	FakeIPMode = "block"
	OutboundTransport.(*http.Transport).CloseIdleConnections() // 上一次的长连接不能复用，才能看到拨号层的决定
	if r := ProbeLink(context.Background(), "http://www.example-fake.org/", LinkProbeOptions{}); r.Class != LinkSkip {
		t.Errorf("block mode → skip (not dead): %+v", r)
	}
	FakeIPMode = "dns"
	// 真实内网地址仍然拒绝
	e.dns["evil.example.org"] = func(int) ([]net.IP, error) { return []net.IP{net.ParseIP("10.0.0.1")}, nil }
	if r := ProbeLink(context.Background(), "http://evil.example.org/", LinkProbeOptions{}); r.Class != LinkSkip || e.count("evil.example.org") != 0 {
		t.Errorf("private resolution must be blocked: %+v", r)
	}
	// 重定向到内网也拒绝
	e.handle("redir.example.org", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1/admin", http.StatusFound)
	})
	if r := ProbeLink(context.Background(), "http://redir.example.org/", LinkProbeOptions{}); r.Class != LinkSkip {
		t.Errorf("redirect to loopback must be blocked: %+v", r)
	}
}

// 主人现场的 5 个旧“死链”（v3.4 留下的记录）按新规则解读：一个都不是死链
func TestV341LegacyRecordsNeverDead(t *testing.T) {
	cases := []struct {
		url  string
		h    models.ItemHealth
		want string
	}{
		{"https://weibo.com/", models.ItemHealth{Status: 404, FailCount: 2, Error: ""}, LinkBlocked},
		{"https://www.douyin.com/", models.ItemHealth{Status: 404, FailCount: 2}, LinkBlocked},
		{"https://www.xiaohongshu.com/", models.ItemHealth{Status: 404, FailCount: 2}, LinkBlocked},
		{"https://ip-score.com/", models.ItemHealth{Status: 0, FailCount: 2, Error: "请求失败：tls: failed to verify certificate: x509: certificate signed by unknown authority"}, LinkCert},
		{"https://ipw.cn/", models.ItemHealth{Status: 0, FailCount: 2, Error: "请求失败：dial tcp: lookup ipw.cn: no such host"}, LinkError},
		{"https://gone.example.org/", models.ItemHealth{Status: 404, FailCount: 2}, LinkError},
	}
	for _, c := range cases {
		cl, _, legacy := HealthClass(c.h, c.url)
		if cl != c.want || !legacy {
			t.Errorf("%s: want %s, got %s (legacy=%v)", c.url, c.want, cl, legacy)
		}
	}
}

// 报告：四类分开列，死链只放严格的；附分类说明
func TestV341ReportCategories(t *testing.T) {
	r := &LinkReport{Total: 116, Checked: 116,
		Dead:         []LinkEntry{{ID: 1, Title: "Gone", URL: "https://gone.example.org/", Reason: "两次 GET 都是 404 页面不存在"}},
		Suspect:      []LinkEntry{{ID: 2, Title: "IPW.cn", URL: "https://ipw.cn/", Reason: "DNS 暂时解析不了"}},
		Blocked:      []LinkEntry{{ID: 3, Title: "微博", URL: "https://weibo.com/", Reason: "大站返回 404（风控/地区限制，浏览器可打开）"}},
		CertWarn:     []LinkEntry{{ID: 4, Title: "IP-Score", URL: "https://ip-score.com/", Reason: "证书校验失败"}},
		IgnoredCount: 1,
	}
	BuildLinkReport(r, LinkListCap)
	for _, want := range []string{"死链 1 个", "疑似 1 个", "可能拦截探测 1 个", "证书警告 1 个", "忽略检测 1 个", "可能拦截探测（浏览器可打开）1 个，不算死链", "分类说明", "微博", "IP-Score"} {
		if !strings.Contains(r.Text, want) {
			t.Errorf("report missing %q:\n%s", want, r.Text)
		}
	}
	dead := r.Text[strings.Index(r.Text, "死链 1 个（"):strings.Index(r.Text, "疑似 1 个（")]
	if strings.Contains(dead, "微博") || strings.Contains(dead, "IP-Score") {
		t.Errorf("blocked / cert sites must not be listed as dead: %s", dead)
	}
	if m := r.MissingNames(r.Text, LinkListCap); len(m) != 0 {
		t.Errorf("missing %v", m)
	}
}

// 忽略检测：标记后不再探测、不再报；取消后恢复
func TestV341IgnoreList(t *testing.T) {
	e := newLinkEnv(t)
	e.handle("gone.example.org", status(404, ""))
	db := linkDB(t)
	it := Item{ID: 9, Title: "Gone", URL: "http://gone.example.org/"}
	ProbeAndRecordVia(context.Background(), db, 1, []Item{it}, nil, "")
	ProbeAndRecordVia(context.Background(), db, 1, []Item{it}, nil, "")
	SetLinkIgnored(db, 1, 9, true)
	var n int64
	db.Model(&models.HkFinding{}).Where("kind = 'dead' AND status = 'open'").Count(&n)
	if n != 0 {
		t.Errorf("ignoring must close the dead finding")
	}
	before := e.count("gone.example.org")
	if res := ProbeAndRecordVia(context.Background(), db, 1, []Item{it}, nil, ""); len(res) != 0 || e.count("gone.example.org") != before {
		t.Errorf("ignored site must not be probed")
	}
	if !IgnoredLinkIDs(db, 1)[9] {
		t.Errorf("ignore set")
	}
	SetLinkIgnored(db, 1, 9, false)
	if IgnoredLinkIDs(db, 1)[9] {
		t.Errorf("unignore")
	}
}

// 环境变量 XPANEL_LINK_PROXY
func TestV341LinkProxyEnv(t *testing.T) {
	t.Setenv("XPANEL_NEWS_PROXY", "socks5://10.0.0.2:7891")
	t.Setenv("XPANEL_LINK_PROXY", "")
	if LinkProxy("") != "socks5://10.0.0.2:7891" || LinkProxy("http://10.0.0.3:7890") != "http://10.0.0.3:7890" {
		t.Errorf("news proxy fallback")
	}
	t.Setenv("XPANEL_LINK_PROXY", "off")
	if LinkProxy("http://10.0.0.3:7890") != "" {
		t.Errorf("off disables")
	}
	t.Setenv("XPANEL_LINK_PROXY", "http://10.0.0.4:7890")
	if LinkProxy("http://10.0.0.3:7890") != "http://10.0.0.4:7890" {
		t.Errorf("link proxy override")
	}
	_ = url.URL{}
}
