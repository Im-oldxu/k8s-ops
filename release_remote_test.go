package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"golang.org/x/time/rate"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	kubejson "sigs.k8s.io/json"
)

type releaseWireResource struct {
	kind, version, plural string
	scoped                bool
}

var releaseWireResources = []releaseWireResource{
	{"Service", "v1", "services", true}, {"ConfigMap", "v1", "configmaps", true}, {"Secret", "v1", "secrets", true},
	{"PersistentVolumeClaim", "v1", "persistentvolumeclaims", true}, {"PersistentVolume", "v1", "persistentvolumes", false},
	{"Deployment", "apps/v1", "deployments", true}, {"StatefulSet", "apps/v1", "statefulsets", true},
	{"DaemonSet", "apps/v1", "daemonsets", true}, {"Job", "batch/v1", "jobs", true}, {"CronJob", "batch/v1", "cronjobs", true},
	{"Ingress", "networking.k8s.io/v1", "ingresses", true}, {"NetworkPolicy", "networking.k8s.io/v1", "networkpolicies", true},
	{"IngressClass", "networking.k8s.io/v1", "ingressclasses", false}, {"StorageClass", "storage.k8s.io/v1", "storageclasses", false},
}

func remoteFixture(t *testing.T, handle http.HandlerFunc) *clusterClient {
	t.Helper()
	host, ca := fixtureKubeTLS(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", clusterJSON)
		handle(w, r)
	}))
	c, err := fixtureClusterNetwork(t, "127.0.0.1/32").newClient(host, connectionSecret{Token: testKubeToken, CA: ca})
	if err != nil {
		t.Fatal(err)
	}
	c.limiter = rate.NewLimiter(rate.Inf, 100)
	t.Cleanup(c.close)
	return c
}

func remoteFixtureJSON(t *testing.T, w http.ResponseWriter, obj any) {
	t.Helper()
	if err := json.NewEncoder(w).Encode(obj); err != nil {
		t.Error(err)
	}
}

func remoteFixtureBody(t *testing.T, r *http.Request) map[string]any {
	t.Helper()
	var obj map[string]any
	data, err := io.ReadAll(r.Body)
	if err != nil || kubejson.UnmarshalCaseSensitivePreserveInts(data, &obj) != nil || obj == nil {
		t.Error("未收到对象请求体")
	}
	return obj
}

func remoteFixtureDiscovery(t *testing.T, w http.ResponseWriter, r *http.Request) bool {
	t.Helper()
	if r.Method != http.MethodGet {
		return false
	}
	var version string
	var entries []map[string]any
	for _, info := range releaseWireResources {
		path := "/apis/" + info.version
		if info.version == "v1" {
			path = "/api/v1"
		}
		if r.URL.Path != path {
			continue
		}
		version = info.version
		entries = append(entries, map[string]any{"name": info.plural, "kind": info.kind, "namespaced": info.scoped, "verbs": []string{"get", "patch", "create"}})
	}
	if version == "" {
		return false
	}
	if version == "apps/v1" {
		entries = append(entries, map[string]any{"name": "replicasets", "kind": "ReplicaSet", "namespaced": true, "verbs": []string{"list"}})
	}
	out := map[string]any{"kind": "APIResourceList", "groupVersion": version, "resources": entries}
	if version != "v1" { // 1.37.0 的 /api/v1 省略 apiVersion。
		out["apiVersion"] = "v1"
	}
	remoteFixtureJSON(t, w, out)
	return true
}

func remoteFixtureService(t *testing.T, w http.ResponseWriter, name, namespace string) {
	t.Helper()
	remoteFixtureJSON(t, w, map[string]any{"apiVersion": "v1", "kind": "Service", "metadata": map[string]any{
		"name": name, "namespace": namespace, "uid": "service-id", "resourceVersion": "17",
	}})
}

