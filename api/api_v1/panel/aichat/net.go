package aichat

// 出站请求统一走这里：只允许 http(s) 公网地址，逐跳校验重定向，限时限量。
// 本地版跑在家里内网，比 CF 版更需要防 SSRF：除了网址字面量校验（同 CF 版 checkPublicUrl），
// 拨号时还会对 DNS 解析出的真实 IP 再校验一次（防 DNS rebinding / 指向内网的域名）。
// 注意：模型接口本身（面板 AI 设置里的地址，可能是局域网网关）不走这里，那是主人配置的可信地址。

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

// ErrBlockedPrivate 拨号时发现目标是内网/保留地址。
var ErrBlockedPrivate = errors.New("不允许访问内网或保留地址")

var privateV4 = func() []*net.IPNet {
	var out []*net.IPNet
	for _, c := range []string{"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16",
		"172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24", "192.168.0.0/16", "198.18.0.0/15", "198.51.100.0/24",
		"203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4"} {
		_, n, _ := net.ParseCIDR(c)
		out = append(out, n)
	}
	return out
}()

// privateV6 IPv6 里 net.IP 方法覆盖不到的保留段：ULA fc00::/7（含云厂商元数据 fd00:ec2::254）由 IsPrivate 覆盖；
// 这里补 site-local、文档段、ORCHID 等。NAT64 / 6to4 / Teredo 另按内嵌的 IPv4 判断。
var privateV6 = func() []*net.IPNet {
	var out []*net.IPNet
	for _, c := range []string{"fec0::/10", "2001:db8::/32", "2001:10::/28", "2001:20::/28", "100::/64", "::/96"} {
		_, n, _ := net.ParseCIDR(c)
		out = append(out, n)
	}
	return out
}()

var (
	nat64Net  = mustCIDR("64:ff9b::/96")
	nat64Loc  = mustCIDR("64:ff9b:1::/48")
	sixToFour = mustCIDR("2002::/16")
	teredoNet = mustCIDR("2001::/32")
	// FakeIPNet Clash / Mihomo / sing-box 等 fake-ip 模式下 DNS 返回的假地址段（RFC 2544 基准测试段，公网上不会有真站）
	FakeIPNet = mustCIDR("198.18.0.0/15")
)

func mustCIDR(c string) *net.IPNet {
	_, n, err := net.ParseCIDR(c)
	if err != nil {
		panic(err)
	}
	return n
}

// IsPrivateIP 内网、回环、链路本地、保留、组播地址（含 198.18.0.0/15 fake-ip 段，是否放行由拨号层按配置决定）。
func IsPrivateIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if v4 := ip.To4(); v4 != nil { // 含 ::ffff:a.b.c.d 映射地址
		for _, n := range privateV4 {
			if n.Contains(v4) {
				return true
			}
		}
		return false
	}
	if ip.IsLoopback() || ip.IsUnspecified() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsInterfaceLocalMulticast() {
		return true
	}
	for _, n := range privateV6 {
		if n.Contains(ip) {
			return true
		}
	}
	// 内嵌 IPv4 的过渡地址：按内嵌的 IPv4 判断（64:ff9b::7f00:1 = 127.0.0.1）
	if nat64Net.Contains(ip) || nat64Loc.Contains(ip) {
		return IsPrivateIP(net.IP(ip[12:16]))
	}
	if sixToFour.Contains(ip) {
		return IsPrivateIP(net.IP(ip[2:6]))
	}
	if teredoNet.Contains(ip) {
		// Teredo 客户端地址是取反后的 IPv4；保守起见整段拒绝
		return true
	}
	return false
}

