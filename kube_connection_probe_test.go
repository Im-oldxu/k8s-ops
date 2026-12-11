package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	authorizationv1 "k8s.io/api/authorization/v1"
)

const (
	testKubeToken = "synthetic.probe-credential"
	testKubeUID   = "ddf25520-b45a-4a81-933d-e6b9722b936f"
	testUserInfo  = `{"apiVersion":"authentication.k8s.io/v1","kind":"SelfSubjectReview","status":{"userInfo":{"username":"reader","groups":["system:authenticated"]}}}`
	testAccess    = `{"apiVersion":"authorization.k8s.io/v1","kind":"SelfSubjectAccessReview","status":{"allowed":true}}`
	testCoreList  = `{"apiVersion":"meta.k8s.io/v1","kind":"PartialObjectMetadataList","metadata":{"continue":"ignored"},"items":null}`
	testMetricAPI = `{"apiVersion":"v1","kind":"APIResourceList","groupVersion":"metrics.k8s.io/%s","resources":[{"name":"nodes","kind":"NodeMetrics","verbs":["list"]},{"name":"pods","kind":"PodMetrics","namespaced":true,"verbs":["list"]}]}`
)

// 正常协议由这个定址 HTTPS 服务提供。每个用例只替换其所验证的响应。
func fixtureKubeAPI(t *testing.T, override func(http.ResponseWriter, *http.Request) bool) (string, string) {
	t.Helper()
	return fixtureKubeTLS(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testKubeToken {
			t.Error("上游请求缺少预期测试身份")
		}
		w.Header().Set("Content-Type", "application/json")
		if override != nil && override(w, r) {
			return
		}
		switch r.URL.Path {
		case selfIdentityPath:
			var obj struct{ Kind, APIVersion string }
			if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&obj) != nil ||
				obj.Kind != "SelfSubjectReview" || obj.APIVersion != "authentication.k8s.io/v1" {
				t.Error("身份复核请求格式错误")
			}
			_, _ = io.WriteString(w, testUserInfo)
		case "/version":
			_, _ = io.WriteString(w, `{"gitVersion":"v1.37.4+vendor.`+testKubeToken+`"}`)
		case kubeSystemPath:
			_, _ = io.WriteString(w, `{"apiVersion":"v1","kind":"Namespace","metadata":{"name":"kube-system","uid":"`+testKubeUID+`"}}`)
		case "/api/v1/namespaces", "/api/v1/nodes", "/api/v1/pods":
			if r.Method != "GET" || r.URL.RawQuery != "limit=1" || r.Header.Get("Accept") != clusterListAccept {
				t.Error("核心资源探测超出固定的一页元数据")
			}
			_, _ = io.WriteString(w, testCoreList)
		case "/apis/metrics.k8s.io/v1", "/apis/metrics.k8s.io/v1beta1":
			_, _ = fmt.Fprintf(w, testMetricAPI, strings.TrimPrefix(r.URL.Path, "/apis/metrics.k8s.io/"))
		case selfAccessPath:
			var obj authorizationv1.SelfSubjectAccessReview
			if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&obj) != nil || obj.Spec.ResourceAttributes == nil {
				t.Error("Metrics 权限复核请求缺少属性")
				http.Error(w, "", http.StatusBadRequest)
				return
			}
			a := obj.Spec.ResourceAttributes
			if obj.Kind != "SelfSubjectAccessReview" || obj.APIVersion != "authorization.k8s.io/v1" || a.Group != "metrics.k8s.io" ||
				a.Verb != "list" || a.Namespace != "" || a.Name != "" || a.Subresource != "" ||
				(a.Version != "v1" && a.Version != "v1beta1") || (a.Resource != "nodes" && a.Resource != "pods") {
				t.Error("Metrics 权限复核超出预期范围")
			}
			_, _ = io.WriteString(w, testAccess)
		default:
			t.Error("出现未定义的上游请求")
			http.NotFound(w, r)
		}
	}))
}

