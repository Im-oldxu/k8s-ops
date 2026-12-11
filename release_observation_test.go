package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/time/rate"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

const (
	obsDeploymentPath = "/apis/apps/v1/namespaces/orders/deployments/api"
	obsRSPath         = "/apis/apps/v1/namespaces/orders/replicasets"
)

// 通过真实 dynamic 客户端的序列化、分页和 HTTP 路径执行，传输层仅连接测试处理器。
func obsTestClient(t *testing.T, handle http.HandlerFunc) *clusterClient {
	t.Helper()
	lifetime, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	return &clusterClient{
		origin: "https://release.test", lifetime: lifetime, cancel: cancel, limiter: rate.NewLimiter(rate.Inf, 10),
		http: &http.Client{Transport: metricTestTransport(func(r *http.Request) (*http.Response, error) {
			w := httptest.NewRecorder()
			w.Header().Set("Content-Type", "application/json")
			handle(w, r)
			return w.Result(), nil
		})},
	}
}

func obsJSON(t *testing.T, w http.ResponseWriter, value any) {
	t.Helper()
	if err := json.NewEncoder(w).Encode(value); err != nil {
		t.Fatal(err)
	}
}

func obsTestObject(kind, name, image string) *unstructured.Unstructured {
	template := map[string]any{
		"metadata": map[string]any{"labels": map[string]any{"app": "orders"}},
		"spec": map[string]any{"containers": []any{map[string]any{
			"name": "main", "image": image, "args": []any{"serve", "orders"},
		}}},
	}
	version := "apps/v1"
	spec := map[string]any{"template": template, "replicas": int64(3)}
	switch kind {
	case "Job":
		version = "batch/v1"
		spec = map[string]any{"template": template}
	case "CronJob":
		version = "batch/v1"
		spec = map[string]any{"schedule": "*/5 * * * *", "jobTemplate": map[string]any{"spec": map[string]any{"template": template}}}
	case "PersistentVolumeClaim", "Secret":
		version, spec = "v1", map[string]any{}
	case "NetworkPolicy":
		version, spec = "networking.k8s.io/v1", map[string]any{}
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": version, "kind": kind, "spec": spec,
		"metadata": map[string]any{"namespace": "orders", "name": name, "uid": name + "-uid", "resourceVersion": "rv-20", "generation": int64(4)},
		"status":   map[string]any{"observedGeneration": int64(4)},
	}}
}

func obsTestRS(parent *unstructured.Unstructured, name, revision, image string, ready int64) *unstructured.Unstructured {
	rs := obsTestObject("ReplicaSet", name, image)
	rs.SetOwnerReferences([]metav1.OwnerReference{*metav1.NewControllerRef(parent, parent.GroupVersionKind())})
	rs.SetAnnotations(map[string]string{releaseRSRevisionKey: revision})
	_ = unstructured.SetNestedField(rs.Object, name, "spec", "template", "metadata", "labels", "pod-template-hash")
	rs.Object["status"] = map[string]any{"observedGeneration": int64(4), "readyReplicas": ready}
	return rs
}

func obsPage(kind, version, next string, objects ...*unstructured.Unstructured) map[string]any {
	items := make([]any, 0, len(objects))
	for _, obj := range objects {
		items = append(items, obj.Object)
	}
	return map[string]any{
		"apiVersion": version, "kind": kind + "List", "items": items,
		"metadata": map[string]any{"resourceVersion": "list-21", "continue": next},
	}
}

func obsItem(obj *unstructured.Unstructured) releaseItem {
	return releaseItem{ClusterID: 7, Namespace: obj.GetNamespace(), APIVersion: obj.GetAPIVersion(), Kind: obj.GetKind(), Name: obj.GetName()}
}

