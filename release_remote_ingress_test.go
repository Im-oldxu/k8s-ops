package main

import (
	"errors"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

const ingressReleasePatch = `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: entry}
spec:
  rules:
  - host: shop.example
    http:
      paths:
      - path: /buy
        pathType: Prefix
        backend: {service: {name: checkout, port: {number: 80}}}`

func TestReleaseRemoteIngressPreviewUsesFinalScope(t *testing.T) {
	item := plannedFixture(t, ingressReleasePatch+"\n  defaultBackend: {service: {name: fallback, port: {number: 80}}}", true)
	service := plannedFixture(t, "apiVersion: v1\nkind: Service\nmetadata: {name: checkout}", true)
	for _, variation := range []string{"planned", "other cluster", "other namespace", "unresolved", "absent", "wrong service response"} {
		t.Run(variation, func(t *testing.T) {
			svc := service
			switch variation {
			case "other cluster":
				svc.ClusterID++
			case "other namespace":
				svc.Namespace = "billing"
			case "unresolved":
				svc.Conflict = true
			case "absent", "wrong service response":
				svc.Issue = "invalid"
			}
			var paths []string
			var mu sync.Mutex
			c := remoteFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if remoteFixtureDiscovery(t, w, r) {
					return
				}
				const base = "/api/v1/namespaces/orders/services/"
				if r.Method != "GET" || !strings.HasPrefix(r.URL.Path, base) {
					t.Error("预览探测超出了目标命名空间或触发写入")
					http.NotFound(w, r)
					return
				}
				name := strings.TrimPrefix(r.URL.Path, base)
				mu.Lock()
				paths = append(paths, name)
				mu.Unlock()
				if name == "checkout" && variation == "absent" {
					w.WriteHeader(404)
					io.WriteString(w, "private-fixture")
				} else if name == "checkout" && variation == "wrong service response" {
					remoteFixtureService(t, w, name, "foreign")
				} else {
					remoteFixtureService(t, w, name, "orders")
				}
			})
			err := validateReleaseBackends(t.Context(), c, item, []releaseItem{svc})
			if variation == "absent" || variation == "wrong service response" {
				if err == nil || strings.Contains(err.Error(), "private-fixture") {
					t.Fatal("缺失或跨空间的 Service 被误认为有效")
				}
			} else if err != nil {
				t.Fatal(err)
			}
			expected := []string{"fallback", "checkout"}
			if variation == "planned" {
				expected = expected[:1]
			}
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(paths, expected) {
				t.Fatal("后端预览没有逐一检查默认后端和路径", paths)
			}
		})
	}
}

func TestReleaseRemoteIngressFormPreservesOtherRoutes(t *testing.T) {
	const liveDoc = `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: entry}
spec:
  tls: [{hosts: [shop.example, other.example], secretName: original}]
  defaultBackend: {service: {name: fallback, port: {number: 80}}}
  rules:
  - host: other.example
    http: {paths: [{path: /, pathType: Prefix, backend: {service: {name: other, port: {number: 81}}}}]}
  - host: shop.example
    http:
      paths:
      - {path: /, pathType: Exact, backend: {service: {name: home, port: {name: http}}}}
      - {path: /buy, pathType: Prefix, backend: {service: {name: old, port: {number: 8080}}}}`
	original := plannedFixture(t, liveDoc, false)
	patch := plannedFixture(t, ingressReleasePatch, true)
	meta := releaseMap(original.Manifest, "metadata")
	meta["uid"], meta["resourceVersion"] = "entry-uid", "v30"
	for _, missing := range []bool{false, true} {
		writes := atomic.Int32{}
		defaultChecked := atomic.Bool{}
		c := remoteFixture(t, func(w http.ResponseWriter, r *http.Request) {
			if remoteFixtureDiscovery(t, w, r) {
				return
			}
			const ingressPath = "/apis/networking.k8s.io/v1/namespaces/orders/ingresses/entry"
			const serviceRoot = "/api/v1/namespaces/orders/services/"
			switch {
			case r.Method == "GET" && r.URL.Path == ingressPath:
				remoteFixtureJSON(t, w, original.Manifest)
			case r.Method == "GET" && strings.HasPrefix(r.URL.Path, serviceRoot):
				name := strings.TrimPrefix(r.URL.Path, serviceRoot)
				if name == "fallback" {
					defaultChecked.Store(true)
				}
				if missing && name == "checkout" {
					http.NotFound(w, r)
					return
				}
				remoteFixtureService(t, w, name, "orders")
			case r.Method == "PATCH" && r.URL.Path == ingressPath:
				writes.Add(1)
				body := remoteFixtureBody(t, r)
				spec := releaseMap(body, "spec")
				if len(spec) != 1 || spec["rules"] == nil || releaseMap(body, "metadata")["resourceVersion"] != "v30" {
					t.Error("局部更新携带了未编辑的字段或缺少资源版本")
				}
				oldRules := releaseMap(original.Manifest, "spec")["rules"].([]any)
				rules, _ := spec["rules"].([]any)
				if len(rules) != 2 || !reflect.DeepEqual(rules[0], oldRules[0]) {
					t.Error("其他主机被覆盖")
					w.WriteHeader(422)
					return
				}
				paths, _ := releaseMap(rules[1], "http")["paths"].([]any)
				oldPaths := releaseMap(oldRules[1], "http")["paths"].([]any)
				if len(paths) != 2 || !reflect.DeepEqual(paths[0], oldPaths[0]) ||
					releaseMap(paths[1], "backend", "service")["name"] != "checkout" {
					t.Error("其他路径被覆盖或目标路径未修改")
				}
				remoteFixtureJSON(t, w, body)
			default:
				t.Error("Ingress 请求超出预期作用域")
				http.NotFound(w, r)
			}
		})
		_, err := writeRelease(t.Context(), c, patch, "update-entry")
		if missing && (!errors.Is(err, errReleaseBackend) || writes.Load() != 0) ||
			!missing && (err != nil || writes.Load() != 1) || !defaultChecked.Load() {
			t.Fatal("Ingress 写入未遵循后端现读结果", err)
		}
	}
}
