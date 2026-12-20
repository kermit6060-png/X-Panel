package aichat

// v3.4.1 死链检测误报修复：像浏览器一样去请求，再把结果分成几类，只有“确实打不开”才进死链。
//
// 现象（主人实测）：116 个站报 5 个死链——微博 / 抖音 / 小红书 404、IP-Score 证书错误、IPW.cn 域名解析失败，
// 外加 12 个疑似；这些站浏览器里都能正常打开。原因：
//   - 旧探测用 HEAD + 带 “XPanelBot” 的 UA，不带 Cookie、最多跟 3 跳：大站风控直接回 404/412/403；
//   - 证书错误、解析失败只试一次就记失败，没区分“代理（Clash fake-ip / MITM）造成的”；
//   - 404 / 解析失败 和 “真的不存在” 用的是同一个口径。
//
// 现在：
//   - 每次检测都是 GET，Chrome UA + Accept / Accept-Language 等浏览器头，跟随重定向（最多 10 跳，每次检测一个 Cookie 罐），只读 16KB；
//   - 结果分类（class）：
//       ok       正常
//       blocked  可能拦截探测（浏览器可打开）：401/403/412/418/429/451/999、大站返回的任何 4xx/5xx、跳转到登录/验证页、风控页
//       cert     证书警告：两次都是证书校验失败（并判断是不是代理造成的）
//       error    疑似（临时）：5xx、DNS 临时故障、连接被重置、TLS 握手失败……只提示，永远不会升级成死链
//       fail     确认打不开：两次 NXDOMAIN 且连不上 / 非大站两次 GET 都是 404·410 / 两次连接被拒或超时
//       skip     解析到内网，本地版不探测
//   - 死链 = 连续两轮检测都是 fail（每轮内部已经试了两次）；只 fail 一轮的是“疑似”。
//   - 直连失败时，如果配置了代理（XPANEL_LINK_PROXY，或新闻代理 aiConfig.newsProxy / XPANEL_NEWS_PROXY），再经代理试一次。

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// 检测结果分类
const (
	LinkOK      = "ok"
	LinkBlocked = "blocked"
	LinkCert    = "cert"
	LinkError   = "error"
	LinkFail    = "fail"
	LinkSkip    = "skip"
)

// ChromeUA 探测用的浏览器 UA（不再带 XPanelBot：带了就被大站风控当爬虫）
const ChromeUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

var browserHeaders = map[string]string{
	"User-Agent":                ChromeUA,
	"Accept":                    "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,image/apng,*/*;q=0.8",
	"Accept-Language":           "zh-CN,zh;q=0.9,en;q=0.8",
	"Upgrade-Insecure-Requests": "1",
	"Sec-Fetch-Dest":            "document",
	"Sec-Fetch-Mode":            "navigate",
	"Sec-Fetch-Site":            "none",
	"Sec-Fetch-User":            "?1",
	"Sec-Ch-Ua":                 `"Google Chrome";v="131", "Chromium";v="131", "Not_A Brand";v="24"`,
	"Sec-Ch-Ua-Mobile":          "?0",
	"Sec-Ch-Ua-Platform":        `"Windows"`,
}

var (
	// LinkAttemptTimeout 单次请求时限
	LinkAttemptTimeout = 7 * time.Second
	// LinkRetryDelay 重试前等一下
	LinkRetryDelay = 400 * time.Millisecond
	// LinkMaxRedirects 最多跟几跳
	LinkMaxRedirects = 10
	// LinkBodyBytes 最多读多少正文（只用来认风控页）
	LinkBodyBytes int64 = 16 * 1024
	// AltLookupIP 系统解析器（cgo / getaddrinfo；纯 Go 编译时与默认相同）。默认解析失败时用来复核。测试里可替换。
	AltLookupIP = func(ctx context.Context, host string) ([]net.IP, error) {
		r := &net.Resolver{PreferGo: false}
		addrs, err := r.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		out := make([]net.IP, len(addrs))
		for i, a := range addrs {
			out[i] = a.IP
		}
		return out, nil
	}
)

