package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const resourceTestURL = "/api/resources?clusterId=11&kind="

func resourceFixture(t *testing.T, upstream http.HandlerFunc) *sensitiveFixture {
	t.Helper()
	f := newSensitiveFixture(t, upstream)
	f.service.registerResources(f.app.Config.Handler.(*http.ServeMux))
	return f
}

func resourceTestGet(t *testing.T, f *sensitiveFixture, token []byte, path string, status int) []byte {
	t.Helper()
	return sensitiveBody(t, f.do(t, f.request(t.Context(), token, "GET", path, ""), status))
}

func resourceTestResult(t *testing.T, body []byte) resourceListResult {
	t.Helper()
	var data resourceListResult
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	if err := d.Decode(&data); err != nil || data.Items == nil || data.Namespaces == nil || data.Columns == nil {
		t.Fatalf("列表契约无效 %v", err)
	}
	for _, row := range data.Items {
		if row.Name == "" || row.UID == "" || row.Status == "" || !slices.Contains([]string{"ok", "warn", "error", "neutral"}, row.Tone) ||
			len(row.Cells) != len(data.Columns) || slices.Contains(row.Cells, "") {
			t.Fatalf("不完整的展示行 %#v", row)
		}
	}
	return data
}

func resourceTestObject(ns, name string) map[string]any {
	return map[string]any{"metadata": map[string]any{"namespace": ns, "name": name, "uid": "uid-" + name}}
}

func resourceTestPage(w http.ResponseWriter, version, kind, rv, next string, items ...map[string]any) {
	if items == nil {
		items = []map[string]any{}
	}
	w.Header().Set("Content-Type", clusterJSON)
	_ = json.NewEncoder(w).Encode(map[string]any{"kind": kind + "List", "apiVersion": version,
		"metadata": map[string]string{"resourceVersion": rv, "continue": next}, "items": items})
}

func resourceGrant(t *testing.T, f *sensitiveFixture, ns string) {
	t.Helper()
	if _, err := f.db.Exec(`INSERT INTO group_scopes(group_id,cluster_id,namespace,active) VALUES(3,11,?,1)`, ns); err != nil {
		t.Fatal(err)
	}
}

func TestResourceListRejectsBeforeAnyUpstreamRequest(t *testing.T) {
	f := resourceFixture(t, http.NotFound)
	var attempts atomic.Int32
	client := f.service.clusters[11].client
	transport := client.http.Transport
	client.http.Transport = metricTestTransport(func(req *http.Request) (*http.Response, error) {
		attempts.Add(1) // 包含内部的 kube-system 身份探测。
		return transport.RoundTrip(req)
	})
	for _, tc := range []struct {
		token []byte
		url   string
		code  int
	}{
		{nil, resourceTestURL + "Pod", 401},
		{f.admin, resourceTestURL + "Pod", 404},
		{f.member, "/api/resources?clusterId=12&kind=Pod&namespace=orders", 404},
		{f.member, resourceTestURL + "Deployment&namespace=private", 404},
		{f.member, resourceTestURL + "Node", 404},
		{f.member, resourceTestURL + "Namespace", 404},
		{f.member, resourceTestURL + "PersistentVolume", 404},
		{f.member, resourceTestURL + "StorageClass", 404},
		{f.member, resourceTestURL + "IngressClass", 404},
		{f.member, resourceTestURL + "Secret&namespace=orders", 400},
		{f.member, resourceTestURL + "ReplicaSet", 400},
		{f.member, resourceTestURL + "Node&namespace=orders", 400},
		{f.member, resourceTestURL + "pod", 400},
		{f.member, resourceTestURL + "Pod&namespace=orders&namespace=other", 400},
		{f.member, resourceTestURL + "Pod&namespace=bad%2Fname", 400},
		{f.member, resourceTestURL + "Pod&namespace=%zz", 400},
		{f.member, resourceTestURL + "Pod&kind=Service", 400},
		{f.member, resourceTestURL + "Pod&limit=1", 400},
		{f.member, "/api/resources?kind=Pod", 400},
		{f.member, "/api/resources?clusterId=0&kind=Pod", 400},
	} {
		_ = resourceTestGet(t, f, tc.token, tc.url, tc.code)
	}
	if attempts.Load() != 0 {
		t.Fatalf("无权或无效的请求访问了上游 %d 次", attempts.Load())
	}
}

