package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/time/rate"
)

const (
	sensitiveTestRoot   = "/api/inspection/clusters/11/namespaces/orders/"
	sensitiveTestSecret = sensitiveTestRoot + "secrets/database"
	sensitiveTestLogs   = sensitiveTestRoot + "pods/worker/logs?uid=pod-one&container=app"
	sensitiveTestScope  = "/api/groups/3/scopes/11"
	testPodPath         = "/api/v1/namespaces/orders/pods/worker"
	testSecretPath      = "/api/v1/namespaces/orders/secrets/database"
)

// 使用真实 TLS、登记客户端、HTTP 路由、会话、授权变更与 SQLite 审计。只替代 Kubernetes API。
type sensitiveFixture struct {
	db       *sql.DB
	dir      string
	app      *httptest.Server
	service  *inspection
	admin    []byte
	member   []byte
	identity atomic.Value
}

func newSensitiveFixture(t *testing.T, kube http.HandlerFunc) *sensitiveFixture {
	t.Helper()
	f := &sensitiveFixture{dir: t.TempDir()}
	f.identity.Store(testKubeUID)
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer "+testKubeToken {
			t.Error("未通过登记客户端发送具名 GET")
			w.WriteHeader(403)
			return
		}
		if r.URL.Path == kubeSystemPath {
			w.Header().Set("Content-Type", clusterJSON)
			_ = json.NewEncoder(w).Encode(map[string]any{"apiVersion": "v1", "kind": "Namespace",
				"metadata": map[string]string{"name": "kube-system", "uid": f.identity.Load().(string)}})
			return
		}
		kube(w, r)
	}))
	t.Cleanup(upstream.Close)
	db, err := openStore(t.Context(), f.dir)
	if err != nil {
		t.Fatal("无法准备隔离数据库", err)
	}
	f.db = db
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec(`INSERT INTO accounts(id,username,password_hash,is_admin) VALUES (1,'admin','unused',1),(9,'reader','unused',0);
		INSERT INTO user_groups VALUES(3,'orders'); INSERT INTO group_members VALUES(3,9);
		INSERT INTO clusters(id,name,endpoint,status,version,metrics_version,message,checked_at,revision,cluster_uid,credential_version)
		VALUES(11,'fixture',?,'connected','','','','',1,?,1);
		INSERT INTO group_scopes(group_id,cluster_id,namespace,active) VALUES(3,11,'orders',1);`, upstream.URL, testKubeUID)
	if err != nil {
		t.Fatal("无法准备隔离授权关系", err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	f.admin, err = issueSession(t.Context(), tx, 1)
	if err == nil {
		f.member, err = issueSession(t.Context(), tx, 9)
	}
	if err != nil || tx.Commit() != nil {
		t.Fatal("无法创建测试会话")
	}
	network, err := parseClusterNetwork("127.0.0.0/8")
	if err != nil {
		t.Fatal(err)
	}
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: upstream.Certificate().Raw})
	client, err := network.newClient(upstream.URL, connectionSecret{CA: string(ca), Token: testKubeToken})
	if err != nil {
		t.Fatal("无法创建测试集群的 TLS 客户端")
	}
	// 各断言独立于连接探测器的令牌桶恢复速度。
	client.limiter = rate.NewLimiter(rate.Inf, 1)
	t.Cleanup(client.close)
	auth := newAuthService(db, "")
	f.service = newInspection(t.Context(), auth)
	f.service.clusters[11] = &inspectionCluster{client: client, identity: testKubeUID}
	t.Cleanup(f.service.close)
	mux := http.NewServeMux()
	auth.register(mux)
	auth.registerIdentityAdmin(mux)
	f.service.registerSensitive(mux)
	f.app = httptest.NewTLSServer(mux)
	t.Cleanup(f.app.Close)
	return f
}

func (f *sensitiveFixture) request(ctx context.Context, token []byte, method, path, body string) *http.Request {
	req, _ := http.NewRequestWithContext(ctx, method, f.app.URL+path, strings.NewReader(body))
	req.Header.Set("Content-Type", clusterJSON)
	req.Header.Set("Origin", f.app.URL)
	if token != nil {
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: base64.RawURLEncoding.EncodeToString(token)})
		req.Header.Set("X-CSRF-Token", csrfToken(token))
	}
	return req
}