// majorDomains 国内外大站：它们的 4xx/5xx 基本都是风控/地区限制，不算死链。含所有子域名。
// 主人可以用环境变量 XPANEL_LINK_MAJOR 追加（逗号分隔）。
var majorDomains = []string{
	// 国内
	"weibo.com", "weibo.cn", "sina.com.cn", "sina.cn", "douyin.com", "iesdouyin.com", "douyinpic.com", "xiaohongshu.com", "xhslink.com",
	"bilibili.com", "b23.tv", "zhihu.com", "taobao.com", "tmall.com", "jd.com", "jd.hk", "baidu.com", "qq.com", "tencent.com",
	"weixin.qq.com", "wechat.com", "alipay.com", "aliyun.com", "alibaba.com", "1688.com", "aliexpress.com", "toutiao.com",
	"ixigua.com", "kuaishou.com", "pinduoduo.com", "yangkeduo.com", "meituan.com", "dianping.com", "douban.com", "csdn.net",
	"163.com", "126.com", "netease.com", "sohu.com", "ctrip.com", "trip.com", "iqiyi.com", "youku.com", "mgtv.com", "huya.com",
	"douyu.com", "xiaomi.com", "mi.com", "huawei.com", "vivo.com.cn", "oppo.com", "12306.cn", "juejin.cn", "jianshu.com",
	"smzdm.com", "dewu.com", "vip.com", "suning.com", "xianyu.com", "goofish.com", "ele.me", "zhipin.com", "liepin.com",
	"58.com", "autohome.com.cn", "dongchedi.com", "ithome.com", "36kr.com", "kugou.com", "kuwo.cn", "ximalaya.com",
	// 国外
	"google.com", "google.com.hk", "youtube.com", "facebook.com", "instagram.com", "x.com", "twitter.com", "tiktok.com",
	"linkedin.com", "amazon.com", "reddit.com", "netflix.com", "openai.com", "chatgpt.com", "claude.ai", "anthropic.com",
	"cloudflare.com", "github.com", "microsoft.com", "live.com", "bing.com", "apple.com", "medium.com", "quora.com",
	"pinterest.com", "discord.com", "twitch.tv", "spotify.com", "yahoo.com", "ebay.com", "paypal.com", "steampowered.com",
	"steamcommunity.com", "notion.so", "figma.com", "canva.com", "stackoverflow.com", "wikipedia.org", "telegram.org", "whatsapp.com",
}

// IsMajorDomain host 是否是（或属于）大站
func IsMajorDomain(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if h == "" {
		return false
	}
	list := majorDomains
	if extra := os.Getenv("XPANEL_LINK_MAJOR"); extra != "" {
		for _, d := range strings.Split(extra, ",") {
			if d = strings.ToLower(strings.TrimSpace(d)); d != "" {
				list = append(append([]string(nil), list...), d)
			}
		}
	}
	for _, d := range list {
		if h == d || strings.HasSuffix(h, "."+d) {
			return true
		}
	}
	return false
}

// blockingStatus 这些状态码基本是拦截探测 / 要登录 / 地区限制，对任何站都不算死链
var blockingStatus = map[int]bool{401: true, 403: true, 405: true, 406: true, 407: true, 412: true, 418: true, 429: true, 451: true, 999: true}

var (
	reLoginHost = regexp.MustCompile(`^(passport|login|signin|sso|auth|account|accounts|security|verify|captcha|sec|aq)\.`)
	reLoginPath = regexp.MustCompile(`(?i)(/|_|-|\b)(login|signin|sign-in|sign_in|passport|captcha|verify|verification|challenge|security[-_]?check|antispider|anti-spider|sorry|auth|sso|unusual|robot|验证|登录)`)
	reBotBody   = regexp.MustCompile(`(?i)(captcha|cf-chl|cf_chl|challenge-platform|just a moment|attention required|access denied|request blocked|are you a robot|unusual traffic|安全验证|滑块|人机验证|验证码|访问过于频繁|请求过于频繁|异常访问|环境异常|请登录|登录后|aliyun_waf|_waf_|tengine.*?denied|x-tt-|bdsec)`)
)

// looksLikeLoginOrVerify 网址像登录 / 验证 / 风控页
func looksLikeLoginOrVerify(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	if reLoginHost.MatchString(strings.ToLower(u.Hostname())) {
		return true
	}
	p, _ := url.PathUnescape(u.Path)
	q, _ := url.QueryUnescape(u.RawQuery)
	return reLoginPath.MatchString(p) || (q != "" && reLoginPath.MatchString(strings.SplitN(q, "=", 2)[0]))
}

