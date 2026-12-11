package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

func obsTestRollback(dep *unstructured.Unstructured, revision string) releaseItem {
	item := obsItem(dep)
	item.Mode = "rollback"
	item.Rollback = &releaseRollback{ClusterID: item.ClusterID, Namespace: item.Namespace, Name: item.Name,
		UID: string(dep.GetUID()), ResourceVersion: dep.GetResourceVersion(), Revision: revision}
	return item
}

func obsTestFailure(t *testing.T, w http.ResponseWriter, code int, reason metav1.StatusReason) {
	t.Helper()
	w.WriteHeader(code)
	obsJSON(t, w, metav1.Status{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"}, Status: metav1.StatusFailure,
		Code: int32(code), Reason: reason, Message: "private-upstream-message",
	})
}

func TestReleaseRollbackRevisions(t *testing.T) {
	dep := obsTestObject("Deployment", "api", "api:v10")
	older := obsTestRS(dep, "old", "2", "api:v2", 2)
	newer := obsTestRS(dep, "new", "10", "api:v10", 1)
	_ = unstructured.SetNestedField(older.Object, "private-template-value", "spec", "template", "metadata", "annotations", "private")
	foreign := obsTestRS(dep, "foreign", "99", "private-foreign-image", 3)
	refs := foreign.GetOwnerReferences()
	refs[0].UID = "previous-deployment-uid"
	foreign.SetOwnerReferences(refs)
	inOtherNamespace := obsTestRS(dep, "other-ns", "98", "ignored", 3)
	inOtherNamespace.SetNamespace("other")
	duplicate := obsTestRS(dep, "another", "3", "api:v3", 0)
	malformed := obsTestRS(dep, "bad-template", "5", "api:v5", 0)
	delete(malformed.Object, "spec")
	pruned := obsTestRS(dep, "deleting", "6", "api:v6", 0)
	now := metav1.Now()
	pruned.SetDeletionTimestamp(&now)
	failPage := false
	client := obsTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Fatal(r.Method)
		}
		switch r.URL.Path {
		case obsDeploymentPath:
			obsJSON(t, w, dep)
		case obsRSPath:
			if r.URL.Query().Get("continue") == "" {
				obsJSON(t, w, obsPage("ReplicaSet", "apps/v1", "p2", older, foreign, duplicate, malformed, pruned))
			} else if failPage {
				obsTestFailure(t, w, 403, metav1.StatusReasonForbidden)
			} else {
				obsJSON(t, w, obsPage("ReplicaSet", "apps/v1", "", inOtherNamespace, newer,
					obsTestRS(dep, "bad-revision", "05", "ignored", 0), obsTestRS(dep, "duplicate", "3", "ignored", 0)))
			}
		default:
			t.Fatal(r.URL)
		}
	})
	list, err := releaseRevisions(t.Context(), client, "orders", "api", "api-uid")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(list)
	want := `{"uid":"api-uid","resourceVersion":"rv-20","revisions":[{"revision":"10","image":"api:v10"},{"revision":"2","image":"api:v2"}]}`
	if err != nil || string(raw) != want {
		t.Fatal(string(raw), err)
	}
	failPage = true
	list, err = releaseRevisions(t.Context(), client, "orders", "api", "api-uid")
	var problem *authProblem
	if !errors.As(err, &problem) || problem.status != 403 || strings.Contains(err.Error(), "private") || len(list.Revisions) != 0 {
		t.Fatalf("partial or unsafe revision list: %+v, %v", list, err)
	}
	dep.SetUID("new-uid")
	if _, err := releaseRevisions(t.Context(), client, "orders", "api", "api-uid"); err != releaseObjectRebuilt {
		t.Fatal(err)
	}
}