// ---------------- fake-ip（QA r2 #2：所有外网抓取都报“不允许访问内网或保留地址”） ----------------
//
// 根因：面板机器开着 Clash/Mihomo 的 TUN + fake-ip，系统 DNS 把所有域名解析成 198.18.x.x，
// 而 198.18.0.0/15 在保留段黑名单里，拨号层一律拦掉，于是公网站也全部被拒。
//
// 决策：
//   - 网址里直接写 198.18.x.x 字面量：永远拒绝（CheckPublicURL 层）。
//   - DNS 解析结果落在 198.18.0.0/15：由 XPANEL_FAKEIP 决定
//       block = 一律拒绝；allow = 一律放行；auto（默认）= 只有确认系统 DNS 是 fake-ip 解析器时才放行。
//     auto 的判断：解析几个公网大站，结果全部落在 198.18.0.0/15 才认定是 fake-ip（真实公网 DNS 不会返回这个段）。
//   - 同一个域名解析结果里只要有一个真实内网地址（回环/私网/链路本地/元数据/ULA），整个域名拒绝。
//   - fake-ip 地址只放行到 198.18.0.0/15 本身（流量进 TUN，由代理按域名转发），不会因此放行任何别的内网段。
//   - 残余风险：fake-ip 模式下目标域名由代理去解析。若代理规则把某个解析到内网的域名走 DIRECT，代理会连内网。
//     建议代理规则对 IP-CIDR 私网段设 REJECT，或改用 HTTP(S)_PROXY 环境变量走代理。设 XPANEL_FAKEIP=block 可彻底关闭。

// FakeIPMode block | allow | auto，默认 auto（环境变量 XPANEL_FAKEIP）
// v3.4：默认改为 dns —— DNS 解析结果落在 198.18.0.0/15 就放行（流量进代理 TUN，由代理按域名转发），
// 不再依赖 auto 探测（探测域名被代理规则直连/过滤时会误判成“不是 fake-ip”，新闻全被拦：QA 新闻 6/6 为空）。
// 网址里直接写 198.18.x.x 仍一律拒绝；同一域名解析结果里混有真实内网地址仍整域拒绝。
// 可选：XPANEL_FAKEIP=auto（旧行为，探测确认才放行）/ block（一律拒绝）/ allow（同 dns）。
var FakeIPMode = func() string {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("XPANEL_FAKEIP"))) {
	case "allow", "1", "true", "on":
		return "allow"
	case "block", "0", "false", "off":
		return "block"
	case "auto", "probe":
		return "auto"
	}
	return "dns"
}()

// LookupIP 拨号前的 DNS 解析（测试里可替换）
var LookupIP = func(ctx context.Context, host string) ([]net.IP, error) {
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	out := make([]net.IP, len(addrs))
	for i, a := range addrs {
		out[i] = a.IP
	}
	return out, nil
}

var fakeIPProbe = struct {
	sync.Mutex
	at     time.Time
	active bool
}{}

// fakeIPProbeHosts auto 模式下用来判断“系统 DNS 是不是 fake-ip”的公网域名
var fakeIPProbeHosts = []string{"example.com", "www.cloudflare.com"}

// fakeIPAllowed 当前是否放行 DNS 解析出来的 198.18.0.0/15
func fakeIPAllowed(ctx context.Context) bool {
	switch FakeIPMode {
	case "allow", "dns":
		return true
	case "block":
		return false
	}
	fakeIPProbe.Lock()
	defer fakeIPProbe.Unlock()
	if !fakeIPProbe.at.IsZero() && time.Since(fakeIPProbe.at) < 10*time.Minute {
		return fakeIPProbe.active
	}
	pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	active, seen := true, 0
	for _, h := range fakeIPProbeHosts {
		ips, err := LookupIP(pctx, h)
		if err != nil || len(ips) == 0 {
			continue
		}
		for _, ip := range ips {
			seen++
			if v4 := ip.To4(); v4 == nil || !FakeIPNet.Contains(v4) {
				active = false
			}
		}
	}
	if seen == 0 {
		active = false
	}
	fakeIPProbe.at, fakeIPProbe.active = time.Now(), active
	return active
}

// resetFakeIPProbe 测试用
func resetFakeIPProbe() {
	fakeIPProbe.Lock()
	fakeIPProbe.at = time.Time{}
	fakeIPProbe.Unlock()
}