// LinkProbeResult 一次检测的结论
type LinkProbeResult struct {
	Status   int    // 最终 HTTP 状态；连不上 = 0；内网 = -1
	Class    string // ok | blocked | cert | error | fail | skip
	Reason   string // 给人看的原因
	FinalURL string
	ViaProxy bool // 结论来自代理那一次
}

// LinkProbeOptions 检测选项
type LinkProbeOptions struct {
	// Proxy 直连失败时再经这个代理试一次（http:// https:// socks5://）；空 = 不用
	Proxy string
}

// LinkProxy 链接检测用哪个代理：XPANEL_LINK_PROXY（off 关闭 / 代理地址）> 面板 AI 设置的新闻代理 > XPANEL_NEWS_PROXY
func LinkProxy(cfgProxy string) string {
	switch v := strings.TrimSpace(os.Getenv("XPANEL_LINK_PROXY")); strings.ToLower(v) {
	case "off", "0", "false", "none", "direct":
		return ""
	case "":
	default:
		if _, ok := ValidNewsProxy(v); ok {
			return v
		}
	}
	if p := strings.TrimSpace(cfgProxy); p != "" {
		if _, ok := ValidNewsProxy(p); ok {
			return p
		}
	}
	if p := NewsProxyFromEnv(); p != "" {
		if _, ok := ValidNewsProxy(p); ok {
			return p
		}
	}
	return ""
}

type linkAttempt struct {
	status   int
	finalURL string
	hops     []string
	body     string
	header   http.Header
	err      error
}

var errTooManyRedirects = errors.New("重定向次数过多")

// doLinkAttempt 一次浏览器式 GET
func doLinkAttempt(ctx context.Context, raw string, tr http.RoundTripper, proxied bool) linkAttempt {
	u, err := CheckPublicURL(raw)
	if err != nil {
		return linkAttempt{err: err}
	}
	if tr == nil {
		tr = OutboundTransport
	}
	jar, _ := cookiejar.New(nil)
	actx, cancel := context.WithTimeout(ctx, LinkAttemptTimeout)
	defer cancel()
	var hops []string
	// 走代理时目标域名由代理去解析，拨号层看不到真实 IP：先用本机 DNS 查一次，解析到内网就拒绝（同 SafeFetch）
	guard := func(req *http.Request) error {
		if proxied || viaProxy(req) {
			if _, err := ResolveForDial(actx, req.URL.Hostname()); errors.Is(err, ErrBlockedPrivate) {
				return ErrBlockedPrivate
			}
		}
		return nil
	}
	client := &http.Client{
		Transport: tr,
		Jar:       jar,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > LinkMaxRedirects {
				return errTooManyRedirects
			}
			if _, err := CheckPublicURL(req.URL.String()); err != nil {
				return ErrBlockedPrivate
			}
			hops = append(hops, req.URL.String())
			return guard(req)
		},
	}
	req, err := http.NewRequestWithContext(actx, "GET", u.String(), nil)
	if err != nil {
		return linkAttempt{err: errors.New("不是合法网址")}
	}
	for k, v := range browserHeaders {
		req.Header.Set(k, v)
	}
	if err := guard(req); err != nil {
		return linkAttempt{err: err}
	}
	resp, err := client.Do(req)
	if err != nil {
		return linkAttempt{err: err, hops: hops}
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, LinkBodyBytes))
	final := u.String()
	if len(hops) > 0 {
		final = hops[len(hops)-1]
	}
	if resp.Request != nil && resp.Request.URL != nil { // 自定义 RoundTripper 可能不填 Request
		final = resp.Request.URL.String()
	}
	hdr := resp.Header
	if hdr == nil {
		hdr = http.Header{}
	}
	return linkAttempt{status: resp.StatusCode, finalURL: final, hops: hops, body: string(b), header: hdr}
}

// 连接错误的种类
const (
	ekPrivate  = "private"
	ekDNSNX    = "dns_nx"
	ekDNSTmp   = "dns_tmp"
	ekCert     = "cert"
	ekTLS      = "tls"
	ekTimeout  = "timeout"
	ekRefused  = "refused"
	ekReset    = "reset"
	ekRedirect = "redirect"
	ekOther    = "other"
)