func TestKubeConnectionFixedProbe(t *testing.T) {
	calls := make(chan string, 12)
	origin, ca := fixtureKubeAPI(t, func(_ http.ResponseWriter, r *http.Request) bool {
		calls <- r.Method + " " + r.URL.RequestURI()
		return false
	})
	n := fixtureClusterNetwork(t, "127.0.0.1/32")
	c, check := n.connect(t.Context(), origin, connectionSecret{Token: testKubeToken, CA: ca})
	defer c.close()
	if c == nil || !check.Ready || check.Identity != testKubeUID || check.Version != "v1.37.4" ||
		check.MetricsVersion != "v1" || check.Message != "" || strings.Contains(fmt.Sprint(check), testKubeToken) {
		t.Fatal("已认证集群、版本脱敏、集群标识或 Metrics v1 探测错误")
	}
	want := []string{
		"POST " + selfIdentityPath, "GET /version", "GET " + kubeSystemPath,
		"GET /api/v1/namespaces?limit=1", "GET /api/v1/nodes?limit=1", "GET /api/v1/pods?limit=1",
		"GET /apis/metrics.k8s.io/v1", "POST " + selfAccessPath, "POST " + selfAccessPath,
	}
	close(calls)
	var got []string
	for call := range calls {
		got = append(got, call)
	}
	if !slices.Equal(want, got) {
		t.Fatalf("请求清单不匹配 %v", got)
	}
}

func TestKubeConnectionCoreFailures(t *testing.T) {
	tests := []struct {
		name, path string
		code       int
		body       string
	}{
		{"unauthorized", selfIdentityPath, 401, testKubeToken},
		{"review-forbidden", selfIdentityPath, 403, testKubeToken},
		{"review-missing", selfIdentityPath, 404, ""},
		{"anonymous", selfIdentityPath, 201, strings.Replace(testUserInfo, "reader", "system:anonymous", 1)},
		{"unauthenticated-group", selfIdentityPath, 201, strings.Replace(testUserInfo, "system:authenticated", "system:unauthenticated", 1)},
		{"missing-authenticated-group", selfIdentityPath, 201, strings.Replace(testUserInfo, "system:authenticated", "readers", 1)},
		{"empty-principal", selfIdentityPath, 201, strings.Replace(testUserInfo, "reader", "", 1)},
		{"unexpected-version-text", "/version", 200, `{"gitVersion":"` + testKubeToken + `"}`},
		{"version-denied", "/version", 403, testKubeToken},
		{"namespace-denied", kubeSystemPath, 403, testKubeToken},
		{"namespace-missing-uid", kubeSystemPath, 200, `{"kind":"Namespace","apiVersion":"v1","metadata":{"name":"kube-system"}}`},
		{"namespace-wrong-object", kubeSystemPath, 200, `{"kind":"Namespace","apiVersion":"v1","metadata":{"name":"other","uid":"` + testKubeUID + `"}}`},
		{"namespace-echo-uid", kubeSystemPath, 200, `{"kind":"Namespace","apiVersion":"v1","metadata":{"name":"kube-system","uid":"` + testKubeToken + `"}}`},
		{"namespaces-denied", "/api/v1/namespaces", 403, testKubeToken},
		{"nodes-denied", "/api/v1/nodes", 403, testKubeToken},
		{"pods-denied", "/api/v1/pods", 403, testKubeToken},
		{"list-missing-items", "/api/v1/nodes", 200, `{"kind":"PartialObjectMetadataList","apiVersion":"meta.k8s.io/v1"}`},
		{"list-over-limit", "/api/v1/pods", 200, strings.Replace(testCoreList, "null", "[{},{}]", 1)},
		{"oversize", selfIdentityPath, 200, testUserInfo + strings.Repeat(" ", clusterResponseLimit)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var failed atomic.Bool
			origin, ca := fixtureKubeAPI(t, func(w http.ResponseWriter, r *http.Request) bool {
				if failed.Load() {
					t.Error("必需探测失败后仍然调用上游")
				}
				if r.URL.Path != tc.path {
					return false
				}
				failed.Store(true)
				w.Header().Set("Warning", testKubeToken)
				w.WriteHeader(tc.code)
				_, _ = io.WriteString(w, tc.body)
				return true
			})
			c, check := fixtureClusterNetwork(t, "127.0.0.1/32").connect(t.Context(), origin, connectionSecret{Token: testKubeToken, CA: ca})
			if c != nil || check.Ready || check.Message == "" || check.Identity != "" ||
				check.Version != "" || check.MetricsVersion != "" || strings.Contains(check.Message, testKubeToken) {
				t.Fatal("必需探测失败后返回了客户端、集群身份或不安全的诊断")
			}
		})
	}
}