func (f *sensitiveFixture) do(t *testing.T, req *http.Request, want int) *http.Response {
	t.Helper()
	resp, err := f.app.Client().Do(req)
	if err != nil {
		t.Fatal("HTTP 请求失败", err)
	}
	if resp.StatusCode != want || resp.Header.Get("Cache-Control") != "no-store" {
		resp.Body.Close()
		t.Fatalf("响应状态为 %d，预期 %d，或缺少 no-store", resp.StatusCode, want)
	}
	return resp
}

func sensitiveBody(t *testing.T, resp *http.Response) []byte {
	t.Helper()
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal("响应读取未完成")
	}
	return data
}

func sensitiveMarker() []byte {
	return []byte("fixture-" + base64.RawURLEncoding.EncodeToString(randomToken()))
}

func writeTestSecret(w http.ResponseWriter, data map[string][]byte, annotation []byte) {
	w.Header().Set("Content-Type", clusterJSON)
	_ = json.NewEncoder(w).Encode(map[string]any{"apiVersion": "v1", "kind": "Secret",
		"metadata": map[string]any{"name": "database", "namespace": "orders", "uid": "secret-1",
			"annotations": map[string]string{"fixture": string(annotation)}}, "data": data})
}

func writeTestLogPod(w http.ResponseWriter, uid string) {
	w.Header().Set("Content-Type", clusterJSON)
	_ = json.NewEncoder(w).Encode(map[string]any{"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]string{"name": "worker", "namespace": "orders", "uid": uid},
		"spec": map[string]any{"containers": []logContainer{{"app"}, {"quiet"}},
			"initContainers": []logContainer{{"init"}}, "ephemeralContainers": []logContainer{{"debug"}}},
		"status": map[string]any{"containerStatuses": []logContainerStatus{{Name: "app", RestartCount: 2}, {Name: "quiet"}}}})
}