func linkErrKind(err error) string {
	if err == nil {
		return ""
	}
	s := strings.ToLower(err.Error())
	if errors.Is(err, ErrBlockedPrivate) || strings.Contains(s, strings.ToLower(ErrBlockedPrivate.Error())) {
		return ekPrivate
	}
	if errors.Is(err, errTooManyRedirects) || strings.Contains(s, "重定向次数过多") || strings.Contains(s, "stopped after") {
		return ekRedirect
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		if dnsErr.IsNotFound {
			return ekDNSNX
		}
		return ekDNSTmp
	}
	if strings.Contains(s, "no such host") || strings.Contains(s, "解析不到") {
		return ekDNSNX
	}
	if certFromErr(err) != nil || strings.Contains(s, "x509:") || strings.Contains(s, "certificate") {
		return ekCert
	}
	if errors.Is(err, syscall.ECONNREFUSED) || strings.Contains(s, "connection refused") {
		return ekRefused
	}
	if errors.Is(err, syscall.ECONNRESET) || strings.Contains(s, "connection reset") || strings.Contains(s, "eof") || strings.Contains(s, "broken pipe") {
		return ekReset
	}
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) || strings.Contains(s, "timeout") {
		return ekTimeout
	}
	if strings.Contains(s, "tls:") || strings.Contains(s, "handshake") {
		return ekTLS
	}
	return ekOther
}

// certFromErr 从证书错误里取出对方给的证书（看是谁签发的）
func certFromErr(err error) *x509.Certificate {
	var ua x509.UnknownAuthorityError
	if errors.As(err, &ua) {
		return ua.Cert
	}
	var he x509.HostnameError
	if errors.As(err, &he) {
		return he.Certificate
	}
	var ci x509.CertificateInvalidError
	if errors.As(err, &ci) {
		return ci.Cert
	}
	var cv *tls.CertificateVerificationError
	if errors.As(err, &cv) {
		if len(cv.UnverifiedCertificates) > 0 {
			return cv.UnverifiedCertificates[0]
		}
		var inner x509.UnknownAuthorityError
		if errors.As(cv.Err, &inner) {
			return inner.Cert
		}
	}
	return nil
}

var reMITM = regexp.MustCompile(`(?i)(clash|mihomo|surge|quantumult|shadowrocket|loon|stash|sing-?box|mitm|charles|fiddler|proxyman|adguard|kaspersky|eset|avast|avg|bitdefender|fortinet|fortigate|zscaler|sangfor|深信服|netskope|palo alto|sophos|watchguard|proxy)`)

func certIssuer(c *x509.Certificate) string {
	if c == nil {
		return ""
	}
	parts := []string{}
	if c.Issuer.CommonName != "" {
		parts = append(parts, c.Issuer.CommonName)
	}
	for _, o := range c.Issuer.Organization {
		if o != "" && o != c.Issuer.CommonName {
			parts = append(parts, o)
		}
	}
	return strings.Join(parts, " / ")
}

// resolvesToFakeIP 这个域名在本机是不是被解析成 198.18.x.x（流量进了 Clash/Mihomo 的 TUN）
func resolvesToFakeIP(ctx context.Context, host string) bool {
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	ips, err := LookupIP(cctx, host)
	if err != nil {
		return false
	}
	for _, ip := range ips {
		if isFakeIP(ip) {
			return true
		}
	}
	return false
}

// proxyContext 这次请求经过了哪些代理（用于解释证书 / 连接错误）
func proxyContext(ctx context.Context, host string, req *http.Request) []string {
	var out []string
	if resolvesToFakeIP(ctx, host) {
		out = append(out, "本机 DNS 把它解析成 198.18.x.x（Clash/Mihomo fake-ip，流量经代理 TUN）")
	}
	if req != nil && viaProxy(req) {
		out = append(out, "走了环境变量 HTTP(S)_PROXY 代理")
	}
	return out
}