func TestReleaseObservationReceipt(t *testing.T) {
	dep := obsTestObject("Deployment", "api", "api:v2")
	rs := obsTestRS(dep, "new", "2", "api:v2", 1)
	want := receiptForRelease(dep)
	if want.UID != "api-uid" || want.Generation != 4 || want.ResourceVersion != "rv-20" || len(want.TemplateHash) != 64 {
		t.Fatal(want)
	}
	if got := receiptForRelease(rs); got.TemplateHash != want.TemplateHash {
		t.Fatal("the controller hash label changed the template digest")
	}
	if value, _, _ := unstructured.NestedString(rs.Object, "spec", "template", "metadata", "labels", "pod-template-hash"); value != "new" {
		t.Fatal("computing a receipt changed the admitted template")
	}
	_ = unstructured.SetNestedStringMap(rs.Object, map[string]string{"build": "2"}, "spec", "template", "metadata", "annotations")
	if got := receiptForRelease(rs); got.TemplateHash == want.TemplateHash {
		t.Fatal("different templates with identical images share a digest")
	}
	for _, kind := range []string{"StatefulSet", "DaemonSet", "CronJob", "Job"} {
		obj := obsTestObject(kind, "api", "api:v2")
		if receiptForRelease(obj) != want {
			t.Errorf("%s receipt differs for identical admitted Pod templates", kind)
		}
	}
	secret := obsTestObject("Secret", "s", "")
	secret.Object["data"] = map[string]any{"token": "private-test-value"}
	if got := receiptForRelease(secret); got.UID != "s-uid" || got.TemplateHash != "" {
		t.Fatal("non-workload receipt contains a template digest or lost its identity")
	}
}

func TestReleaseObservationDeploymentReplicaSet(t *testing.T) {
	dep := obsTestObject("Deployment", "api", "api:v2")
	status := dep.Object["status"].(map[string]any)
	status["readyReplicas"], status["updatedReplicas"] = int64(3), int64(3)
	receipt := receiptForRelease(dep)
	dep.SetResourceVersion("rv-30")
	foreign := obsTestRS(obsTestObject("Deployment", "other", "api:v2"), "foreign", "2", "api:v2", 3)
	previous := obsTestRS(dep, "previous", "1", "api:v2", 3)
	_ = unstructured.SetNestedStringMap(previous.Object, map[string]string{"build": "1"}, "spec", "template", "metadata", "annotations")
	nonController := obsTestRS(dep, "non-controller", "2", "api:v2", 3)
	refs := nonController.GetOwnerReferences()
	refs[0].Controller = new(false)
	nonController.SetOwnerReferences(refs)
	newRS := obsTestRS(dep, "new", "2", "api:v2", 1)
	newRS.SetCreationTimestamp(metav1.NewTime(time.Unix(10, 0)))
	duplicate := obsTestRS(dep, "duplicate", "3", "api:v2", 3)
	duplicate.SetCreationTimestamp(metav1.NewTime(time.Unix(20, 0)))
	pages := 0
	client := obsTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Fatal(r.Method)
		}
		switch r.URL.Path {
		case obsDeploymentPath:
			obsJSON(t, w, dep)
		case obsRSPath:
			pages++
			switch r.URL.Query().Get("continue") {
			case "":
				obsJSON(t, w, obsPage("ReplicaSet", "apps/v1", "next", foreign, nonController, previous, duplicate))
			case "next":
				obsJSON(t, w, obsPage("ReplicaSet", "apps/v1", "", newRS))
			default:
				t.Fatal(r.URL)
			}
		default:
			t.Fatal(r.URL)
		}
	})
	if got := releaseProgress(t.Context(), client, obsItem(dep), receipt); got != "新版副本就绪 1/3" || pages != 2 {
		t.Fatalf("progress %q, pages %d", got, pages)
	}
	dep.SetGeneration(receipt.Generation + 1)
	annotations := dep.GetAnnotations()
	if annotations == nil {
		annotations = map[string]string{}
	}
	annotations[releaseRSRevisionKey] = "2"
	dep.SetAnnotations(annotations)
	status["observedGeneration"] = dep.GetGeneration()
	if got := releaseProgress(t.Context(), client, obsItem(dep), receipt); got != "新版副本就绪 1/3" {
		t.Fatalf("控制器补写修订注解后本次模板仍须显示就绪数，实际为 %q", got)
	}
	status["conditions"] = []any{map[string]any{"type": "Progressing", "status": "False", "reason": "ProgressDeadlineExceeded", "message": "private-test-value"}}
	if got := releaseProgress(t.Context(), client, obsItem(dep), receipt); !strings.Contains(got, "进度期限") || strings.Contains(got, "private") {
		t.Fatal(got)
	}
	newRS.SetGeneration(5)
	if got := releaseProgress(t.Context(), client, obsItem(dep), receipt); !strings.Contains(got, "等待新版 ReplicaSet") {
		t.Fatal(got)
	}
}