func TestResourceListRestrictedPagesAndScopeUnion(t *testing.T) {
	const cursor = "page/2+with=&"
	paths := make(chan string, 8)
	f := resourceFixture(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("limit") != strconv.Itoa(resourcePageSize) {
			t.Error("缺少上游页长")
		}
		path := r.URL.Path
		paths <- path
		switch path {
		case "/api/v1/namespaces/alpha/pods":
			resourceTestPage(w, "v1", "Pod", "alpha-rv", "")
		case "/api/v1/namespaces/orders/pods":
			if q.Get("continue") == "" {
				resourceTestPage(w, "v1", "Pod", "orders-rv", cursor, resourceTestObject("orders", "zulu"))
			} else if q.Get("continue") == cursor {
				resourceTestPage(w, "v1", "Pod", "orders-rv", "", resourceTestObject("orders", "bravo"))
			} else {
				t.Error("分页标记未原样传回")
				w.WriteHeader(400)
			}
		default:
			t.Errorf("受限成员查询了非授权集合 %s", path)
			w.WriteHeader(403)
		}
	})
	resourceGrant(t, f, "alpha")
	_, err := f.db.Exec(`INSERT INTO user_groups VALUES(4,'overlap'); INSERT INTO group_members VALUES(4,9);
		INSERT INTO group_scopes(group_id,cluster_id,namespace,active) VALUES(4,11,'orders',1);`)
	if err != nil {
		t.Fatal(err)
	}
	data := resourceTestResult(t, resourceTestGet(t, f, f.member, resourceTestURL+"Pod", 200))
	if len(data.Items) != 2 || data.Items[0].Name != "bravo" || data.Items[1].Name != "zulu" ||
		!slices.Equal(data.Namespaces, []string{"alpha", "orders"}) || len(paths) != 3 {
		t.Fatal("授权并集、空命名空间、分页或排序错误", data)
	}
	for _, want := range []string{"/api/v1/namespaces/alpha/pods", "/api/v1/namespaces/orders/pods", "/api/v1/namespaces/orders/pods"} {
		if got := <-paths; got != want {
			t.Fatal("查询了错误的命名空间", got)
		}
	}
	data = resourceTestResult(t, resourceTestGet(t, f, f.member, resourceTestURL+"Pod&namespace=alpha", 200))
	if len(data.Items) != 0 || !slices.Equal(data.Namespaces, []string{"alpha", "orders"}) ||
		len(paths) != 1 || <-paths != "/api/v1/namespaces/alpha/pods" {
		t.Fatal("显式命名空间未限定上游路径", data)
	}
}