func TestSensitiveSecretFreshSingleKeyAndAudit(t *testing.T) {
	first, second, sibling, annotation := sensitiveMarker(), sensitiveMarker(), sensitiveMarker(), sensitiveMarker()
	var runtimeLog bytes.Buffer
	priorLog := log.Writer()
	log.SetOutput(&runtimeLog)
	t.Cleanup(func() {
		log.SetOutput(priorLog)
		for _, private := range [][]byte{first, second, sibling, annotation} {
			if bytes.Contains(runtimeLog.Bytes(), private) || bytes.Contains(runtimeLog.Bytes(), []byte(base64.StdEncoding.EncodeToString(private))) {
				t.Error("服务端运行日志包含 Secret 测试标记")
			}
		}
	})
	var reads atomic.Int32
	var revision atomic.Int32
	var failUpstream atomic.Bool
	f := newSensitiveFixture(t, func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != testSecretPath || req.URL.RawQuery != "" {
			t.Error("读取了指定 Secret 以外的资源")
			w.WriteHeader(404)
			return
		}
		reads.Add(1)
		if failUpstream.Load() {
			w.WriteHeader(403)
			_, _ = w.Write(annotation)
			return
		}
		value := first
		if revision.Load() > 0 {
			value = second
		}
		writeTestSecret(w, map[string][]byte{"password": value, "sibling": sibling, "empty": {}}, annotation)
	})
	call := func(method, path, body string, want int) []byte {
		t.Helper()
		return sensitiveBody(t, f.do(t, f.request(t.Context(), f.member, method, path, body), want))
	}
	reveal := sensitiveTestSecret + "/reveal"
	confirmed := `{"key":"password","confirm":true}`
	_ = sensitiveBody(t, f.do(t, f.request(t.Context(), nil, "GET", sensitiveTestSecret, ""), 401))
	otherNS := strings.Replace(sensitiveTestSecret, "/orders/", "/private/", 1)
	call("GET", otherNS, "", 404)
	call("POST", otherNS+"/reveal", confirmed, 404)
	for _, body := range []string{`{"key":"password"}`, `{"key":"password","confirm":false}`,
		`{"keys":["password","sibling"],"confirm":true}`, `{"key":"*","confirm":true}`} {
		call("POST", reveal, body, 400)
	}
	for _, header := range []string{"Origin", "X-CSRF-Token"} {
		req := f.request(t.Context(), f.member, "POST", reveal, confirmed)
		req.Header.Del(header)
		_ = sensitiveBody(t, f.do(t, req, 403))
	}
	if reads.Load() != 0 {
		t.Fatal("未经确认、来源验证或授权已触达 Secret")
	}
	keys := call("GET", sensitiveTestSecret, "", 200)
	if strings.TrimSpace(string(keys)) != `{"keys":["empty","password","sibling"]}` {
		t.Fatal("详情必须只返回已排序的键名")
	}
	for i, want := range [][]byte{first, second} {
		revision.Store(int32(i))
		resp := f.do(t, f.request(t.Context(), f.member, "POST", reveal, confirmed), 200)
		if resp.Header.Get("Content-Type") != "application/octet-stream" || !bytes.Equal(sensitiveBody(t, resp), want) {
			t.Fatal("单键响应内容或类型错误")
		}
	}
	if len(call("POST", reveal, `{"key":"empty","confirm":true}`, 200)) != 0 || reads.Load() != 4 {
		t.Fatal("空值读取或逐次实时 GET 错误")
	}
	call("POST", reveal, `{"key":"gone","confirm":true}`, 404)
	failUpstream.Store(true)
	if reply := call("POST", reveal, confirmed, 403); bytes.Contains(reply, annotation) {
		t.Fatal("上游错误回显了敏感数据")
	}
	failUpstream.Store(false)
	_, err := f.db.Exec(`CREATE TRIGGER fail_sensitive_audit BEFORE INSERT ON audit_events
		WHEN NEW.action='secret_reveal' AND NEW.outcome='success' BEGIN SELECT RAISE(ABORT,'fixture'); END;`)
	if err != nil {
		t.Fatal(err)
	}
	if reply := call("POST", reveal, confirmed, 503); bytes.Contains(reply, second) {
		t.Fatal("审计失败时仍发送了键值")
	}
	identityCount(t, f.db, 3, `SELECT COUNT(*) FROM audit_events WHERE actor_id=9 AND target_id=11 AND action='secret_reveal' AND outcome='success'`)
	identityCount(t, f.db, 1, `SELECT EXISTS(SELECT 1 FROM audit_events WHERE actor_id=9 AND target_id=11 AND action='secret_reveal' AND outcome='denied')`)
	for _, resource := range inspectionResources {
		if resource.kind == "Secret" {
			t.Fatal("共享巡检索引包含 Secret")
		}
	}
	files, err := os.ReadDir(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		stored, err := os.ReadFile(filepath.Join(f.dir, file.Name()))
		if err != nil {
			t.Fatal("无法核验测试数据目录")
		}
		for _, private := range [][]byte{first, second, sibling, annotation} {
			if bytes.Contains(stored, private) || bytes.Contains(stored, []byte(base64.StdEncoding.EncodeToString(private))) {
				t.Fatal("数据库或运行文件保留了 Secret 测试标记")
			}
		}
	}
}

func TestSensitiveSecretBinaryAtKubernetesLimit(t *testing.T) {
	binary := bytes.Repeat([]byte{0, 0xff, '\n', 0xfe}, (1<<20)/4)
	f := newSensitiveFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != testSecretPath {
			t.Error("二进制读取访问了其他对象")
			w.WriteHeader(404)
			return
		}
		writeTestSecret(w, map[string][]byte{"cert": binary}, nil)
	})
	req := f.request(t.Context(), f.member, "POST", sensitiveTestSecret+"/reveal", `{"key":"cert","confirm":true}`)
	if !bytes.Equal(sensitiveBody(t, f.do(t, req, 200)), binary) {
		t.Fatal("达到 Kubernetes 大小上限的二进制值读取不完整")
	}
}