func TestReleaseObservationIdentity(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*unstructured.Unstructured)
		want   string
	}{
		{"recreated", func(o *unstructured.Unstructured) { o.SetUID("same-name-new-uid") }, "重建"},
		{"unobserved controller annotation", func(o *unstructured.Unstructured) { o.SetGeneration(5) }, "等待控制器"},
		{"old snapshot", func(o *unstructured.Unstructured) { o.SetGeneration(3) }, "等待集群"},
		{"unobserved", func(o *unstructured.Unstructured) { o.Object["status"] = map[string]any{} }, "等待控制器"},
		{"new template", func(o *unstructured.Unstructured) {
			_ = unstructured.SetNestedStringMap(o.Object, map[string]string{"build": "different"}, "spec", "template", "metadata", "labels")
		}, "模板已被替换"},
		{"deleted", func(o *unstructured.Unstructured) { now := metav1.Now(); o.SetDeletionTimestamp(&now) }, "正在删除"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dep := obsTestObject("Deployment", "api", "api:v2")
			receipt := receiptForRelease(dep)
			tc.change(dep)
			client := obsTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != obsDeploymentPath {
					t.Fatalf("unexpected child query %s", r.URL)
				}
				obsJSON(t, w, dep)
			})
			if got := releaseProgress(t.Context(), client, obsItem(dep), receipt); !strings.Contains(got, tc.want) {
				t.Fatal(got)
			}
		})
	}
}

func TestReleaseObservationStatefulAndDaemonStrategies(t *testing.T) {
	for _, tc := range []struct {
		kind, strategy, want string
	}{
		{"StatefulSet", "RollingUpdate", "partition=2），自动更新目标 1 个副本，已更新副本 1/3，整体就绪副本 3/3"},
		{"StatefulSet", "OnDelete", "OnDelete），旧 Pod 删除后使用新模板，已更新副本 1/3"},
		{"StatefulSet", "Recreate", "重建更新"},
		{"DaemonSet", "RollingUpdate", "已更新节点 1/3，整体就绪节点 3/3"},
		{"DaemonSet", "OnDelete", "OnDelete），旧 Pod 删除后使用新模板，已更新节点 1/3"},
	} {
		t.Run(tc.kind+tc.strategy, func(t *testing.T) {
			obj := obsTestObject(tc.kind, "api", "api:v2")
			_ = unstructured.SetNestedMap(obj.Object, map[string]any{
				"type": tc.strategy, "rollingUpdate": map[string]any{"partition": int64(2)},
			}, "spec", "updateStrategy")
			obj.Object["status"] = map[string]any{"observedGeneration": int64(4), "readyReplicas": int64(3), "updatedReplicas": int64(1),
				"desiredNumberScheduled": int64(3), "numberReady": int64(3), "updatedNumberScheduled": int64(1)}
			client := obsTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/apis/apps/v1/namespaces/orders/"+strings.ToLower(tc.kind)+"s/api" {
					t.Fatal(r.URL)
				}
				obsJSON(t, w, obj)
			})
			if got := releaseProgress(t.Context(), client, obsItem(obj), receiptForRelease(obj)); !strings.Contains(got, tc.want) {
				t.Fatal(got)
			}
		})
	}
}