func TestResourceListKindsAndProjection(t *testing.T) {
	const private = "fixture-private-marker"
	const image = "registry.example:5000/team/app:v2"
	podSpec := map[string]any{"nodeName": "node-1", "containers": []any{map[string]any{
		"name": "app", "image": image, "env": []any{map[string]any{"name": "PASSWORD", "value": private}}, "args": []string{private},
	}}}
	template := map[string]any{"spec": podSpec}
	replicas := map[string]any{"replicas": 3, "template": template}
	ready := map[string]any{"readyReplicas": 2, "availableReplicas": 1, "updatedReplicas": 3}
	volume := map[string]any{"storageClassName": "standard", "accessModes": []string{"ReadWriteOnce"}, "capacity": map[string]string{"storage": "2Gi"},
		"persistentVolumeReclaimPolicy": "Retain", "csi": map[string]string{"volumeHandle": private}}
	type kindCase struct {
		kind, version, path string
		spec, status, root  map[string]any
		cells               []string
	}
	cases := []kindCase{
		{"Pod", "v1", "/api/v1/pods", podSpec, map[string]any{"phase": "Running", "podIP": "10.0.0.9",
			"conditions":        []any{map[string]string{"type": "Ready", "status": "True", "message": private}},
			"containerStatuses": []any{map[string]any{"name": "app", "restartCount": 4, "ready": true}}}, nil, []string{"1/1", "4", "node-1", "10.0.0.9"}},
		{"Deployment", "apps/v1", "/apis/apps/v1/deployments", replicas, ready, nil, []string{"2/3", "1", image}},
		{"StatefulSet", "apps/v1", "/apis/apps/v1/statefulsets", replicas, ready, nil, []string{"2/3", "3", image}},
		{"DaemonSet", "apps/v1", "/apis/apps/v1/daemonsets", replicas, map[string]any{"numberReady": 3, "desiredNumberScheduled": 4, "numberAvailable": 2}, nil, []string{"3/4", "2", image}},
		{"Job", "batch/v1", "/apis/batch/v1/jobs", map[string]any{"completions": 5, "template": template},
			map[string]any{"succeeded": 3, "active": 2, "ready": 1}, nil, []string{"3/5", "1", "2", image}},
		{"CronJob", "batch/v1", "/apis/batch/v1/cronjobs", map[string]any{"schedule": "0 3 * * *", "jobTemplate": map[string]any{"spec": replicas}},
			map[string]any{"lastScheduleTime": "2026-10-21T03:00:00Z", "active": []any{map[string]string{"name": private}}}, nil, []string{"0 3 * * *", "1", "2026-10-21T03:00:00Z", image}},
		{"Service", "v1", "/api/v1/services", map[string]any{"type": "ClusterIP", "clusterIP": "10.43.0.1", "ports": []any{map[string]any{"port": 443}}},
			nil, nil, []string{"ClusterIP", "10.43.0.1", "443/TCP"}},
		{"Ingress", "networking.k8s.io/v1", "/apis/networking.k8s.io/v1/ingresses", map[string]any{"ingressClassName": "nginx",
			"rules": []any{map[string]string{"host": "*.example.test"}}, "tls": []any{map[string]string{"secretName": private}}}, nil, nil, []string{"nginx", "*.example.test"}},
		{"NetworkPolicy", "networking.k8s.io/v1", "/apis/networking.k8s.io/v1/networkpolicies",
			map[string]any{"policyTypes": []string{"Ingress", "Egress"}, "ingress": []any{map[string]any{}}}, nil, nil, []string{"Ingress, Egress", "1", "0"}},
		{"IngressClass", "networking.k8s.io/v1", "/apis/networking.k8s.io/v1/ingressclasses",
			map[string]any{"controller": "k8s.io/ingress-nginx"}, nil, nil, []string{"k8s.io/ingress-nginx"}},
		{"PersistentVolumeClaim", "v1", "/api/v1/persistentvolumeclaims", volume,
			map[string]any{"phase": "Bound", "capacity": map[string]string{"storage": "1Gi"}}, nil, []string{"1Gi", "ReadWriteOnce", "standard"}},
		{"PersistentVolume", "v1", "/api/v1/persistentvolumes", volume, map[string]any{"phase": "Bound"}, nil, []string{"2Gi", "ReadWriteOnce", "Retain", "standard"}},
		{"StorageClass", "storage.k8s.io/v1", "/apis/storage.k8s.io/v1/storageclasses", nil, nil,
			map[string]any{"provisioner": "csi.example.test", "reclaimPolicy": "Delete", "volumeBindingMode": "Immediate", "allowVolumeExpansion": true, "parameters": map[string]string{"token": private}},
			[]string{"csi.example.test", "Delete", "Immediate", "是"}},
		{"ConfigMap", "v1", "/api/v1/configmaps", nil, nil, map[string]any{"data": map[string]string{private: private},
			"binaryData": map[string][]byte{private: []byte(private)}, "immutable": true}, []string{"1", "1", "是"}},
		{"Node", "v1", "/api/v1/nodes", nil, map[string]any{"nodeInfo": map[string]any{"kubeletVersion": "v1.37.1", "operatingSystem": "linux", "architecture": "amd64", "machineID": private}},
			nil, []string{"v1.37.1", "linux", "amd64"}},
		{"Namespace", "v1", "/api/v1/namespaces", map[string]any{"finalizers": []string{"kubernetes"}}, map[string]any{"phase": "Active"}, nil, []string{"1"}},
	}
	var selected atomic.Pointer[kindCase]
	var namesRead atomic.Int32
	f := resourceFixture(t, func(w http.ResponseWriter, r *http.Request) {
		current := selected.Load()
		if r.URL.Path == "/api/v1/namespaces" {
			namesRead.Add(1)
			if current.kind != "Namespace" {
				if r.URL.Query().Get("continue") == "" {
					resourceTestPage(w, "v1", "Namespace", "ns-rv", "another", resourceTestObject("", "orders"))
				} else {
					resourceTestPage(w, "v1", "Namespace", "ns-rv", "", resourceTestObject("", "empty"))
				}
				return
			}
		}
		if r.URL.Path != current.path {
			t.Errorf("实际请求 %s，预期 %s", r.URL.Path, current.path)
			w.WriteHeader(404)
			return
		}
		ns := "orders"
		if slices.Contains([]string{"Node", "Namespace", "StorageClass", "PersistentVolume", "IngressClass"}, current.kind) {
			ns = ""
		}
		object := resourceTestObject(ns, "example")
		meta := releaseMap(object, "metadata")
		meta["annotations"], meta["labels"] = map[string]string{"annotation": private}, map[string]string{"label": private}
		meta["creationTimestamp"] = "2026-10-21T03:00:00Z"
		object["spec"], object["status"] = current.spec, current.status
		for k, v := range current.root {
			object[k] = v
		}
		resourceTestPage(w, current.version, current.kind, "1", "", object)
	})
	resourceGrant(t, f, "")
	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			selected.Store(&tc)
			namesRead.Store(0)
			body := resourceTestGet(t, f, f.member, resourceTestURL+tc.kind, 200)
			if bytes.Contains(body, []byte(private)) || bytes.Contains(body, []byte("Zml4dHVyZS1wcml2YXRlLW1hcmtlcg==")) {
				t.Fatal("展示结果含私有配置")
			}
			result := resourceTestResult(t, body)
			if len(result.Items) != 1 || !slices.Equal(result.Items[0].Cells, tc.cells) || result.Items[0].CreatedAt != "2026-10-21T03:00:00Z" {
				t.Fatalf("展示列错误 %#v", result.Items)
			}
			if tc.kind == "Namespace" {
				if !slices.Equal(result.Namespaces, []string{"example"}) || namesRead.Load() != 1 {
					t.Fatal("Namespace 应复用完整行来提供选项")
				}
			} else if !slices.Equal(result.Namespaces, []string{"empty", "orders"}) || namesRead.Load() != 2 {
				t.Fatal("整集群选项应包含其他页面及空空间", result.Namespaces)
			}
			if tc.kind == "Pod" && (result.Items[0].Tone != "ok" || !slices.Equal(result.Items[0].Fields, []resourceField{{"镜像", image}})) {
				t.Fatal("Pod 就绪色调或镜像详情错误")
			}
		})
	}
}