func TestSensitivePendingSecretRechecksIdentityAndAccess(t *testing.T) {
	for _, change := range []string{"identity", "revocation", "generation"} {
		t.Run(change, func(t *testing.T) {
			entered := make(chan struct{})
			release := make(chan struct{})
			value := sensitiveMarker()
			f := newSensitiveFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != testSecretPath {
					t.Error("非预期上游请求")
					w.WriteHeader(404)
					return
				}
				close(entered)
				select {
				case <-release:
					writeTestSecret(w, map[string][]byte{"one": value}, nil)
				case <-r.Context().Done():
				}
			})
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			result := make(chan *http.Response, 1)
			go func() {
				resp, _ := f.app.Client().Do(f.request(ctx, f.member, "POST", sensitiveTestSecret+"/reveal", `{"key":"one","confirm":true}`))
				result <- resp
			}()
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal("单键请求未到达测试上游")
			}
			switch change {
			case "revocation":
				_ = sensitiveBody(t, f.do(t, f.request(ctx, f.admin, "DELETE", sensitiveTestScope, `{"scope":"namespace","namespace":"orders"}`), 204))
			case "identity":
				f.identity.Store("replacement-cluster")
			case "generation":
				f.service.mu.Lock()
				f.service.clusters[11] = &inspectionCluster{identity: testKubeUID}
				f.service.mu.Unlock()
			}
			close(release)
			resp := <-result
			if resp == nil {
				t.Fatal("未收到敏感请求终止响应")
			}
			if resp.StatusCode < 400 || bytes.Contains(sensitiveBody(t, resp), value) {
				t.Fatal("读取期间身份、授权或客户端代次变化后仍返回了值")
			}
			identityCount(t, f.db, 0, `SELECT COUNT(*) FROM audit_events WHERE action='secret_reveal' AND outcome='success'`)
		})
	}
}

