package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"testing"
)

// KUBEATLAS_ACC03_FIXTURE 指向隔离控制面的 JSON，仅接受回环 HTTPS。
// 凭据只从测试文件读入内存。此测试不自动读取本机 kubeconfig。
func TestKubeConnectionRealAPIServer(t *testing.T) {
	path := os.Getenv("KUBEATLAS_ACC03_FIXTURE")
	if path == "" {
		t.Skip("未指定独立测试控制面")
	}
	var fixture struct{ Endpoint, CA, Token, SecondToken string }
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &fixture) != nil {
		t.Fatal("无法读取测试控制面的连接资料")
	}
	origin, err := normalizeClusterEndpoint(fixture.Endpoint)
	if err != nil {
		t.Fatal("测试控制面地址无效")
	}
	u, _ := url.Parse(origin)
	ip, err := netip.ParseAddr(u.Hostname())
	if err != nil || !ip.IsLoopback() || fixture.Token == "" || fixture.SecondToken == "" || fixture.Token == fixture.SecondToken {
		t.Fatal("需要一个回环控制面和两份独立测试凭据")
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(fixture.CA)) {
		t.Fatal("测试 CA 无效")
	}
	base := &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}}
	t.Cleanup(base.CloseIdleConnections)
	observer := &http.Client{Transport: base, Timeout: clusterRequestTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, origin+"/api/v1/namespaces/kube-system", nil)
	if err != nil {
		t.Fatal("无法构造独立的 Namespace 读取请求")
	}
	req.Header.Set("Authorization", "Bearer "+fixture.Token)
	resp, err := observer.Do(req)
	if err != nil {
		t.Fatal("无法独立读取测试控制面的 kube-system")
	}
	defer resp.Body.Close()
	var namespace struct{ Metadata struct{ UID string } }
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, clusterResponseLimit)).Decode(&namespace) != nil || namespace.Metadata.UID == "" {
		t.Fatal("测试控制面未返回 kube-system UID")
	}
	n, err := parseClusterNetwork(netip.PrefixFrom(ip, ip.BitLen()).String())
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{fixture.Token, fixture.SecondToken} {
		c, check := n.connect(t.Context(), origin, connectionSecret{Token: token, CA: fixture.CA})
		if strings.Contains(check.Message, fixture.Token) || strings.Contains(check.Message, fixture.SecondToken) {
			t.Fatal("诊断包含测试凭据")
		}
		if c == nil || !check.Ready || check.Identity != namespace.Metadata.UID || check.Version == "" ||
			check.MetricsVersion != "" || check.Message != "集群未提供受支持的 Metrics API" {
			t.Fatalf("实际只读凭据、集群标识或 Metrics 降级验证失败（%s）", check.Message)
		}
		c.close()
	}
	c, check := n.connect(context.Background(), origin, connectionSecret{Token: "fixture-invalid-credential", CA: fixture.CA})
	if c != nil || check.Ready || check.Identity != "" {
		t.Fatal("实际控制面未拒绝无效凭据")
	}
}