func TestResourceListAtomicErrors(t *testing.T) {
	var selected atomic.Value
	f := resourceFixture(t, func(w http.ResponseWriter, r *http.Request) {
		mode := selected.Load().(string)
		ns := "orders"
		obj := resourceTestObject(ns, "never-return-partial")
		if r.URL.Path != "/api/v1/namespaces/orders/pods" {
			t.Error("请求了非授权集合")
		}
		if r.URL.Query().Get("continue") == "" {
			resourceTestPage(w, "v1", "Pod", "1", "next", obj)
			return
		}
		obj = resourceTestObject(ns, "second")
		switch mode {
		case "forbidden", "unauthorized", "expired", "throttled":
			code := map[string]int{"forbidden": 403, "unauthorized": 401, "expired": 410, "throttled": 429}[mode]
			http.Error(w, "never-return-partial", code)
		case "list-kind":
			resourceTestPage(w, "v1", "Secret", "1", "", obj)
		case "item-kind":
			obj["kind"] = "Service"
			resourceTestPage(w, "v1", "Pod", "1", "", obj)
		case "item-version":
			obj["apiVersion"] = "apps/v1"
			resourceTestPage(w, "v1", "Pod", "1", "", obj)
		case "other-space", "missing-space":
			obj = resourceTestObject(map[string]string{"other-space": "private"}[mode], "other")
			resourceTestPage(w, "v1", "Pod", "1", "", obj)
		case "rv":
			resourceTestPage(w, "v1", "Pod", "2", "", obj)
		case "cursor":
			resourceTestPage(w, "v1", "Pod", "1", "next", obj)
		case "duplicate":
			resourceTestPage(w, "v1", "Pod", "1", "", resourceTestObject(ns, "never-return-partial"))
		case "count":
			w.Header().Set("Content-Type", clusterJSON)
			fmt.Fprintf(w, `{"apiVersion":"v1","kind":"PodList","metadata":{"resourceVersion":"1","continue":"third","remainingItemCount":%d},"items":[]}`, resourceItemLimit)
		case "missing-items":
			w.Header().Set("Content-Type", clusterJSON)
			fmt.Fprint(w, `{"apiVersion":"v1","kind":"PodList","metadata":{"resourceVersion":"1"}}`)
		}
	})
	for _, tc := range []struct {
		mode string
		want int
	}{{"forbidden", 403}, {"unauthorized", 403}, {"expired", 410}, {"throttled", 429}, {"list-kind", 502},
		{"item-kind", 502}, {"item-version", 502}, {"other-space", 502}, {"missing-space", 502},
		{"rv", 502}, {"cursor", 502}, {"duplicate", 502}, {"count", 413}, {"missing-items", 502}} {
		t.Run(tc.mode, func(t *testing.T) {
			selected.Store(tc.mode)
			body := resourceTestGet(t, f, f.member, resourceTestURL+"Pod", tc.want)
			var fields map[string]string
			if json.Unmarshal(body, &fields) != nil || len(fields) != 1 || fields["error"] == "" || bytes.Contains(body, []byte("never-return-partial")) {
				t.Fatal("错误响应暴露了已读数据或上游原文")
			}
		})
	}
}