func isFakeIP(ip net.IP) bool {
	v4 := ip.To4()
	return v4 != nil && FakeIPNet.Contains(v4)
}

// CheckDialIP 拨号层校验一个已解析的地址。fakeOK = 允许 198.18.0.0/15（fake-ip 模式）。
func CheckDialIP(ip net.IP, fakeOK bool) error {
	if ip == nil {
		return ErrBlockedPrivate
	}
	if isFakeIP(ip) {
		if fakeOK {
			return nil
		}
		return ErrBlockedPrivate
	}
	if IsPrivateIP(ip) {
		return ErrBlockedPrivate
	}
	return nil
}

// ResolveForDial 解析主机并逐个校验，返回可以直接拨号的地址（防 DNS rebinding：校验过的 IP 就是要连的 IP）。
// 只要有一个结果是真实内网地址，整个域名拒绝。
func ResolveForDial(ctx context.Context, host string) ([]net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		// 字面量 IP：不走 fake-ip 放行（字面量 198.18.x.x 在网址层已拒）
		if err := CheckDialIP(ip, false); err != nil {
			return nil, err
		}
		return []net.IP{ip}, nil
	}
	ips, err := LookupIP(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("解析不到 %s", host)
	}
	fakeOK := false
	for _, ip := range ips {
		if isFakeIP(ip) {
			fakeOK = fakeIPAllowed(ctx)
			break
		}
	}
	for _, ip := range ips {
		if err := CheckDialIP(ip, fakeOK); err != nil {
			return nil, err
		}
	}
	return ips, nil
}

var reV4 = regexp.MustCompile(`^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$`)
var reNumericHost = regexp.MustCompile(`^(0x[0-9a-f]+|\d+)(\.(0x[0-9a-f]+|\d+)){0,3}$`)

// CheckPublicURL 对应 CF 版 checkPublicUrl：只放行 http(s) 公网网址。返回规范化后的 URL（空路径补 /，主机名小写）。
func CheckPublicURL(raw string) (*url.URL, error) {
	s := strings.TrimSpace(raw)
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.Scheme == "" {
		return nil, errors.New("不是合法网址")
	}
	u.Scheme = strings.ToLower(u.Scheme)
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("只支持 http/https 网址")
	}
	if u.User != nil {
		return nil, errors.New("网址里不能带账号密码")
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return nil, errors.New("不是合法网址")
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") ||
		strings.HasSuffix(host, ".internal") || (!strings.Contains(host, ".") && !strings.Contains(host, ":")) {
		return nil, errors.New("不允许访问本机或内网地址")
	}
	if ip := net.ParseIP(host); ip != nil {
		if IsPrivateIP(ip) || (ip.To4() == nil && (strings.HasPrefix(host, "::ffff:"))) {
			return nil, errors.New("不允许访问内网或保留地址")
		}
	} else if !reV4.MatchString(host) && reNumericHost.MatchString(host) {
		// 0x7f.1、2130706433 这类数字写法：浏览器会当成 IP，这里直接拒绝
		return nil, errors.New("不允许访问内网或保留地址")
	}
	// 主机名小写，空路径补 /（与浏览器 URL 规范化一致，查重 / 展示都用这个）
	if port := u.Port(); port != "" {
		u.Host = hostForURL(host) + ":" + port
	} else {
		u.Host = hostForURL(host)
	}
	if u.Path == "" && u.RawPath == "" {
		u.Path = "/"
	}
	return u, nil
}

func hostForURL(h string) string {
	if strings.Contains(h, ":") {
		return "[" + h + "]"
	}
	return h
}

// ---------------------------------------------------------------------------

type SafeFetchOptions struct {
	Method       string // GET | HEAD
	Headers      map[string]string
	Timeout      time.Duration
	MaxBytes     int64
	MaxRedirects int
	// Transport 非空时用它（新闻代理）；视为“走代理”，目标域名先用本机 DNS 查一次，解析到真实内网就拒绝
	Transport http.RoundTripper
}