func TestReleaseObservationJobAndCronJob(t *testing.T) {
	job := obsTestObject("Job", "run", "job:v1")
	jobClient := obsTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/apis/batch/v1/namespaces/orders/jobs/run" {
			t.Fatal(r.URL)
		}
		obsJSON(t, w, job)
	})
	for _, tc := range []struct{ condition, want string }{
		{"", "等待完成"}, {"FailureTarget", "等待终态"}, {"SuccessCriteriaMet", "等待终态"},
		{"Failed", "Job 执行失败"}, {"Complete", "Job 执行已完成"}, {"Suspended", "Job 已暂停"},
	} {
		job.Object["status"] = map[string]any{"active": int64(1), "failed": int64(1),
			"conditions": []any{map[string]any{"type": tc.condition, "status": "True"}}}
		if got := releaseProgress(t.Context(), jobClient, obsItem(job), receiptForRelease(job)); !strings.Contains(got, tc.want) {
			t.Errorf("%s returned %q", tc.condition, got)
		}
	}
	cron := obsTestObject("CronJob", "schedule", "job:v1")
	_ = unstructured.SetNestedField(cron.Object, true, "spec", "suspend")
	cron.Object["status"] = map[string]any{"lastScheduleTime": "2026-12-01T08:05:00Z"}
	job.SetOwnerReferences([]metav1.OwnerReference{*metav1.NewControllerRef(cron, cron.GroupVersionKind())})
	job.Object["status"] = map[string]any{"conditions": []any{map[string]any{"type": "Complete", "status": "True"}}}
	job.SetCreationTimestamp(metav1.NewTime(time.Unix(20, 0)))
	older := job.DeepCopy()
	older.SetUID("older")
	older.SetName("earlier")
	older.SetCreationTimestamp(metav1.NewTime(time.Unix(10, 0)))
	older.Object["status"] = map[string]any{"active": int64(1)}
	foreign := job.DeepCopy()
	foreign.SetName("unrelated")
	foreign.SetCreationTimestamp(metav1.NewTime(time.Unix(30, 0)))
	refs := foreign.GetOwnerReferences()
	refs[0].UID = types.UID("previous-cron-uid")
	foreign.SetOwnerReferences(refs)
	client := obsTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/apis/batch/v1/namespaces/orders/cronjobs/schedule":
			obsJSON(t, w, cron)
		case "/apis/batch/v1/namespaces/orders/jobs":
			obsJSON(t, w, obsPage("Job", "batch/v1", "", foreign, job, older))
		default:
			t.Fatal(r.URL)
		}
	})
	got := releaseProgress(t.Context(), client, obsItem(cron), receiptForRelease(cron))
	if !strings.Contains(got, "调度已暂停") || !strings.Contains(got, "08:05:00Z") ||
		!strings.Contains(got, "活跃 Job 1，最近关联 Job run（Job 执行已完成）") {
		t.Fatal(got)
	}
}

func TestReleaseObservationPVCAndPolicy(t *testing.T) {
	pvc := obsTestObject("PersistentVolumeClaim", "data", "")
	client := obsTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/namespaces/orders/persistentvolumeclaims/data" {
			t.Fatal(r.URL)
		}
		obsJSON(t, w, pvc)
	})
	for phase, want := range map[string]string{"Pending": "等待绑定", "Bound": "已绑定", "Lost": "丢失"} {
		pvc.Object["status"] = map[string]any{"phase": phase}
		if got := releaseProgress(t.Context(), client, obsItem(pvc), receiptForRelease(pvc)); !strings.Contains(got, want) {
			t.Fatal(got)
		}
	}
	policy := obsTestObject("NetworkPolicy", "ingress", "")
	if got := releaseProgress(t.Context(), nil, obsItem(policy), receiptForRelease(policy)); !strings.Contains(got, "API 已接纳") {
		t.Fatal(got)
	}
}