func TestResourceListNamespacePickerForbidden(t *testing.T) {
	var reads atomic.Int32
	f := resourceFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/namespaces/orders/services":
			resourceTestPage(w, "v1", "Service", "1", "", resourceTestObject("orders", "api"))
		case "/api/v1/namespaces":
			reads.Add(1)
			if r.URL.Query().Get("continue") == "" {
				resourceTestPage(w, "v1", "Namespace", "2", "next", resourceTestObject("", "incomplete"))
			} else {
				http.Error(w, "private RBAC details", 403)
			}
		default:
			t.Errorf("非预期的集群集合 %s", r.URL.Path)
			w.WriteHeader(404)
		}
	})
	resourceGrant(t, f, "")
	result := resourceTestResult(t, resourceTestGet(t, f, f.member, resourceTestURL+"Service&namespace=orders", 200))
	if len(result.Items) != 1 || len(result.Namespaces) != 0 || reads.Load() != 2 {
		t.Fatal("命名空间选项被拒绝时未正确返回可读的 Service")
	}
	body := resourceTestGet(t, f, f.member, resourceTestURL+"Namespace", 403)
	if bytes.Contains(body, []byte("incomplete")) || bytes.Contains(body, []byte("private RBAC details")) {
		t.Fatal("直接列举 Namespace 被拒绝时暴露了上游信息")
	}
}