func TestKubeConnectionMetricsDegradesIndependently(t *testing.T) {
	tests := []struct {
		name, want, problem string
	}{
		{"beta-only", "v1beta1", ""},
		{"incomplete-v1", "v1beta1", ""},
		{"both-missing", "", "未提供"},
		{"discovery-denied", "", "发现失败"},
		{"node-list-denied", "", "nodes"},
		{"pod-list-denied", "", "pods"},
		{"evaluation-error", "", "验证"},
		{"contradiction", "", "权限"},
		{"review-forbidden", "", "权限"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			origin, ca := fixtureKubeAPI(t, func(w http.ResponseWriter, r *http.Request) bool {
				switch {
				case strings.HasPrefix(r.URL.Path, "/apis/metrics.k8s.io/"):
					if tc.name == "both-missing" || tc.name == "beta-only" && strings.HasSuffix(r.URL.Path, "/v1") {
						http.NotFound(w, r)
						return true
					}
					if tc.name == "incomplete-v1" && strings.HasSuffix(r.URL.Path, "/v1") {
						_, _ = fmt.Fprintf(w, strings.Replace(testMetricAPI, `"namespaced":true`, `"namespaced":false`, 1), "v1")
						return true
					}
					if tc.name == "discovery-denied" {
						http.Error(w, testKubeToken, 403)
						return true
					}
				case r.URL.Path == selfAccessPath:
					var obj authorizationv1.SelfSubjectAccessReview
					if json.NewDecoder(r.Body).Decode(&obj) != nil || obj.Spec.ResourceAttributes == nil {
						t.Error("缺少 Metrics 权限复核")
						return true
					}
					resource := obj.Spec.ResourceAttributes.Resource
					response := testAccess
					switch {
					case tc.name == "review-forbidden":
						http.Error(w, testKubeToken, 403)
						return true
					case tc.name == "node-list-denied" && resource == "nodes", tc.name == "pod-list-denied" && resource == "pods":
						response = strings.Replace(response, `"allowed":true`, `"allowed":false,"reason":"`+testKubeToken+`"`, 1)
					case tc.name == "evaluation-error":
						response = strings.Replace(response, `"allowed":true`, `"allowed":true,"evaluationError":"`+testKubeToken+`"`, 1)
					case tc.name == "contradiction":
						response = strings.Replace(response, `"allowed":true`, `"allowed":true,"denied":true`, 1)
					}
					_, _ = io.WriteString(w, response)
					return true
				}
				return false
			})
			c, check := fixtureClusterNetwork(t, "127.0.0.1/32").connect(t.Context(), origin, connectionSecret{Token: testKubeToken, CA: ca})
			defer c.close()
			if c == nil || !check.Ready || check.Identity != testKubeUID || check.MetricsVersion != tc.want ||
				(tc.want != "" && check.Message != "") || !strings.Contains(check.Message, tc.problem) ||
				strings.Contains(check.Message, "集群已连接") || strings.Contains(fmt.Sprint(check), testKubeToken) {
				t.Fatal("Metrics 发现、单项权限降级或诊断处理错误")
			}
		})
	}
}