func TestReleaseRemoteApplyScopeAllKinds(t *testing.T) {
	for _, info := range releaseWireResources {
		t.Run(info.kind, func(t *testing.T) {
			doc := fmt.Sprintf("apiVersion: %s\nkind: %s\nmetadata: {name: app}", info.version, info.kind)
			if info.kind == "Ingress" {
				doc += "\nspec: {defaultBackend: {service: {name: upstream, port: {number: 80}}}}"
			}
			if info.kind == "Secret" {
				doc += "\nstringData: {example: '42'}"
			}
			item := plannedFixture(t, doc, false)
			item.PriorUID = "old-instance"
			path := "/apis/" + info.version
			if info.version == "v1" {
				path = "/api/v1"
			}
			if info.scoped {
				path += "/namespaces/orders"
			}
			path += "/" + info.plural + "/app"
			var writes atomic.Int32
			c := remoteFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if remoteFixtureDiscovery(t, w, r) {
					return
				}
				if r.Method == "GET" && r.URL.Path == "/api/v1/namespaces/orders/services/upstream" {
					remoteFixtureService(t, w, "upstream", "orders")
					return
				}
				if r.Method != "PATCH" || r.URL.Path != path || r.Header.Get("Content-Type") != string(types.ApplyPatchType) ||
					r.URL.Query().Get("fieldManager") != releaseFieldManager || r.URL.Query().Get("force") == "true" {
					t.Errorf("错误的 SSA 目标或参数 %s %s", r.Method, r.URL.RequestURI())
					http.NotFound(w, r)
					return
				}
				writes.Add(1)
				obj := remoteFixtureBody(t, r)
				m := releaseMap(obj, "metadata")
				if m["uid"] != item.PriorUID || releaseMap(m, "annotations")[releaseMarkerKey] != "operation-42" ||
					(info.scoped && m["namespace"] != "orders") || (!info.scoped && m["namespace"] != nil) ||
					(info.kind == "Secret" && (releaseMap(obj, "data")["example"] != "NDI=" || obj["stringData"] != nil)) {
					t.Error("SSA 未携带正确的作用域、标记、UID 或规范化字段")
				}
				m["resourceVersion"] = "25"
				remoteFixtureJSON(t, w, obj)
			})
			out, err := writeRelease(t.Context(), c, item, "operation-42")
			if err != nil || out.UID != item.PriorUID || out.ResourceVersion != "25" || writes.Load() != 1 {
				t.Fatal("提交结果未对应唯一目标", out, err)
			}
			if releaseMap(item.Manifest, "metadata")["uid"] != nil || releaseMap(item.Manifest, "metadata", "annotations")[releaseMarkerKey] != nil {
				t.Fatal("远端写入改变了原始计划")
			}
		})
	}
}

func TestReleaseRemoteDiscoveryAndIdentityRejections(t *testing.T) {
	type change func(map[string]any, map[string]any)
	for _, tc := range []struct {
		name, version, kind, plural string
		change                      change
	}{
		{"grouped apiVersion missing", "apps/v1", "Deployment", "deployments", func(l, _ map[string]any) { delete(l, "apiVersion") }},
		{"invalid core apiVersion", "v1", "Secret", "secrets", func(l, _ map[string]any) { l["apiVersion"] = "v2" }},
		{"invalid list kind", "v1", "Secret", "secrets", func(l, _ map[string]any) { l["kind"] = "List" }},
		{"wrong groupVersion", "v1", "Secret", "secrets", func(l, _ map[string]any) { l["groupVersion"] = "apps/v1" }},
		{"wrong resource scope", "v1", "Secret", "secrets", func(_, r map[string]any) { r["namespaced"] = false }},
		{"wrong kind", "v1", "Secret", "secrets", func(_, r map[string]any) { r["kind"] = "ConfigMap" }},
		{"only subresource", "apps/v1", "Deployment", "deployments", func(_, r map[string]any) { r["name"] = "deployments/status" }},
		{"wrong listed version", "v1", "Secret", "secrets", func(_, r map[string]any) { r["version"] = "v2" }},
		{"missing verb", "v1", "Secret", "secrets", func(_, r map[string]any) { r["verbs"] = []string{"get", "create"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item := plannedFixture(t, fmt.Sprintf("apiVersion: %s\nkind: %s\nmetadata: {name: app}", tc.version, tc.kind), false)
			c := remoteFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Error("不完整 discovery 导致了写操作")
				}
				entry := map[string]any{"name": tc.plural, "kind": tc.kind, "namespaced": true, "verbs": []string{"get", "patch"}}
				list := map[string]any{"kind": "APIResourceList", "apiVersion": "v1", "groupVersion": tc.version, "resources": []map[string]any{entry}}
				tc.change(list, entry)
				remoteFixtureJSON(t, w, list)
			})
			if _, err := writeRelease(t.Context(), c, item, "marker"); !errors.Is(err, errReleaseDiscovery) {
				t.Fatal("应在派发前拒绝错误的 discovery", err)
			}
			item.Manifest["metadata"].(map[string]any)["namespace"] = "foreign"
			if _, err := writeRelease(t.Context(), nil, item, "marker"); !errors.Is(err, errReleaseInput) {
				t.Fatal("清单身份与授权范围不匹配时仍尝试连接", err)
			}
		})
	}
}