func TestReleaseRollbackAtomicPatchAndReceipt(t *testing.T) {
	for _, existing := range []bool{false, true} {
		name := "first annotation"
		if existing {
			name = "preserve existing annotations"
		}
		t.Run(name, func(t *testing.T) {
			dep := obsTestObject("Deployment", "api", "api:v10")
			if existing {
				dep.SetAnnotations(map[string]string{"team": "orders", releaseMarkerKey: "earlier-operation"})
			}
			dep.SetLabels(map[string]string{"outside-template": "keep"})
			_ = unstructured.SetNestedField(dep.Object, int64(8), "spec", "revisionHistoryLimit")
			old := obsTestRS(dep, "old-rs", "2", "api:v2", 1)
			old.SetAnnotations(map[string]string{releaseRSRevisionKey: "2", "rs-only": "history"})
			_ = unstructured.SetNestedStringMap(old.Object, map[string]string{"template-only": "restore"}, "spec", "template", "metadata", "annotations")
			_ = unstructured.SetNestedSlice(old.Object, []any{map[string]any{"name": "data", "emptyDir": map[string]any{}}}, "spec", "template", "spec", "volumes")
			template, _, _ := unstructured.NestedMap(old.Object, "spec", "template")
			unstructured.RemoveNestedField(template, "metadata", "labels", "pod-template-hash")
			writes := 0
			client := obsTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == "GET" && r.URL.Path == "/apis/apps/v1":
					obsJSON(t, w, metav1.APIResourceList{TypeMeta: metav1.TypeMeta{Kind: "APIResourceList", APIVersion: "v1"}, GroupVersion: "apps/v1",
						APIResources: []metav1.APIResource{{Name: "deployments", Kind: "Deployment", Namespaced: true, Verbs: metav1.Verbs{"get", "patch"}},
							{Name: "replicasets", Kind: "ReplicaSet", Namespaced: true, Verbs: metav1.Verbs{"list"}}}})
				case r.Method == "GET" && r.URL.Path == obsDeploymentPath:
					obsJSON(t, w, dep)
				case r.Method == "GET" && r.URL.Path == obsRSPath:
					obsJSON(t, w, obsPage("ReplicaSet", "apps/v1", "", old))
				case r.Method == "PATCH" && r.URL.Path == obsDeploymentPath:
					writes++
					if r.Header.Get("Content-Type") != string(types.JSONPatchType) || r.URL.Query().Has("force") {
						t.Fatalf("unexpected patch %s %s", r.Header.Get("Content-Type"), r.URL)
					}
					var ops []releaseRollbackOp
					if err := json.NewDecoder(r.Body).Decode(&ops); err != nil {
						t.Fatal(err)
					}
					markerOp := releaseRollbackOp{"add", "/metadata/annotations", map[string]any{"ops.kubeatlas.io/operation": "operation-2"}}
					if existing {
						markerOp = releaseRollbackOp{"add", "/metadata/annotations/ops.kubeatlas.io~1operation", "operation-2"}
					}
					want := []releaseRollbackOp{{"test", "/metadata/uid", "api-uid"}, {"test", "/metadata/resourceVersion", "rv-20"},
						{"replace", "/spec/template", template}, markerOp}
					if !reflect.DeepEqual(ops, want) {
						t.Fatalf("unexpected patch operations: %+v", ops)
					}
					_ = unstructured.SetNestedMap(dep.Object, template, "spec", "template")
					_ = unstructured.SetNestedField(dep.Object, "operation-2", "metadata", "annotations", releaseMarkerKey)
					dep.SetResourceVersion("rv-from-api")
					dep.SetGeneration(7)
					obsJSON(t, w, dep)
				default:
					t.Fatalf("%s %s", r.Method, r.URL)
				}
			})
			list, err := releaseRevisions(t.Context(), client, "orders", "api", "api-uid")
			if err != nil || len(list.Revisions) != 1 {
				t.Fatal(list, err)
			}
			item := obsTestRollback(dep, list.Revisions[0].Revision)
			item.Rollback.ResourceVersion = list.ResourceVersion
			receipt, err := writeRelease(t.Context(), client, item, "operation-2")
			if err != nil || writes != 1 || receipt != receiptForRelease(dep) || receipt.Generation != 7 ||
				receipt.ResourceVersion != "rv-from-api" || receipt.TemplateHash != receiptForRelease(old).TemplateHash {
				t.Fatalf("receipt %+v, writes %d, err %v", receipt, writes, err)
			}
			if got := releaseProgress(t.Context(), client, item, receipt); !strings.Contains(got, "等待控制器") {
				t.Fatal(got)
			}
			_ = unstructured.SetNestedField(dep.Object, int64(7), "status", "observedGeneration")
			if got := releaseProgress(t.Context(), client, item, receipt); got != "新版副本就绪 1/3" {
				t.Fatal(got)
			}
		})
	}
}