func TestKubeConnectionTrustAndRedirect(t *testing.T) {
	var logs bytes.Buffer
	oldLog := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(oldLog)
	var redirects, authorizedRequests atomic.Int32
	redirect, _ := fixtureKubeTLS(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { redirects.Add(1) }))
	origin, ca := fixtureKubeAPI(t, func(w http.ResponseWriter, r *http.Request) bool {
		authorizedRequests.Add(1)
		w.Header().Set("Warning", testKubeToken)
		http.Redirect(w, r, redirect+"/?echo="+testKubeToken, http.StatusTemporaryRedirect)
		return true
	})
	n := fixtureClusterNetwork(t, "127.0.0.1/32")
	u, _ := url.Parse(origin)
	n.lookup = func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	for _, tc := range []struct {
		origin, token, ca, want string
		n                       clusterNetwork
	}{
		{origin, testKubeToken, ca, "重定向", n},
		{"https://" + net.JoinHostPort("wrong.invalid", u.Port()), testKubeToken, ca, "TLS", n},
		{origin, testKubeToken, "", "TLS", n},
		{origin, testKubeToken, testKubeToken, "CA", n},
		{origin, testKubeToken + "\r\n", ca, "令牌", n},
		{origin, "", ca, "令牌", n},
		{origin, testKubeToken, ca, "管理网段", fixtureClusterNetwork(t, "")},
	} {
		c, check := tc.n.connect(t.Context(), tc.origin, connectionSecret{Token: tc.token, CA: tc.ca})
		if c != nil || check.Ready || !strings.Contains(check.Message, tc.want) || strings.Contains(check.Message, testKubeToken) {
			t.Errorf("未安全处理 %s", tc.want)
		}
	}
	if authorizedRequests.Load() != 1 || redirects.Load() != 0 || strings.Contains(logs.String(), testKubeToken) {
		t.Fatal("请求或日志越过 TLS、重定向或凭据边界")
	}
}

func TestKubeConnectionClose(t *testing.T) {
	(*clusterClient)(nil).close()
	zero := new(clusterClient)
	zero.close()
	zero.close()
	entered := make(chan struct{})
	disconnected := make(chan struct{})
	var pause atomic.Bool
	origin, ca := fixtureKubeAPI(t, func(w http.ResponseWriter, r *http.Request) bool {
		if !pause.Load() {
			return false
		}
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		close(entered)
		<-r.Context().Done()
		close(disconnected)
		return true
	})
	caller, done := context.WithCancel(t.Context())
	c, check := fixtureClusterNetwork(t, "127.0.0.1/32").connect(caller, origin, connectionSecret{Token: testKubeToken, CA: ca})
	done()
	if c == nil || !check.Ready {
		t.Fatal("连接未就绪")
	}
	var version struct{ GitVersion string }
	if err := c.request(t.Context(), http.MethodGet, "/version", clusterJSON, nil, &version); err != nil {
		t.Fatal("登记请求结束后，客户端不应失效")
	}
	pause.Store(true)
	result := make(chan error, 1)
	go func() { result <- c.request(t.Context(), http.MethodGet, "/version", clusterJSON, nil, &version) }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		c.close()
		t.Fatal("未开始在途请求")
	}
	c.close()
	c.close()
	select {
	case err := <-result:
		if !errors.Is(err, errClusterClosed) {
			t.Fatalf("关闭客户端后的在途请求结果 %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("关闭客户端未取消正在读取的响应")
	}
	select {
	case <-disconnected:
	case <-time.After(time.Second):
		t.Fatal("上游连接仍处于活动状态")
	}
	if err := c.request(t.Context(), http.MethodGet, "/version", clusterJSON, nil, &version); !errors.Is(err, errClusterClosed) {
		t.Fatal("关闭后的客户端仍能接受请求")
	}
}

func TestKubeConnectionOptionalDeadline(t *testing.T) {
	origin, ca := fixtureKubeAPI(t, func(_ http.ResponseWriter, r *http.Request) bool {
		if strings.HasPrefix(r.URL.Path, "/apis/metrics.k8s.io/") {
			<-r.Context().Done()
			return true
		}
		return false
	})
	n := fixtureClusterNetwork(t, "127.0.0.1/32")
	start := time.Now()
	c, check := n.connect(t.Context(), origin, connectionSecret{Token: testKubeToken, CA: ca})
	defer c.close()
	if c == nil || !check.Ready || check.Identity != testKubeUID || check.MetricsVersion != "" ||
		!strings.Contains(check.Message, "超时") || time.Since(start) > clusterMetricsTimeout+2*time.Second {
		t.Fatal("可选探测超时影响了基础连接或超出预算")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	canceled, check := n.connect(ctx, origin, connectionSecret{Token: testKubeToken, CA: ca})
	if canceled != nil || check.Ready || check.Identity != "" {
		t.Fatal("登记调用者取消后仍返回了可用客户端")
	}
}