const remoteFormDocument = `apiVersion: apps/v1
kind: Deployment
metadata: {name: api}
spec: {template: {spec: {containers: [{name: main, image: 'repo:v2'}]}}}`

func TestReleaseRemoteFormPreservesUntouchedAndChecksPriorUID(t *testing.T) {
	for _, mode := range []string{"create", "patch", "recreated", "gone", "foreign"} {
		t.Run(mode, func(t *testing.T) {
			item := plannedFixture(t, remoteFormDocument, true)
			if mode != "create" {
				item.PriorUID = "known"
			}
			patchCount := atomic.Int32{}
			c := remoteFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if remoteFixtureDiscovery(t, w, r) {
					return
				}
				path := "/apis/apps/v1/namespaces/orders/deployments"
				if r.Method == "GET" && r.URL.Path == path+"/api" {
					if mode == "create" || mode == "gone" {
						http.NotFound(w, r)
						return
					}
					ns, uid := "orders", "known"
					if mode == "recreated" {
						uid = "replacement"
					}
					if mode == "foreign" {
						ns = "other"
					}
					remoteFixtureJSON(t, w, map[string]any{"apiVersion": "apps/v1", "kind": "Deployment",
						"metadata": map[string]any{"namespace": ns, "name": "api", "uid": uid, "resourceVersion": "v11"},
						"spec": map[string]any{"replicas": 7, "selector": map[string]any{"matchLabels": map[string]any{"custom": "team"}},
							"template": map[string]any{"spec": map[string]any{"containers": []any{
								map[string]any{"name": "sidecar", "image": "side"}, map[string]any{"name": "main", "image": "old", "args": []any{"stay"}},
							}, "volumes": []any{map[string]any{"name": "files"}}}}}})
					return
				}
				patchCount.Add(1)
				obj := remoteFixtureBody(t, r)
				m := releaseMap(obj, "metadata")
				spec := releaseMap(obj, "spec")
				if mode == "create" {
					if r.Method != "POST" || r.URL.Path != path || spec["selector"] == nil || releaseMap(spec, "template", "metadata", "labels")["app"] != "api" || m["resourceVersion"] != nil {
						t.Error("新建表单的路径、选择器或标签有误")
					}
				} else if mode != "patch" || r.Method != "PATCH" || r.URL.Path != path+"/api" || r.Header.Get("Content-Type") != string(types.StrategicMergePatchType) ||
					m["resourceVersion"] != "v11" || m["uid"] != "known" || !reflect.DeepEqual(spec, releaseMap(item.Manifest, "spec")) {
					t.Error("表单覆盖了未编辑字段或缺少 UID、RV 前置条件")
				}
				m["uid"], m["resourceVersion"], m["generation"] = "known", "v12", int64(2)
				remoteFixtureJSON(t, w, obj)
			})
			out, err := writeRelease(t.Context(), c, item, "mark")
			if mode == "create" || mode == "patch" {
				if err != nil || patchCount.Load() != 1 || len(out.TemplateHash) != 64 || out.Generation != 2 {
					t.Fatal("表单未生成与观察器一致的回执", err)
				}
			} else if err == nil || errors.Is(err, errReleaseUncertain) || patchCount.Load() != 0 {
				t.Fatal("前置条件失败仍派发了写入", err)
			}
		})
	}
}