func TestReleaseRollbackRejectsStaleSelection(t *testing.T) {
	for _, tc := range []struct{ scenario, want string }{
		{"recreated", "重建"}, {"stale version", "并发修改"}, {"missing version", "缺少"}, {"pruned", "已清理"},
		{"foreign", "已清理"}, {"ambiguous", "多个 ReplicaSet"}, {"invalid template", "模板不完整"},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			dep := obsTestObject("Deployment", "api", "api:v10")
			item := obsTestRollback(dep, "2")
			old := obsTestRS(dep, "old", "2", "api:v2", 0)
			sets := []*unstructured.Unstructured{old}
			switch tc.scenario {
			case "recreated":
				dep.SetUID("other-uid")
			case "stale version":
				dep.SetResourceVersion("rv-newer")
			case "missing version":
				item.Rollback.ResourceVersion = ""
			case "pruned":
				sets = nil
			case "foreign":
				old.SetOwnerReferences(nil)
			case "ambiguous":
				sets = append(sets, obsTestRS(dep, "second", "2", "api:other", 0))
			case "invalid template":
				delete(old.Object, "spec")
			}
			client := obsTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == "GET" && r.URL.Path == obsDeploymentPath:
					obsJSON(t, w, dep)
				case r.Method == "GET" && r.URL.Path == obsRSPath:
					obsJSON(t, w, obsPage("ReplicaSet", "apps/v1", "", sets...))
				default:
					t.Fatalf("unexpected mutation %s %s", r.Method, r.URL)
				}
			})
			receipt, err := writeReleaseRollback(t.Context(), client, item, "marker")
			if err == nil || !strings.Contains(err.Error(), tc.want) || receipt != (releaseReceipt{}) || errors.Is(err, errReleaseUncertain) {
				t.Fatalf("receipt %+v, err %v", receipt, err)
			}
		})
	}
}

func TestReleaseRollbackWriteFailures(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		code       int
		uncertain  bool
	}{
		{"concurrent update during patch", "并发修改", 422, false},
		{"concurrent recreation during patch", "重建", 422, false},
		{"admission refusal", "拒绝", 422, false},
		{"permission denied", "未授权", 403, false},
		{"lost response with retry header", "", 503, true},
		{"unusable response without marker", "", 200, true},
		{"unreadable successful response", "", 201, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dep := obsTestObject("Deployment", "api", "api:v10")
			item := obsTestRollback(dep, "2")
			old := obsTestRS(dep, "old", "2", "api:v2", 0)
			writes := 0
			client := obsTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == "GET" && r.URL.Path == obsDeploymentPath:
					obsJSON(t, w, dep)
				case r.Method == "GET" && r.URL.Path == obsRSPath:
					obsJSON(t, w, obsPage("ReplicaSet", "apps/v1", "", old))
				case r.Method == "PATCH" && r.URL.Path == obsDeploymentPath:
					writes++
					switch tc.name {
					case "concurrent update during patch":
						dep.SetResourceVersion("after-selection")
					case "concurrent recreation during patch":
						dep.SetUID("other-uid")
					}
					switch tc.code {
					case 422:
						obsTestFailure(t, w, 422, metav1.StatusReasonInvalid)
					case 403:
						obsTestFailure(t, w, 403, metav1.StatusReasonForbidden)
					case 503:
						w.Header().Set("Retry-After", "0")
						obsTestFailure(t, w, 503, metav1.StatusReasonServiceUnavailable)
					case 200:
						obsJSON(t, w, dep)
					case 201:
						w.WriteHeader(201)
						_, _ = w.Write([]byte("{"))
					}
				default:
					t.Fatalf("%s %s", r.Method, r.URL)
				}
			})
			receipt, err := writeReleaseRollback(t.Context(), client, item, "marker")
			if err == nil || writes != 1 || errors.Is(err, errReleaseUncertain) != tc.uncertain ||
				!strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "private") || receipt != (releaseReceipt{}) {
				t.Fatalf("writes %d, receipt %+v, err %v", writes, receipt, err)
			}
		})
	}
}

func TestReleaseObservationCancellation(t *testing.T) {
	for _, stage := range []string{"request", "client"} {
		t.Run(stage, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			dep := obsTestObject("Deployment", "api", "api:v2")
			item := obsTestRollback(dep, "2")
			var client *clusterClient
			client = obsTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if _, ok := r.Context().Deadline(); !ok {
					t.Fatal("missing Kubernetes request deadline")
				}
				switch r.URL.Path {
				case obsDeploymentPath:
					if r.Method != "GET" {
						t.Fatal("cancelled selection was written")
					}
					obsJSON(t, w, dep)
				case obsRSPath:
					if stage == "client" {
						client.close()
					} else {
						cancel()
					}
					select {
					case <-r.Context().Done():
					case <-time.After(time.Second):
						t.Fatal("upstream read outlived cancellation")
					}
					obsTestFailure(t, w, 503, metav1.StatusReasonServiceUnavailable)
				default:
					t.Fatal(r.URL)
				}
			})
			if _, err := writeReleaseRollback(ctx, client, item, "marker"); err == nil || errors.Is(err, errReleaseUncertain) {
				t.Fatal(err)
			}
		})
	}
}