func TestResourceListCapAcrossNamespaces(t *testing.T) {
	var overflow atomic.Bool
	f := resourceFixture(t, func(w http.ResponseWriter, r *http.Request) {
		ns := "orders"
		if r.URL.Path == "/api/v1/namespaces/alpha/configmaps" {
			ns = "alpha"
		} else if r.URL.Path != "/api/v1/namespaces/orders/configmaps" {
			t.Errorf("错误的资源集合 %s", r.URL.Path)
		}
		n := resourceItemLimit / 2
		if overflow.Load() && ns == "orders" {
			n++
		}
		// 上游可以忽略 limit，也可以省略 remainingItemCount。
		items := make([]map[string]any, 0, n)
		for i := range n {
			items = append(items, resourceTestObject(ns, fmt.Sprintf("config-%04d", i)))
		}
		resourceTestPage(w, "v1", "ConfigMap", "1", "", items...)
	})
	resourceGrant(t, f, "alpha")
	result := resourceTestResult(t, resourceTestGet(t, f, f.member, resourceTestURL+"ConfigMap", 200))
	if len(result.Items) != resourceItemLimit {
		t.Fatal("恰好达到数量上限时未返回全部对象")
	}
	overflow.Store(true)
	body := resourceTestGet(t, f, f.member, resourceTestURL+"ConfigMap", 413)
	if bytes.Contains(body, []byte("config-")) {
		t.Fatal("超限时返回了部分资源")
	}
}

func TestResourceListLargePageRetriesSameCursor(t *testing.T) {
	var retried atomic.Bool
	f := resourceFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/namespaces/orders/configmaps" {
			t.Errorf("不应请求 %s", r.URL.Path)
		}
		q := r.URL.Query()
		if q.Get("continue") == "" {
			resourceTestPage(w, "v1", "ConfigMap", "1", "next", resourceTestObject("orders", "first"))
			return
		}
		if q.Get("continue") != "next" {
			t.Error("缩小页长时丢失快照游标")
		}
		if q.Get("limit") == strconv.Itoa(resourcePageSize) {
			w.Header().Set("Content-Type", clusterJSON)
			_, _ = w.Write(bytes.Repeat([]byte{' '}, resourcePageBytes+1))
			return
		}
		retried.Store(true)
		resourceTestPage(w, "v1", "ConfigMap", "1", "", resourceTestObject("orders", "last"))
	})
	result := resourceTestResult(t, resourceTestGet(t, f, f.member, resourceTestURL+"ConfigMap", 200))
	if !retried.Load() || len(result.Items) != 2 || result.Items[0].Name != "first" || result.Items[1].Name != "last" {
		t.Fatal("大页重试未返回完整、一致的列表")
	}
}

func TestResourceListInFlightAccessChanges(t *testing.T) {
	for _, change := range []string{"revoke", "narrow", "logout", "identity", "client", "credential-version"} {
		t.Run(change, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			f := resourceFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/pods") {
					close(entered)
					select {
					case <-release:
						resourceTestPage(w, "v1", "Pod", "1", "", resourceTestObject("orders", "private-result"))
					case <-r.Context().Done():
					}
					return
				}
				t.Error("权限变化后仍发起了其他资源查询")
				w.WriteHeader(403)
			})
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if change == "narrow" {
				resourceGrant(t, f, "zeta")
			}
			result := make(chan *http.Response, 1)
			go func() {
				resp, _ := f.app.Client().Do(f.request(ctx, f.member, "GET", resourceTestURL+"Pod", ""))
				result <- resp
			}()
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal("资源查询未到达上游")
			}
			want := 503
			switch change {
			case "revoke", "narrow":
				ns := "orders"
				want = 404
				if change == "narrow" {
					ns, want = "zeta", 409
				}
				body := `{"scope":"namespace","namespace":"` + ns + `"}`
				sensitiveBody(t, f.do(t, f.request(ctx, f.admin, "DELETE", sensitiveTestScope, body), 204))
			case "logout":
				sensitiveBody(t, f.do(t, f.request(ctx, f.member, "POST", "/api/auth/logout", "{}"), 204))
				want = 401
			case "identity":
				f.identity.Store("other-cluster")
				close(release)
			case "client":
				f.service.cache(11).client.close()
			case "credential-version":
				if _, err := f.db.Exec(`UPDATE clusters SET credential_version=credential_version+1 WHERE id=11`); err != nil {
					t.Fatal(err)
				}
				close(release)
			}
			select {
			case resp := <-result:
				if resp == nil || resp.StatusCode != want || bytes.Contains(sensitiveBody(t, resp), []byte("private-result")) {
					t.Fatalf("变更后未安全终止请求 (预期 %d，实际 %v)", want, resp)
				}
			case <-ctx.Done():
				t.Fatal("权限变更未中止上游读取")
			}
		})
	}
}
