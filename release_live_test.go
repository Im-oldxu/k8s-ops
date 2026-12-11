package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
)

// 仅使用运维显式指定的隔离环境，永远不回退到个人或生产 kubeconfig。
// 在随机的专用空间创建资源。集群级清理同时校验本次标签、名称和对象 UID。
func TestReleaseLiveResourceLifecycle(t *testing.T) {
	path := os.Getenv("KUBEATLAS_RELEASE_LIVE_CONFIG")
	if path == "" {
		t.Skip("未指定本次发布联调的隔离 kubeconfig")
	}
	var entries []importItem
	for _, file := range filepath.SplitList(path) {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal("读取专用 kubeconfig 失败")
		}
		contexts, err := parseKubeconfig(string(raw))
		clear(raw)
		if err != nil || len(contexts) == 0 {
			t.Fatal("专用 kubeconfig 无有效上下文")
		}
		entries = append(entries, contexts...)
	}
	allowed := os.Getenv("KUBEATLAS_RELEASE_LIVE_CIDRS")
	if allowed == "" {
		allowed = "127.0.0.1/32,::1/128"
	}
	network, err := parseClusterNetwork(allowed)
	if err != nil {
		t.Fatal(err)
	}
	for i, entry := range entries {
		t.Run(fmt.Sprintf("cluster-%d", i+1), func(t *testing.T) {
			if entry.Message != "" {
				t.Fatal("上下文缺少可移植凭据")
			}
			client, err := network.newClient(entry.Endpoint, entry.secret)
			if err != nil {
				t.Fatal("与指定隔离集群的 TLS 配置无效")
			}
			t.Cleanup(client.close)
			var nsObj metav1.PartialObjectMetadata
			if err = client.request(t.Context(), "GET", kubeSystemPath, clusterJSON, nil, &nsObj); err != nil || nsObj.UID == "" {
				t.Fatal("读不到目标 kube-system UID", err)
			}
			var version struct {
				GitVersion string `json:"gitVersion"`
			}
			if err = client.request(t.Context(), "GET", "/version", clusterJSON, nil, &version); err != nil {
				t.Fatal(err)
			}
			api, err := inspectionAPI(client)
			if err != nil {
				t.Fatal(err)
			}
			runID := "ka-dlv-" + uuid.NewString()[:8]
			nsAPI := api.Resource(schema.GroupVersionResource{Version: "v1", Resource: "namespaces"})
			namespace, err := nsAPI.Create(t.Context(), &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "Namespace",
				"metadata": map[string]any{"name": runID, "labels": map[string]any{"test.kubeatlas.io/run": runID}}}}, metav1.CreateOptions{})
			if err != nil {
				t.Fatal("不能创建隔离测试命名空间", releaseObservationError(err))
			}
			t.Cleanup(func() { cleanupLiveObject(t, nsAPI, namespace.GetName(), runID) })
			site := newReleaseTestSite(t)
			if _, err = site.s.auth.db.Exec(`UPDATE group_scopes SET namespace='' WHERE id=1`); err != nil {
				t.Fatal(err)
			}
			site.s.inspection.clusters[11] = &inspectionCluster{client: client, identity: string(nsObj.UID)}
			lastUID := map[string]string{}
			for round := 1; round <= 2; round++ {
				req := releaseRequest{RequestID: fmt.Sprintf("%s-%d", runID, round), Targets: []releaseTarget{{11, runID}}}
				for _, obj := range liveReleaseManifests(runID, round) {
					data, err := json.Marshal(obj)
					if err != nil {
						t.Fatal(err)
					}
					req.Documents = append(req.Documents, releaseDocument{YAML: string(data)})
				}
				if round == 1 {
					for _, kind := range []string{"PersistentVolume", "StorageClass", "IngressClass"} {
						target := releaseLiveResource(api, kind, runID)
						t.Cleanup(func() { cleanupLiveObject(t, target, runID, runID) })
					}
				}
				receipt := decodeIdentity[releaseAccepted](t, identityRequest(t, site.member, "POST", "/api/releases", req, 202))
				for range req.Documents {
					if err = site.s.processNext(t.Context(), 11); err != nil {
						t.Fatal(err)
					}
				}
				rows, err := site.s.auth.db.Query(`SELECT kind,name,status,reason,uid,marker FROM release_items WHERE batch_id=? ORDER BY ordinal`, receipt.ID)
				if err != nil {
					t.Fatal(err)
				}
				type checked struct{ kind, name, status, reason, uid, marker string }
				var records []checked
				for rows.Next() {
					var row checked
					if err := rows.Scan(&row.kind, &row.name, &row.status, &row.reason, &row.uid, &row.marker); err != nil {
						t.Fatal(err)
					}
					records = append(records, row)
				}
				if err = rows.Err(); err != nil {
					t.Fatal(err)
				}
				rows.Close()
				if len(records) != 14 {
					t.Fatalf("实际条数 %d，预期 14", len(records))
				}
				for _, row := range records {
					if row.status != "submitted" {
						t.Errorf("%s 第 %d 轮状态 %s：%s", row.kind, round, row.status, row.reason)
						continue
					}
					obj, err := releaseLiveResource(api, row.kind, runID).Get(t.Context(), row.name, metav1.GetOptions{})
					if err != nil {
						t.Errorf("%s 无法独立回读", row.kind)
						continue
					}
					if string(obj.GetUID()) != row.uid || obj.GetAnnotations()[releaseMarkerKey] != row.marker ||
						obj.GetLabels()["test.kubeatlas.io/round"] != fmt.Sprint(round) || (round == 2 && lastUID[row.kind] != row.uid) {
						t.Errorf("%s 第 %d 轮的实际 UID、标记或字段未与回执对应", row.kind, round)
					}
					lastUID[row.kind] = row.uid
				}
				if t.Failed() {
					t.FailNow()
				}
			}
			t.Logf("%s 上 14 类资源已逐项新建、原地更新并独立回读 UID、标记及目标字段", version.GitVersion)
		})
	}
}