func TestSensitiveLogSelectionUIDAndBounds(t *testing.T) {
	current, previous, diagnostic := sensitiveMarker(), sensitiveMarker(), sensitiveMarker()
	var uid atomic.Value
	uid.Store("pod-one")
	var mode atomic.Value
	mode.Store("normal")
	var logReads atomic.Int32
	f := newSensitiveFixture(t, func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case testPodPath:
			writeTestLogPod(w, uid.Load().(string))
		case testPodPath + "/log":
			logReads.Add(1)
			q := req.URL.Query()
			if q.Get("tailLines") != "500" || q.Get("limitBytes") != "262144" || q.Get("follow") != "false" ||
				!slices.Contains([]string{"init", "debug", "app"}, q.Get("container")) {
				t.Error("上游容器或日志限额参数错误")
			}
			// K3s 在转交 kubelet 前先协商 API 响应格式，只有 text/plain 时返回 406。
			if req.Header.Get("Accept") == "text/plain" {
				w.Header().Set("Content-Type", clusterJSON)
				w.WriteHeader(http.StatusNotAcceptable)
				return
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			switch mode.Load().(string) {
			case "json":
				w.Header().Set("Content-Type", clusterJSON)
				_ = json.NewEncoder(w).Encode(map[string]string{"kind": "Status", "message": string(diagnostic)})
			case "replace":
				uid.Store("pod-two")
				_, _ = w.Write(diagnostic)
			case "rotated":
				w.WriteHeader(400)
				_, _ = w.Write(diagnostic)
			case "oversize":
				_, _ = w.Write(bytes.Repeat([]byte("z"), sensitiveLogBytes+1024))
			default:
				if q.Get("previous") == "true" {
					_, _ = w.Write(previous)
				} else {
					_, _ = w.Write(current)
				}
			}
		default:
			t.Error("日志查询访问了非预期路径")
			w.WriteHeader(404)
		}
	})
	call := func(path string, want int) []byte {
		t.Helper()
		return sensitiveBody(t, f.do(t, f.request(t.Context(), f.member, "GET", path, ""), want))
	}
	frames := func(path string) ([]byte, string) {
		t.Helper()
		dec := json.NewDecoder(bytes.NewReader(call(path, 200)))
		var data []byte
		var frame sensitiveLogFrame
		if dec.Decode(&frame) != nil || frame.Type != "open" {
			t.Fatal("缺少日志流开始帧")
		}
		for {
			frame = sensitiveLogFrame{}
			if dec.Decode(&frame) != nil {
				t.Fatal("日志流意外中断")
			}
			switch frame.Type {
			case "end":
				return data, frame.Reason
			case "data":
				data = append(data, frame.Data...)
			default:
				t.Fatal("出现未知帧类型")
			}
		}
	}
	_ = sensitiveBody(t, f.do(t, f.request(t.Context(), nil, "GET", sensitiveTestLogs, ""), 401))
	call(strings.Replace(sensitiveTestLogs, "/orders/", "/private/", 1), 404)
	call(strings.Replace(sensitiveTestLogs, "uid=pod-one", "uid=pod-zero", 1), 409)
	call(sensitiveTestLogs+"&container=extra", 400)
	call(sensitiveTestLogs+"&previous=true&follow=true", 400)
	call(strings.Replace(sensitiveTestLogs, "container=app", "container=missing", 1), 404)
	never := call(strings.Replace(sensitiveTestLogs, "container=app", "container=quiet", 1)+"&previous=true", 409)
	if !strings.Contains(string(never), "尚无重启记录") || logReads.Load() != 0 {
		t.Fatal("无上一次实例时应解释原因，且不得读取上游日志")
	}
	for _, c := range []string{"app", "init", "debug"} {
		got, end := frames(strings.Replace(sensitiveTestLogs, "container=app", "container="+c, 1))
		if !bytes.Equal(got, current) || end != "eof" {
			t.Fatal("选定容器的当前日志错误")
		}
	}
	if got, end := frames(sensitiveTestLogs + "&previous=true"); !bytes.Equal(got, previous) || end != "eof" {
		t.Fatal("上一次实例未读取 previous 日志")
	}
	mode.Store("json")
	if reply := call(sensitiveTestLogs+"&previous=true", 502); bytes.Contains(reply, diagnostic) {
		t.Fatal("上游的 JSON 成功响应不得作为日志下发")
	}
	mode.Store("rotated")
	if reply := call(sensitiveTestLogs+"&previous=true", 410); !strings.Contains(string(reply), "轮转") || bytes.Contains(reply, diagnostic) {
		t.Fatal("上一次日志缺失时应返回脱敏的可解释原因")
	}
	mode.Store("oversize")
	if got, end := frames(sensitiveTestLogs); len(got) != sensitiveLogBytes || end != "size_limit" {
		t.Fatal("上游忽略 limitBytes 时未在本地截断")
	}
	mode.Store("replace")
	if reply := call(sensitiveTestLogs, 409); bytes.Contains(reply, diagnostic) || bytes.Contains(reply, []byte(base64.StdEncoding.EncodeToString(diagnostic))) {
		t.Fatal("请求 pods/log 期间同名重建，返回了新实例日志")
	}
}