type SafeResponse struct {
	Status      int
	URL         string
	ContentType string
	Text        string
}

const userAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131 Safari/537.36 XPanelBot"

// OutboundTransport 工具出站请求用的 Transport。默认带“拨号时校验真实 IP”的防护；测试里可以整个替换。
var OutboundTransport http.RoundTripper = newGuardedTransport()

func newGuardedTransport() *http.Transport {
	// Control 是最后一道闸：真正连出去的 IP 再查一次（fake-ip 段只在 ResolveForDial 已放行时才会走到这里）
	dialer := &net.Dialer{
		Timeout: 8 * time.Second,
		Control: func(network, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return ErrBlockedPrivate
			}
			ip := net.ParseIP(host)
			if isFakeIP(ip) && FakeIPMode != "block" {
				return nil
			}
			return CheckDialIP(ip, false)
		},
	}
	plain := &net.Dialer{Timeout: 8 * time.Second}
	t := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		MaxIdleConns:          20,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   8 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
	}
	t.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		// 主人在环境变量里配的代理（HTTP(S)_PROXY）是可信地址，可能在内网，放行；目标站已在字面量层校验过
		if isProxyAddr(addr) {
			return plain.DialContext(ctx, network, addr)
		}
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, ErrBlockedPrivate
		}
		ips, err := ResolveForDial(ctx, host)
		if err != nil {
			return nil, err
		}
		var lastErr error
		for _, ip := range ips {
			c, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if err == nil {
				return c, nil
			}
			lastErr = err
			if ctx.Err() != nil {
				break
			}
		}
		return nil, lastErr
	}
	return t
}

// viaProxy 这个请求会不会走环境变量里的代理（只认默认的受保护 Transport；测试替换的 Transport 不算）
func viaProxy(req *http.Request) bool {
	t, ok := OutboundTransport.(*http.Transport)
	if !ok || t.Proxy == nil {
		return false
	}
	p, err := t.Proxy(req)
	return err == nil && p != nil
}

func isProxyAddr(addr string) bool {
	for _, scheme := range []string{"http", "https"} {
		req := &http.Request{URL: &url.URL{Scheme: scheme, Host: "example.com"}}
		p, err := http.ProxyFromEnvironment(req)
		if err != nil || p == nil {
			continue
		}
		port := p.Port()
		if port == "" {
			if p.Scheme == "https" {
				port = "443"
			} else {
				port = "80"
			}
		}
		if net.JoinHostPort(p.Hostname(), port) == addr {
			return true
		}
	}
	return false
}