func TestReleaseRemoteFormFiveWorkloadCreates(t *testing.T) {
	for _, kind := range []string{"Deployment", "StatefulSet", "DaemonSet", "Job", "CronJob"} {
		t.Run(kind, func(t *testing.T) {
			version := "apps/v1"
			template := map[string]any{"template": map[string]any{"spec": map[string]any{
				"containers": []any{map[string]any{"name": "main", "image": "repo:v1"}},
			}}}
			spec := template
			if kind == "StatefulSet" {
				spec["serviceName"] = "headless"
			}
			if kind == "Job" || kind == "CronJob" {
				version = "batch/v1"
			}
			if kind == "CronJob" {
				spec = map[string]any{"schedule": "0 * * * *", "jobTemplate": map[string]any{"spec": template}}
			}
			doc, _ := json.Marshal(map[string]any{"kind": kind, "apiVersion": version, "metadata": map[string]string{"name": "work"}, "spec": spec})
			item := plannedFixture(t, string(doc), true)
			c := remoteFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if remoteFixtureDiscovery(t, w, r) {
					return
				}
				path := "/apis/" + version + "/namespaces/orders/" + strings.ToLower(kind) + "s"
				if r.Method == "GET" && r.URL.Path == path+"/work" {
					http.NotFound(w, r)
					return
				}
				if r.Method != "POST" || r.URL.Path != path {
					t.Error("表单新建了工作负载以外的资源或使用了错误的作用域")
					http.NotFound(w, r)
					return
				}
				body := remoteFixtureBody(t, r)
				work := releaseMap(body, "spec")
				if kind == "CronJob" {
					work = releaseMap(work, "jobTemplate", "spec")
				}
				if kind == "Job" || kind == "CronJob" {
					if releaseMap(work, "template", "spec")["restartPolicy"] != "Never" || work["selector"] != nil {
						t.Error("Job 表单创建字段不正确")
					}
				} else if releaseMap(work, "selector", "matchLabels")["app"] != "work" || releaseMap(work, "template", "metadata", "labels")["app"] != "work" {
					t.Error("工作负载选择器与 Pod 模板未对应")
				}
				m := releaseMap(body, "metadata")
				m["uid"], m["resourceVersion"] = "work-uid", "18"
				remoteFixtureJSON(t, w, body)
			})
			if _, err := writeRelease(t.Context(), c, item, "form-create"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestReleaseRemoteLostReceiptAndReadOnlyRecovery(t *testing.T) {
	item := plannedFixture(t, remoteFormDocument, true)
	item.PriorUID = "source-uid"
	live := (&unstructured.Unstructured{Object: item.Manifest}).DeepCopy()
	live.SetUID("source-uid")
	live.SetResourceVersion("v28")
	live.SetGeneration(3)
	live.SetAnnotations(map[string]string{releaseMarkerKey: "old-op"})
	pod := releaseMap(live.Object, "spec", "template", "spec")
	main := releaseMap(pod["containers"].([]any)[0])
	pod["containers"] = []any{map[string]any{"name": "sidecar", "image": "side"}, main}
	main["env"] = []any{map[string]any{"name": "CUSTOM", "value": "existing"}}
	var writes atomic.Int32
	var mu sync.Mutex
	c := remoteFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if remoteFixtureDiscovery(t, w, r) {
			return
		}
		if r.URL.Path != "/apis/apps/v1/namespaces/orders/deployments/api" {
			t.Error("核对访问了额外目标")
		}
		mu.Lock()
		defer mu.Unlock()
		if r.Method == "GET" {
			remoteFixtureJSON(t, w, live.Object)
			return
		}
		writes.Add(1)
		live.SetAnnotations(map[string]string{releaseMarkerKey: "new-op"})
		live.SetResourceVersion("v29")
		// 上游完成变更后关闭连接，不发送响应头或正文。
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			conn.Close()
		}
	})
	if _, err := writeRelease(t.Context(), c, item, "new-op"); !errors.Is(err, errReleaseUncertain) {
		t.Fatal("变更发送后连接关闭应标记为结果待核实", err)
	}
	out, err := reconcileRelease(t.Context(), c, item, "new-op")
	mu.Lock()
	expected := receiptForRelease(live)
	mu.Unlock()
	if err != nil || out != expected {
		t.Fatal("同一对象、标记及已编辑字段应能补记回执", err)
	}
	for _, change := range []func(){
		func() { live.SetUID("replacement") },
		func() { live.SetUID("source-uid"); main["image"] = "old" },
		func() { main["image"] = "repo:v2"; live.SetNamespace("other") },
		func() {
			live.SetNamespace("orders")
			live.SetAnnotations(map[string]string{releaseMarkerKey: "another"})
		},
	} {
		mu.Lock()
		change()
		mu.Unlock()
		if _, err := reconcileRelease(t.Context(), c, item, "new-op"); !errors.Is(err, errReleaseUncertain) {
			t.Fatal("对象重建、字段变化、跨空间或错误操作标记仍被确认", err)
		}
	}
	if writes.Load() != 1 {
		t.Fatal("丢失回执后重复发送了写请求")
	}
}