func releaseLiveResource(api dynamic.Interface, kind, namespace string) dynamic.ResourceInterface {
	r := releaseResources[kind]
	gv, _ := schema.ParseGroupVersion(r.version)
	target := api.Resource(gv.WithResource(r.plural))
	if r.namespaced {
		return target.Namespace(namespace)
	}
	return target
}

func cleanupLiveObject(t *testing.T, api dynamic.ResourceInterface, name, run string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	obj, err := api.Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return
	}
	if err != nil || obj.GetLabels()["test.kubeatlas.io/run"] != run || obj.GetUID() == "" {
		t.Error("测试清理未能核对所创建对象的归属", name)
		return
	}
	uid := types.UID(obj.GetUID())
	err = api.Delete(ctx, name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}})
	if err != nil && !apierrors.IsNotFound(err) {
		t.Error("测试资源未能清理", name)
	}
}

func liveReleaseManifests(name string, round int) []map[string]any {
	label := map[string]any{"app": name}
	selector := map[string]any{"matchLabels": label}
	container := map[string]any{"name": "app", "image": "registry.k8s.io/pause:3.10"}
	pod := func(job bool) map[string]any {
		spec := map[string]any{"containers": []any{container}}
		if job {
			spec["restartPolicy"] = "Never"
		}
		return map[string]any{"metadata": map[string]any{"labels": label}, "spec": spec}
	}
	rule := map[string]any{"backend": map[string]any{"service": map[string]any{"name": name, "port": map[string]any{"number": 80}}}, "path": "/", "pathType": "Prefix"}
	cases := []struct {
		kind   string
		fields map[string]any
	}{
		{"Deployment", map[string]any{"spec": map[string]any{"replicas": 0, "selector": selector, "template": pod(false)}}},
		{"StatefulSet", map[string]any{"spec": map[string]any{"replicas": 0, "serviceName": name, "selector": selector, "template": pod(false)}}},
		{"DaemonSet", map[string]any{"spec": map[string]any{"selector": selector, "template": pod(false)}}},
		{"Job", map[string]any{"spec": map[string]any{"suspend": true, "template": pod(true)}}},
		{"CronJob", map[string]any{"spec": map[string]any{"suspend": true, "schedule": "0 0 * * *", "jobTemplate": map[string]any{"spec": map[string]any{"template": pod(true)}}}}},
		{"Ingress", map[string]any{"spec": map[string]any{"ingressClassName": name, "rules": []any{map[string]any{"host": name + ".example.test", "http": map[string]any{"paths": []any{rule}}}}}}},
		{"Service", map[string]any{"spec": map[string]any{"selector": label, "ports": []any{map[string]any{"port": 80, "targetPort": 8080}}}}},
		{"ConfigMap", map[string]any{"data": map[string]any{"round": fmt.Sprint(round)}}},
		{"Secret", map[string]any{"stringData": map[string]any{"sample": uuid.NewString()}}},
		{"PersistentVolumeClaim", map[string]any{"spec": map[string]any{"accessModes": []string{"ReadWriteOnce"}, "storageClassName": name,
			"resources": map[string]any{"requests": map[string]any{"storage": "1Mi"}}}}},
		{"NetworkPolicy", map[string]any{"spec": map[string]any{"podSelector": selector, "policyTypes": []string{"Ingress"}}}},
		{"PersistentVolume", map[string]any{"spec": map[string]any{"capacity": map[string]any{"storage": "1Mi"}, "accessModes": []string{"ReadWriteOnce"},
			"storageClassName": name, "persistentVolumeReclaimPolicy": "Retain", "csi": map[string]any{"driver": "acceptance.kubeatlas.test", "volumeHandle": name}}}},
		{"StorageClass", map[string]any{"provisioner": "acceptance.kubeatlas.test", "volumeBindingMode": "WaitForFirstConsumer"}},
		{"IngressClass", map[string]any{"spec": map[string]any{"controller": "acceptance.kubeatlas.test/controller"}}},
	}
	result := make([]map[string]any, 0, len(cases))
	for _, item := range cases {
		obj := item.fields
		obj["kind"] = item.kind
		obj["apiVersion"] = releaseResources[item.kind].version
		obj["metadata"] = map[string]any{"name": strings.ToLower(name), "labels": map[string]any{"test.kubeatlas.io/run": name, "test.kubeatlas.io/round": fmt.Sprint(round)}}
		result = append(result, obj)
	}
	return result
}