func TestSensitiveLogStreamRevocation(t *testing.T) {
	for _, change := range []string{"scope_idle", "overlapping_grants", "member_pending_chunk", "disable", "logout", "expiry", "pod_recreated"} {
		t.Run(change, func(t *testing.T) {
			first, later := sensitiveMarker(), sensitiveMarker()
			var holdPod atomic.Bool
			var replaced atomic.Bool
			checking := make(chan struct{}, 1)
			continuePod := make(chan struct{})
			sendLater := make(chan struct{})
			stopped := make(chan struct{})
			f := newSensitiveFixture(t, func(w http.ResponseWriter, req *http.Request) {
				switch req.URL.Path {
				case testPodPath:
					if holdPod.Load() {
						select {
						case checking <- struct{}{}:
						default:
						}
						select {
						case <-req.Context().Done():
							return
						case <-continuePod:
						}
					}
					uid := "pod-one"
					if replaced.Load() {
						uid = "new-worker"
					}
					writeTestLogPod(w, uid)
				case testPodPath + "/log":
					defer close(stopped)
					if req.URL.Query().Get("follow") != "true" {
						t.Error("持续读取未使用上游 follow")
					}
					w.Header().Set("Content-Type", "text/plain")
					w.Write(first)
					w.(http.Flusher).Flush()
					select {
					case <-sendLater:
						w.Write(later)
						w.(http.Flusher).Flush()
						<-req.Context().Done()
					case <-req.Context().Done():
					}
				default:
					t.Error("非预期集群请求")
					w.WriteHeader(404)
				}
			})
			ctx, cancel := context.WithTimeout(t.Context(), 7*time.Second)
			defer cancel()
			resp := f.do(t, f.request(ctx, f.member, "GET", sensitiveTestLogs+"&follow=true", ""), 200)
			defer resp.Body.Close()
			dec := json.NewDecoder(resp.Body)
			var open, data sensitiveLogFrame
			if dec.Decode(&open) != nil || open.Type != "open" || dec.Decode(&data) != nil ||
				data.Type != "data" || !bytes.Equal(data.Data, first) {
				t.Fatal("持续读取未交付首块")
			}
			if change == "member_pending_chunk" || change == "pod_recreated" {
				holdPod.Store(true)
				close(sendLater)
				select {
				case <-checking: // 后一块已来自上游，正等待身份及 Pod 的最终复核。
				case <-ctx.Done():
					t.Fatal("未开始后续块校验")
				}
			}
			wantReason := "access_changed"
			switch change {
			case "scope_idle":
				_ = sensitiveBody(t, f.do(t, f.request(ctx, f.admin, "DELETE", sensitiveTestScope, `{"scope":"namespace","namespace":"orders"}`), 204))
			case "overlapping_grants":
				_, err := f.db.Exec(`INSERT INTO user_groups VALUES(4,'overlap'); INSERT INTO group_members VALUES(4,9);
					INSERT INTO group_scopes(group_id,cluster_id,namespace,active) VALUES(4,11,'orders',1)`)
				if err != nil {
					t.Fatal(err)
				}
				const body = `{"scope":"namespace","namespace":"orders"}`
				_ = sensitiveBody(t, f.do(t, f.request(ctx, f.admin, "DELETE", sensitiveTestScope, body), 204))
				close(sendLater)
				var next sensitiveLogFrame
				if dec.Decode(&next) != nil || next.Type != "data" || !bytes.Equal(next.Data, later) {
					t.Fatal("撤回重叠授权中的一项中断了仍具权限的日志流")
				}
				_ = sensitiveBody(t, f.do(t, f.request(ctx, f.admin, "DELETE", "/api/groups/4/scopes/11", body), 204))
			case "member_pending_chunk":
				_ = sensitiveBody(t, f.do(t, f.request(ctx, f.admin, "DELETE", "/api/groups/3/members/9", "{}"), 204))
				close(continuePod)
			case "disable":
				_ = sensitiveBody(t, f.do(t, f.request(ctx, f.admin, "POST", "/api/accounts/9/disable", "{}"), 204))
				wantReason = "session_expired"
			case "logout":
				_ = sensitiveBody(t, f.do(t, f.request(ctx, f.member, "POST", "/api/auth/logout", "{}"), 204))
				wantReason = "session_expired"
			case "expiry":
				if _, err := f.db.Exec(`UPDATE auth_sessions SET expires_at=0 WHERE account_id=9`); err != nil {
					t.Fatal(err)
				}
				wantReason = "session_expired"
			case "pod_recreated":
				replaced.Store(true)
				close(continuePod)
				wantReason = "pod_changed"
			}
			limit := 850 * time.Millisecond
			if change == "expiry" {
				limit = 2500 * time.Millisecond
			}
			select {
			case <-stopped:
			case <-time.After(limit):
				t.Fatal("上游持续连接未及时关闭")
			}
			var end sensitiveLogFrame
			if dec.Decode(&end) != nil || end.Type != "end" || len(end.Data) != 0 {
				t.Fatal("授权或实例变化后仍下发内容，或缺少终止帧")
			}
			if end.Reason != wantReason {
				t.Errorf("终止原因 %q，预期 %q", end.Reason, wantReason)
			}
			if dec.Decode(&end) != io.EOF {
				t.Fatal("终止帧后仍有数据")
			}
		})
	}
}