func TestReleaseRemoteCreateOnlyRetryKeepsGeneratedName(t *testing.T) {
	original := plannedFixture(t, "apiVersion: v1\nkind: ConfigMap\nmetadata: {generateName: imported-}", false)
	history, err := json.Marshal(original.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	req := releaseRequest{RequestID: "different-request", Targets: []releaseTarget{{7, "orders"}},
		Documents: []releaseDocument{{YAML: string(history), ClusterIDs: []int64{7}, CreateOnly: true}}}
	items, err := planRelease(req)
	if err != nil || len(items) != 1 || items[0].Mode != "create" || items[0].Name != original.Name {
		t.Fatal("仅新建历史重发的名称或执行模式发生变化", err)
	}
	var posts atomic.Int32
	c := remoteFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if remoteFixtureDiscovery(t, w, r) {
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/namespaces/orders/configmaps" {
			t.Error("仅新建重发必须只向集合 POST")
			http.Error(w, "", 405)
			return
		}
		m := releaseMap(remoteFixtureBody(t, r), "metadata")
		if m["name"] != original.Name || m["generateName"] != nil {
			t.Error("重发使用了新的生成名称")
		}
		if posts.Add(1) == 1 {
			w.WriteHeader(201)
			remoteFixtureJSON(t, w, map[string]any{"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]any{
				"name": original.Name, "namespace": "orders", "uid": "initial", "resourceVersion": "3", "annotations": m["annotations"],
			}})
			return
		}
		http.Error(w, "private-upstream", 409)
	})
	if _, err := writeRelease(t.Context(), c, original, "initial-op"); err != nil {
		t.Fatal("首次创建失败", err)
	}
	if _, err := writeRelease(t.Context(), c, items[0], "retry-op"); !errors.Is(err, errReleaseExists) || posts.Load() != 2 {
		t.Fatal("重发重名时未终止于 POST 冲突", err)
	}
	req.Documents[0].CreateOnly = false
	items, err = planRelease(req)
	if err != nil || items[0].Mode != "apply" {
		t.Fatal("普通具名 YAML 未按 SSA 规划", err)
	}
}

func TestReleaseRemoteRejectsAndUncertainWithoutRawMessages(t *testing.T) {
	const secret = "private-upstream-value"
	item := plannedFixture(t, "apiVersion: v1\nkind: Secret\nmetadata: {name: test}\nstringData: {password: "+secret+"}", false)
	for _, tc := range []struct {
		status    int
		body      string
		uncertain bool
	}{
		{403, secret, false}, {409, secret, false}, {422, secret, false}, {429, secret, false},
		{408, secret, true}, {502, secret, true}, {200, "malformed " + secret, true},
		{200, `{"apiVersion":"v1","kind":"Secret","metadata":{"name":"test","namespace":"foreign","uid":"x","resourceVersion":"1","annotations":{"ops.kubeatlas.io/operation":"marker"}}}`, true},
	} {
		c := remoteFixture(t, func(w http.ResponseWriter, r *http.Request) {
			if remoteFixtureDiscovery(t, w, r) {
				return
			}
			if r.Method != "PATCH" || r.URL.Path != "/api/v1/namespaces/orders/secrets/test" {
				t.Error("错误的 Secret 操作")
			}
			w.WriteHeader(tc.status)
			io.WriteString(w, tc.body)
		})
		out, err := writeRelease(t.Context(), c, item, "marker")
		if err == nil || out != (releaseReceipt{}) || errors.Is(err, errReleaseUncertain) != tc.uncertain || strings.Contains(err.Error(), secret) {
			t.Error("集群拒绝、歧义或敏感响应未正确处理", tc.status)
		}
	}
}

func TestReleaseRemoteServicePortProtocolSelection(t *testing.T) {
	current := map[string]any{"spec": map[string]any{"ports": []any{
		map[string]any{"port": int64(53), "protocol": "TCP", "name": "tcp", "targetPort": int64(8053)},
		map[string]any{"port": int64(53), "protocol": "UDP", "name": "udp", "targetPort": int64(8053)},
	}}}
	input := map[string]any{"port": int64(53), "targetPort": int64(9153)}
	patch := map[string]any{"spec": map[string]any{"ports": []any{input}}}
	if err := mergeReleaseServicePorts(patch, current); err == nil {
		t.Fatal("未明确协议的多协议端口应在写入前报告歧义")
	}
	input["protocol"] = "UDP"
	if err := mergeReleaseServicePorts(patch, current); err != nil {
		t.Fatal(err)
	}
	fields := releaseMap(patch, "spec")["ports"].([]any)
	if len(fields) != 3 || releaseMap(fields[0])["$patch"] != "replace" || releaseMap(fields[1])["targetPort"] != int64(8053) ||
		releaseMap(fields[2])["targetPort"] != int64(9153) || releaseMap(fields[2])["name"] != "udp" {
		t.Fatal("多协议 Service 端口的修改丢失了未编辑配置")
	}
}