// SafeFetch 对应 CF 版 safeFetch：逐跳校验重定向、限时、限量读取。
func SafeFetch(ctx context.Context, raw string, opts SafeFetchOptions) (*SafeResponse, error) {
	if opts.Method == "" {
		opts.Method = "GET"
	}
	if opts.Timeout == 0 {
		opts.Timeout = 8 * time.Second
	}
	if opts.MaxBytes == 0 {
		opts.MaxBytes = 256 * 1024
	}
	if opts.MaxRedirects == 0 {
		opts.MaxRedirects = 3
	}
	u, err := CheckPublicURL(raw)
	if err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()
	transport := OutboundTransport
	if opts.Transport != nil {
		transport = opts.Transport
	}
	client := &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	for hop := 0; ; hop++ {
		req, err := http.NewRequestWithContext(ctx, opts.Method, u.String(), nil)
		if err != nil {
			return nil, errors.New("不是合法网址")
		}
		// 走 HTTP(S)_PROXY 时目标域名由代理去解析，拨号层看不到真实 IP：先用本机 DNS 查一次，
		// 解析到内网（rebinding / 指向内网的域名）就拒绝。本机解析失败不拦（有的环境只能靠代理解析）。
		if opts.Transport != nil || viaProxy(req) {
			if _, err := ResolveForDial(ctx, u.Hostname()); errors.Is(err, ErrBlockedPrivate) {
				return nil, ErrBlockedPrivate
			}
		}
		req.Header.Set("User-Agent", userAgent)
		req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
		for k, v := range opts.Headers {
			req.Header.Set(k, v)
		}
		resp, err := client.Do(req)
		if err != nil {
			if errors.Is(err, ErrBlockedPrivate) || strings.Contains(err.Error(), ErrBlockedPrivate.Error()) {
				return nil, ErrBlockedPrivate
			}
			if ctx.Err() != nil {
				return nil, errors.New("请求超时")
			}
			return nil, fmt.Errorf("请求失败：%s", shortErr(err))
		}
		if resp.StatusCode >= 300 && resp.StatusCode < 400 && resp.Header.Get("Location") != "" {
			loc := resp.Header.Get("Location")
			resp.Body.Close()
			if hop >= opts.MaxRedirects {
				return nil, errors.New("重定向次数过多")
			}
			next, err := u.Parse(loc)
			if err != nil {
				return nil, errors.New("重定向地址不合法")
			}
			if u, err = CheckPublicURL(next.String()); err != nil {
				return nil, err
			}
			continue
		}
		text := ""
		if opts.Method == "GET" {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, opts.MaxBytes))
			text = strings.ToValidUTF8(string(b), "")
			// 截断可能切在多字节字符中间
			for len(text) > 0 && !utf8.ValidString(text[len(text)-1:]) {
				text = text[:len(text)-1]
			}
		}
		resp.Body.Close()
		return &SafeResponse{Status: resp.StatusCode, URL: u.String(), ContentType: resp.Header.Get("Content-Type"), Text: text}, nil
	}
}

func shortErr(err error) string {
	s := err.Error()
	if len(s) > 120 {
		s = s[:120]
	}
	return s
}

// ---------------------------------------------------------------------------

var (
	reCDATA    = regexp.MustCompile(`(?s)<!\[CDATA\[(.*?)\]\]>`)
	reScripts  = regexp.MustCompile(`(?is)<(script|style|noscript|svg|template)\b.*?</(script|style|noscript|svg|template)>`)
	reComments = regexp.MustCompile(`(?s)<!--.*?-->`)
	reTags     = regexp.MustCompile(`<[^>]+>`)
	reSpaces   = regexp.MustCompile(`[\s\x{00a0}\x{3000}]+`)
	reTitle    = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	reMetaDesc = []*regexp.Regexp{
		regexp.MustCompile(`(?i)<meta[^>]+name=["']description["'][^>]*content=["']([^"']*)["']`),
		regexp.MustCompile(`(?i)<meta[^>]+content=["']([^"']*)["'][^>]*name=["']description["']`),
		regexp.MustCompile(`(?i)<meta[^>]+property=["']og:description["'][^>]*content=["']([^"']*)["']`),
	}
)

func DecodeEntities(s string) string {
	s = reCDATA.ReplaceAllString(s, "$1")
	s = strings.ReplaceAll(s, "&nbsp;", " ")
	return html.UnescapeString(s)
}

func HTMLToText(h string) string {
	h = reScripts.ReplaceAllString(h, " ")
	h = reComments.ReplaceAllString(h, " ")
	h = reTags.ReplaceAllString(h, " ")
	return strings.TrimSpace(reSpaces.ReplaceAllString(DecodeEntities(h), " "))
}

type PageMetaT struct {
	Title       string `json:"title"`
	Description string `json:"description"`
}

func PageMeta(h string) PageMetaT {
	title := ""
	if m := reTitle.FindStringSubmatch(h); m != nil {
		title = strings.TrimSpace(reSpaces.ReplaceAllString(DecodeEntities(m[1]), " "))
	}
	desc := ""
	for _, re := range reMetaDesc {
		if m := re.FindStringSubmatch(h); m != nil {
			desc = m[1]
			break
		}
	}
	return PageMetaT{Title: runeSlice(title, 120), Description: runeSlice(strings.TrimSpace(DecodeEntities(desc)), 200)}
}
