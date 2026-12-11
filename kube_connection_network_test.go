package main

import (
	"context"
	"encoding/pem"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

func TestKubeConnectionNormalizeEndpoint(t *testing.T) {
	valid := map[string]string{
		" HTTPS://API.Example.COM.:0443/ ": "https://api.example.com",
		"https://kubernetes.default.svc":   "https://kubernetes.default.svc",
		"https://127.0.0.1:16443/":         "https://127.0.0.1:16443",
		"https://[FD01:0000::1]:6443":      "https://[fd01::1]:6443",
		"https://[::ffff:10.1.2.3]/":       "https://10.1.2.3",
		"https://[::1]":                    "https://[::1]",
	}
	for input, want := range valid {
		got, err := normalizeClusterEndpoint(input)
		if err != nil || got != want {
			t.Errorf("规范化 %q 得到 %q，错误 %v", input, got, err)
		}
		again, err := normalizeClusterEndpoint(got)
		if err != nil || again != got {
			t.Errorf("规范化不满足幂等性 %q", got)
		}
	}
	for _, input := range []string{
		"example.com", "http://example.com", "https:///example.com", "https://", "https://host//",
		"https://user:fixture-secret@host", "https://@host", "https://host/path", "https://host/%2f",
		"https://host?token=fixture-secret", "https://host?", "https://host#", "https://host/#fixture-secret",
		"https://host\\@example.com", "https://host:\n", "https://host:/", "https://host:0", "https://host:65536",
		"https://[fe80::1%25test]", "https://[example.com]", "https://[10.1.2.3]", "https://::1",
		"https://api..cluster", "https://-host", "https://host_", "https://127.1", "https://0x7f.0.0.1",
		"https://2130706433", "https://0177.0.0.1", "https://169.254.169.254", "https://[::]",
		"https://[::ffff:169.254.1.2]", "https://[fd00:ec2::254]", "https://host\r\n",
	} {
		got, err := normalizeClusterEndpoint(input)
		if got != "" || !errors.Is(err, errClusterOrigin) {
			t.Errorf("应拒绝非规范或特殊地址，输入类别 %q", strings.ReplaceAll(input, "fixture-secret", "***"))
		}
	}
}

func fixtureClusterNetwork(t *testing.T, cidrs string) clusterNetwork {
	t.Helper()
	n, err := parseClusterNetwork(cidrs)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestKubeConnectionNetworkPolicy(t *testing.T) {
	defaults := fixtureClusterNetwork(t, " ")
	public := fixtureClusterNetwork(t, "0.0.0.0/0, ::/0")
	local := fixtureClusterNetwork(t, "127.0.0.1/32, ::1/128")
	custom := fixtureClusterNetwork(t, "172.25.2.10/24")
	for _, addr := range []string{"10.0.0.1", "172.16.0.1", "172.31.255.254", "192.168.1.1", "fc00::123", "fdfe::1", "::ffff:192.168.1.1"} {
		if !defaults.allows(netip.MustParseAddr(addr)) {
			t.Errorf("默认管理网段拒绝 %s", addr)
		}
	}
	for _, addr := range []string{"172.15.0.1", "172.32.0.1", "8.8.8.8", "2606:4700::1"} {
		ip := netip.MustParseAddr(addr)
		if defaults.allows(ip) || !public.allows(ip) {
			t.Errorf("普通全局地址的显式授权错误 %s", addr)
		}
	}
	for _, addr := range []string{"127.0.0.1", "::1", "::ffff:127.0.0.1"} {
		ip := netip.MustParseAddr(addr)
		if defaults.allows(ip) || public.allows(ip) || !local.allows(ip) {
			t.Errorf("回环须由专用前缀开启 %s", addr)
		}
	}
	if local.allows(netip.MustParseAddr("127.0.0.2")) || custom.allows(netip.MustParseAddr("10.0.0.1")) ||
		!custom.allows(netip.MustParseAddr("172.25.2.7")) {
		t.Fatal("显式 CIDR 的范围或替换语义错误")
	}
	for _, addr := range []string{
		"0.0.0.0", "0.1.2.3", "169.254.1.1", "224.0.0.1", "240.0.0.1", "255.255.255.255",
		"::", "fe80::1", "ff02::1", "fec0::1", "::a9fe:a9fe", "64:ff9b::a9fe:a9fe",
		"2002:a9fe:a9fe::1", "fd00:ec2::254", "::ffff:169.254.1.1", "fd01::1%zone",
	} {
		ip := netip.MustParseAddr(addr)
		if public.allows(ip) || defaults.allows(ip) {
			t.Errorf("特殊用途地址获得了网络权限 %s", addr)
		}
	}
	for _, cidrs := range []string{"10.0.0.1", "10.0.0.0/40", "10.0.0.0/8,", ",::1/128", "::ffff:127.0.0.1/128"} {
		if _, err := parseClusterNetwork(cidrs); err == nil {
			t.Errorf("接受了无效网段 %q", cidrs)
		}
	}
}

func fixtureKubeTLS(t *testing.T, handler http.Handler) (string, string) {
	t.Helper()
	s := httptest.NewUnstartedServer(handler)
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.StartTLS()
	t.Cleanup(s.Close)
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})
	return s.URL, string(ca)
}

func TestKubeConnectionDNSAndProxy(t *testing.T) {
	var requests, proxyRequests atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { proxyRequests.Add(1) }))
	t.Cleanup(proxy.Close)
	t.Setenv("HTTPS_PROXY", proxy.URL)
	t.Setenv("https_proxy", proxy.URL)
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")
	origin, ca := fixtureKubeTLS(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.TLS.ServerName != "example.com" || r.Header.Get("Authorization") != "Bearer "+testKubeToken {
			t.Error("原始域名验证或 Bearer 传输错误")
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	u, _ := url.Parse(origin)
	origin = "https://" + net.JoinHostPort("example.com", u.Port())
	loop := netip.MustParseAddr("127.0.0.1")
	linkLocal := netip.MustParseAddr("169.254.169.254")
	n := fixtureClusterNetwork(t, "127.0.0.1/32")
	var lookups atomic.Int32
	n.lookup = func(_ context.Context, family, host string) ([]netip.Addr, error) {
		if family != "ip" || host != "example.com" {
			t.Error("解析了非目标主机")
		}
		switch lookups.Add(1) {
		case 1:
			return []netip.Addr{loop}, nil
		case 2:
			return []netip.Addr{loop, linkLocal}, nil
		default:
			return []netip.Addr{linkLocal}, nil
		}
	}
	c, err := n.newClient(origin, connectionSecret{Token: testKubeToken, CA: ca})
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	var out struct{}
	if err := c.request(t.Context(), http.MethodGet, "/version", clusterJSON, nil, &out); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := c.request(t.Context(), http.MethodGet, "/version", clusterJSON, nil, &out); !errors.Is(err, errClusterNetwork) {
			t.Errorf("未阻止重解析后的非法目标 %v", err)
		}
	}
	if requests.Load() != 1 || lookups.Load() != 3 || proxyRequests.Load() != 0 || c.transport.Proxy != nil {
		t.Fatal("DNS 解析、已验证 IP 拨号或直连限制异常")
	}
}