// classifyLinkResponse 拿到 HTTP 响应后分类
func classifyLinkResponse(origHost string, a linkAttempt) (string, string) {
	st := a.status
	finalHost := ""
	if u, err := url.Parse(a.finalURL); err == nil {
		finalHost = u.Hostname()
	}
	major := IsMajorDomain(origHost) || IsMajorDomain(finalHost)
	// 跳到登录 / 验证页：站是活的，只是要登录或在风控
	for _, h := range append(append([]string{}, a.hops...), a.finalURL) {
		if h != "" && len(a.hops) > 0 && looksLikeLoginOrVerify(h) {
			return LinkBlocked, fmt.Sprintf("跳转到登录/验证页（HTTP %d）", st)
		}
	}
	if st >= 200 && st < 400 {
		return LinkOK, fmt.Sprintf("HTTP %d", st)
	}
	if st < 200 {
		return LinkError, fmt.Sprintf("HTTP %d", st)
	}
	botPage := reBotBody.MatchString(a.body) || a.header.Get("Cf-Mitigated") != "" || a.header.Get("X-Amzn-Waf-Action") != ""
	switch {
	case major:
		return LinkBlocked, fmt.Sprintf("大站返回 %d（风控/地区限制，浏览器可打开）", st)
	case blockingStatus[st]:
		return LinkBlocked, fmt.Sprintf("HTTP %d（拒绝探测/需登录）", st)
	case botPage:
		return LinkBlocked, fmt.Sprintf("HTTP %d，返回的是验证/风控页", st)
	case st == 404 || st == 410:
		return LinkFail, fmt.Sprintf("%d 页面不存在", st)
	case st >= 500:
		return LinkError, fmt.Sprintf("服务器错误 %d（可能是临时故障）", st)
	}
	return LinkError, fmt.Sprintf("HTTP %d", st)
}

func errReason(kind string) string {
	switch kind {
	case ekDNSNX:
		return "域名解析失败（NXDOMAIN）"
	case ekDNSTmp:
		return "DNS 暂时解析不了"
	case ekCert:
		return "证书校验失败"
	case ekTLS:
		return "HTTPS 握手失败"
	case ekTimeout:
		return "连接超时"
	case ekRefused:
		return "连接被拒绝"
	case ekReset:
		return "连接被重置"
	case ekRedirect:
		return "重定向次数过多或跳到了不允许的地址"
	}
	return "连接失败"
}

func linkSleep(ctx context.Context, d time.Duration) {
	if d > 0 {
		sleepCtx(ctx, d)
	}
}

