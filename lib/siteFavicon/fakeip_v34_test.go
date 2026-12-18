package siteFavicon

import (
	"context"
	"net"
	"strings"
	"testing"
)

// v3.4：fake-ip（198.18.0.0/15）只在“域名经 DNS 解析得到”时放行；字面量 IP 仍拒绝；XPANEL_FAKEIP=block 关闭
func TestV34FakeIPRules(t *testing.T) {
	if !isFakeIP(net.ParseIP("198.18.0.7")) || !isFakeIP(net.ParseIP("198.19.255.1")) || isFakeIP(net.ParseIP("198.20.0.1")) || isFakeIP(net.ParseIP("8.8.8.8")) {
		t.Fatal("isFakeIP")
	}
	t.Setenv("XPANEL_FAKEIP", "")
	if !fakeIPDialAllowed() {
		t.Error("default must allow DNS fake-ip")
	}
	t.Setenv("XPANEL_FAKEIP", "block")
	if fakeIPDialAllowed() {
		t.Error("block must disable")
	}
	t.Setenv("XPANEL_FAKEIP", "")
	// 字面量 198.18.x.x：safeDialContext 必须拒绝（LookupIPAddr 对字面量直接返回它本身）
	_, err := safeDialContext(context.Background(), "tcp", "198.18.0.7:80")
	if err == nil || !strings.Contains(err.Error(), "blocked") {
		t.Errorf("literal fake-ip must be blocked: %v", err)
	}
	// 回环仍然拒绝
	if _, err := safeDialContext(context.Background(), "tcp", "127.0.0.1:80"); err == nil {
		t.Error("loopback must be blocked")
	}
	// 元数据地址仍然拒绝
	if !isBlockedRemoteIP(net.ParseIP("169.254.169.254")) || !isBlockedRemoteIP(net.ParseIP("198.18.0.7")) {
		t.Error("blocked list must still contain metadata and fake-ip (literal path)")
	}
}