func TestSensitiveLogAdmissionAndCallerCancellation(t *testing.T) {
	stopped := make(chan struct{}, sensitiveLogPerCluster+1)
	f := newSensitiveFixture(t, func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == testPodPath {
			writeTestLogPod(w, "pod-one")
			return
		}
		if req.URL.Path != testPodPath+"/log" {
			t.Error("非预期集群请求")
			w.WriteHeader(404)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		<-req.Context().Done()
		stopped <- struct{}{}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	open := func(c context.Context, want int) *http.Response {
		t.Helper()
		return f.do(t, f.request(c, f.member, "GET", sensitiveTestLogs+"&follow=true", ""), want)
	}
	firstCtx, stopFirst := context.WithCancel(ctx)
	defer stopFirst()
	first := open(firstCtx, 200)
	defer first.Body.Close()
	for i := 1; i < sensitiveLogPerCluster; i++ {
		resp := open(ctx, 200)
		defer resp.Body.Close()
	}
	_ = sensitiveBody(t, open(ctx, 429))
	stopFirst()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("浏览器取消没有传递到上游日志请求")
	}
	// 上游关闭的同时，处理器还需释放并发名额。
	for {
		resp, err := f.app.Client().Do(f.request(ctx, f.member, "GET", sensitiveTestLogs+"&follow=true", ""))
		if err != nil {
			t.Fatal("未能重新取得并发名额")
		}
		resp.Body.Close()
		if resp.StatusCode == 200 {
			break
		}
		if resp.StatusCode != 429 {
			t.Fatal("取消后的并发状态错误")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestSensitiveLogDeadlineClosesIdleUpstream(t *testing.T) {
	stopped := make(chan struct{})
	f := newSensitiveFixture(t, func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == testPodPath {
			writeTestLogPod(w, "pod-one")
			return
		}
		if req.URL.Path != testPodPath+"/log" {
			t.Error("非预期集群请求")
			w.WriteHeader(404)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		w.(http.Flusher).Flush()
		<-req.Context().Done()
		close(stopped)
	})
	// 使用比默认 30 秒更短的请求截止时间，验证同一 HTTP 处理器对静默上游的超时与终止协议。
	ctx, cancel := context.WithTimeout(t.Context(), 650*time.Millisecond)
	defer cancel()
	req := f.request(ctx, f.member, "GET", sensitiveTestLogs+"&follow=true", "")
	w := httptest.NewRecorder()
	f.app.Config.Handler.ServeHTTP(w, req)
	var open, end sensitiveLogFrame
	dec := json.NewDecoder(w.Body)
	if w.Code != 200 || dec.Decode(&open) != nil || open.Type != "open" || dec.Decode(&end) != nil || end.Reason != "time_limit" {
		t.Fatal("静默日志流未回报时限终止")
	}
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("日志时限到达后仍占用上游连接")
	}
}

func TestSensitiveDeliveryUsesGenerationBeforeDB(t *testing.T) {
	f := newSensitiveFixture(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("本地授权核验意外发出了集群请求")
		w.WriteHeader(404)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	r := &sensitiveRead{service: f.service, token: f.member, client: f.service.clusters[11].client,
		identity: testKubeUID, clusterID: 11, namespace: "orders", ctx: ctx}
	conn, err := f.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	before := f.db.Stats().WaitCount
	done := make(chan error, 1)
	go func() { done <- r.deliver(httptest.NewRecorder(), "", func() error { return nil }) }()
	for f.db.Stats().WaitCount == before && ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	if ctx.Err() != nil {
		t.Fatal("未到达最终下发等待点")
	}
	if f.service.mu.TryLock() {
		f.service.mu.Unlock()
		t.Fatal("等待数据库时尚未持有代次读锁，可能与指标存批和轮换形成死锁")
	}
	conn.Close()
	if err := <-done; err != nil {
		t.Fatal("解除数据库阻塞后下发失败")
	}
}