// ProbeLink 浏览器式检测一个网址，返回分类结论。规则见文件头。
func ProbeLink(ctx context.Context, rawURL string, opts LinkProbeOptions) LinkProbeResult {
	if ctx == nil {
		ctx = context.Background()
	}
	u, err := CheckPublicURL(rawURL)
	if err != nil {
		return LinkProbeResult{Status: -1, Class: LinkSkip, Reason: err.Error()}
	}
	host := u.Hostname()
	resp := func(a linkAttempt, note string, proxied bool) LinkProbeResult {
		c, r := classifyLinkResponse(host, a)
		if note != "" {
			r += "；" + note
		}
		return LinkProbeResult{Status: a.status, Class: c, Reason: r, FinalURL: a.finalURL, ViaProxy: proxied}
	}

	a1 := doLinkAttempt(ctx, rawURL, nil, false)
	if a1.err == nil {
		c1, _ := classifyLinkResponse(host, a1)
		if c1 != LinkFail {
			return resp(a1, "", false)
		}
		// 404/410（非大站）：再用 GET 试一次，两次都是才算
		linkSleep(ctx, LinkRetryDelay)
		a2 := doLinkAttempt(ctx, rawURL, nil, false)
		if a2.err != nil {
			return LinkProbeResult{Status: a1.status, Class: LinkError, Reason: fmt.Sprintf("第一次 %d，第二次%s", a1.status, errReason(linkErrKind(a2.err)))}
		}
		r := resp(a2, "", false)
		if r.Class == LinkFail {
			r.Reason = fmt.Sprintf("两次 GET 都是 %d 页面不存在", a2.status)
		}
		return r
	}

	k1 := linkErrKind(a1.err)
	if k1 == ekPrivate {
		return LinkProbeResult{Status: -1, Class: LinkSkip, Reason: "解析到内网地址，不探测"}
	}
	// 连接类错误：同一个客户端再试一次
	linkSleep(ctx, LinkRetryDelay)
	a2 := doLinkAttempt(ctx, rawURL, nil, false)
	if a2.err == nil {
		return resp(a2, "第一次"+errReason(k1)+"，重试正常", false)
	}
	k2 := linkErrKind(a2.err)
	if k2 == ekPrivate {
		return LinkProbeResult{Status: -1, Class: LinkSkip, Reason: "解析到内网地址，不探测"}
	}

	// 直连两次都不行：配置了代理就经代理再试一次
	proxyNote := ""
	if p := strings.TrimSpace(opts.Proxy); p != "" && k2 != ekRedirect {
		if tr := ProxyTransport(p); tr != nil {
			a3 := doLinkAttempt(ctx, rawURL, tr, true)
			if a3.err == nil {
				return resp(a3, "直连"+errReason(k2)+"，经代理可以访问", true)
			}
			if linkErrKind(a3.err) == ekPrivate {
				return LinkProbeResult{Status: -1, Class: LinkSkip, Reason: "解析到内网地址，不探测"}
			}
			proxyNote = "；经代理也失败（" + errReason(linkErrKind(a3.err)) + "）"
		}
	}

	req, _ := http.NewRequest("GET", u.String(), nil)
	via := proxyContext(ctx, host, req)
	viaNote := ""
	if len(via) > 0 {
		viaNote = "；" + strings.Join(via, "，")
	}

	switch {
	case k1 == ekCert && k2 == ekCert:
		reason := "HTTPS 证书校验失败（两次）"
		c := certFromErr(a2.err)
		if c == nil {
			c = certFromErr(a1.err)
		}
		iss := certIssuer(c)
		var he x509.HostnameError
		switch {
		case iss != "" && reMITM.MatchString(iss):
			reason = "证书由「" + iss + "」签发：是代理/安全软件在做 HTTPS 解密（MITM），服务器没信任它的根证书；浏览器装了这个根证书所以能打开"
		case errors.As(a2.err, &he) && len(via) > 0:
			reason = "证书域名对不上（签发者：" + nz(iss, "未知") + "）：经代理连接，多半是代理规则/fake-ip 把域名送错了节点或被干扰"
		case len(via) > 0:
			reason = "证书校验失败（签发者：" + nz(iss, "未知") + "）：经代理连接，可能是代理造成的"
		case iss != "":
			reason = "证书校验失败（签发者：" + iss + "）：证书过期、自签或缺中间证书"
		}
		return LinkProbeResult{Class: LinkCert, Reason: reason + viaNote + proxyNote}
	case k1 == ekDNSNX && k2 == ekDNSNX:
		// 两次 NXDOMAIN：再用系统解析器复核一次；能解析出来就不是死链
		actx, cancel := context.WithTimeout(ctx, 3*time.Second)
		ips, err := AltLookupIP(actx, host)
		cancel()
		if err == nil && len(ips) > 0 {
			return LinkProbeResult{Class: LinkError, Reason: "面板解析器两次都解析失败，但系统解析器能解析（多半是 DNS 设置/代理分流问题，不是死链）" + proxyNote}
		}
		return LinkProbeResult{Class: LinkFail, Reason: "域名不存在（两次 NXDOMAIN，连不上）" + viaNote + proxyNote}
	case (k1 == ekRefused || k1 == ekTimeout) && (k2 == ekRefused || k2 == ekTimeout):
		// 国内网络下很多外网站被墙/被拦截，超时或拒绝连接不能说明站没了：只记“连不上”，不进死链
		r := errReason(k2) + "（两次）：当前网络连不上，可能被墙、被拦截或对方临时故障，浏览器换网络/开代理可能能打开，不算死链"
		if len(via) > 0 {
			r += "；经代理连接，也可能是代理节点问题"
		}
		return LinkProbeResult{Class: LinkError, Reason: r + proxyNote}
	case k2 == ekCert || k1 == ekCert:
		return LinkProbeResult{Class: LinkCert, Reason: "证书校验失败（一次，另一次" + errReason(otherKind(k1, k2, ekCert)) + "）" + viaNote + proxyNote}
	}
	r := errReason(k2)
	if k1 != k2 {
		r = errReason(k1) + " / " + errReason(k2)
	}
	if k2 == ekReset || k2 == ekTLS {
		r += "（常见于网络干扰或代理，浏览器可能能打开）"
	}
	return LinkProbeResult{Class: LinkError, Reason: r + viaNote + proxyNote}
}

func otherKind(a, b, not string) string {
	if a != not {
		return a
	}
	return b
}

func nz(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}
