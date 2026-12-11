package main

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func diagnosticTestCache() *inspectionCluster {
	c := &inspectionCluster{feeds: make(map[string]*inspectionFeed)}
	for _, r := range inspectionResources {
		c.feeds[r.kind] = &inspectionFeed{state: "current", objects: make(map[string]inspectedObject),
			checkpoint: time.Unix(100, 0).UTC(), namespaceChanges: make(map[string]time.Time)}
	}
	return c
}

func diagnosticTestObject(kind, ns, name, uid string, owner ...*unstructured.Unstructured) *unstructured.Unstructured {
	u := inspectionTestObject(kind, ns, name, uid, "1")
	for _, r := range inspectionResources {
		if r.kind == kind {
			u.SetAPIVersion(r.gvr.GroupVersion().String())
		}
	}
	var refs []metav1.OwnerReference
	for _, parent := range owner {
		refs = append(refs, *metav1.NewControllerRef(parent, parent.GroupVersionKind()))
	}
	u.SetOwnerReferences(refs)
	return u
}

func diagnosticTestPut(t *testing.T, c *inspectionCluster, u *unstructured.Unstructured) {
	t.Helper()
	for _, r := range inspectionResources {
		if r.kind == u.GetKind() {
			key, o, err := projectInspectionObject(r, u)
			if err != nil {
				t.Fatal(err)
			}
			c.feeds[r.kind].apply(key, o, u.GetResourceVersion(), false)
			return
		}
	}
	t.Fatalf("unknown test kind %s", u.GetKind())
}

func diagnosticTestEvent(t *testing.T, c *inspectionCluster, namespace, id string, target *unstructured.Unstructured) {
	t.Helper()
	u := diagnosticTestObject("Event", namespace, id, id)
	u.Object["involvedObject"] = map[string]any{"apiVersion": target.GetAPIVersion(), "kind": target.GetKind(),
		"namespace": target.GetNamespace(), "name": target.GetName(), "uid": string(target.GetUID())}
	u.Object["reason"], u.Object["type"] = "TestReason", "Warning"
	u.SetCreationTimestamp(metav1.NewTime(time.Unix(100, 0)))
	diagnosticTestPut(t, c, u)
}

func diagnosticTestTarget(u *unstructured.Unstructured) diagnosticTarget {
	return diagnosticTarget{u.GetKind(), u.GetNamespace(), u.GetName(), string(u.GetUID())}
}

func diagnosticTestPath(cluster int, u *unstructured.Unstructured) string {
	return "/api/diagnostics/resource?" + url.Values{"clusterId": {fmt.Sprint(cluster)}, "namespace": {u.GetNamespace()},
		"kind": {u.GetKind()}, "name": {u.GetName()}, "uid": {string(u.GetUID())}}.Encode()
}

func TestDiagnosticsAuthorizedSearchAndDeepLinks(t *testing.T) {
	db, admin, owner, _, group, account := delegationFixture(t)
	s := newInspection(t.Context(), newAuthService(db, ""))
	defer s.close()
	s.registerDiagnostics(admin.mux.(*http.ServeMux))
	for _, id := range []int64{1, 2, 3} {
		s.clusters[id] = diagnosticTestCache()
	}
	const search = "/api/diagnostics/search"
	for _, kind := range diagnosticWorkloads {
		diagnosticTestPut(t, s.cache(1), diagnosticTestObject(kind, "team", "orders-api", "dev-"+kind))
		diagnosticTestPut(t, s.cache(1), diagnosticTestObject(kind, "private", "a-orders-hidden", "hidden-"+kind))
	}
	dev := diagnosticTestObject("Deployment", "team", "orders-api", "dev-Deployment")
	qa := diagnosticTestObject("Deployment", "beta", "orders-api", "qa")
	hidden := diagnosticTestObject("Pod", "private", "pod", "hidden")
	node := diagnosticTestObject("Node", "", "node-1", "node-uid")
	for _, u := range []*unstructured.Unstructured{hidden, node, diagnosticTestObject("ReplicaSet", "team", "orders-rs", "rs"),
		diagnosticTestObject("Pod", "team", "orders-pod", "pod")} {
		diagnosticTestPut(t, s.cache(1), u)
	}
	diagnosticTestPut(t, s.cache(2), qa)
	diagnosticTestPut(t, s.cache(3), diagnosticTestObject("Job", "team", "orders-api", "other"))
	diagnosticTestEvent(t, s.cache(1), "default", "node-event", node)
	foreignNode := node.DeepCopy()
	foreignNode.SetAPIVersion("example.test/v1")
	diagnosticTestEvent(t, s.cache(1), "default", "foreign-node-event", foreignNode)

	member := newBrowser(t, admin.mux)
	identityRequest(t, member, "GET", search, nil, 401)
	identityRequest(t, member, "GET", diagnosticTestPath(1, dev), nil, 401)
	identityRequest(t, member, "POST", "/api/auth/login", map[string]string{"username": account.Username, "password": identityTestPassword}, 200)
	member.readSession(t)
	for _, b := range []*authBrowser{member, admin} {
		resp := decodeIdentity[diagnosticSearchResult](t, identityRequest(t, b, "GET", search, nil, 200))
		if resp.Total != 0 || resp.Items == nil || len(resp.Issues) != 0 {
			t.Fatalf("empty grants returned %#v", resp)
		}
		identityRequest(t, b, "GET", diagnosticTestPath(1, dev), nil, 404)
	}
	identityRequest(t, admin, "PUT", identityMemberPath(group.ID, account.ID), struct{}{}, 204)
	grantPath := fmt.Sprintf("/api/groups/%d/scopes/", group.ID)
	for id, ns := range map[string]string{"1": "team", "2": "beta"} {
		identityRequest(t, admin, "PUT", grantPath+id, map[string]string{"scope": "namespace", "namespace": ns}, 204)
	}
	read := func(query string) diagnosticSearchResult {
		return decodeIdentity[diagnosticSearchResult](t, identityRequest(t, member, "GET", search+query, nil, 200))
	}
	var kinds, uids []string
	for page := 1; page <= 3; page++ {
		r := read(fmt.Sprintf("?q=OrDeRs&page=%d&pageSize=2", page))
		if r.Total != 6 || r.Page != page || len(r.Items) != 2 || len(r.Issues) != 0 {
			t.Fatalf("page %d: %#v", page, r)
		}
		for _, hit := range r.Items {
			if hit.Name != "orders-api" || hit.ClusterName == "" || slices.Contains(uids, hit.UID) {
				t.Fatalf("wrong or repeated result %#v", hit)
			}
			kinds, uids = append(kinds, hit.Kind), append(uids, hit.UID)
		}
	}
	if !slices.Equal(kinds, []string{"CronJob", "DaemonSet", "Deployment", "Job", "StatefulSet", "Deployment"}) ||
		!slices.Equal(uids[5:], []string{"qa"}) {
		t.Fatalf("pagination included hidden data or lost identities: %v %v", kinds, uids)
	}
	for _, query := range []string{"?clusterId=2", "?namespace=beta", "?clusterId=1&kind=Job&q=api"} {
		if r := read(query); r.Total != 1 || len(r.Items) != 1 {
			t.Fatalf("%s returned %#v", query, r)
		}
	}
	if r := read("?page=2147483647&pageSize=100"); r.Total != 6 || len(r.Items) != 0 {
		t.Fatal("out-of-range page or overflow")
	}
	stale := s.cache(1).feeds["Deployment"]
	stale.failed(false)
	stale.namespaceChanges["team"], stale.namespaceChanges["private"] = time.Unix(200, 0), time.Unix(300, 0)
	stale.lastChange = stale.namespaceChanges["private"]
	s.cache(1).feeds["CronJob"].failed(true)
	partial := read("?clusterId=1")
	if partial.Total != 4 || len(partial.Issues) != 2 || partial.Issues[0].State != "stale" ||
		!partial.Issues[0].DataAt.Equal(time.Unix(200, 0)) || partial.Issues[1].State != "unavailable" || partial.Issues[1].DataAt != nil {
		t.Fatalf("wrong snapshot counts or scope timestamps: %#v", partial)
	}
	if r := read("?namespace=private"); r.Total != 0 || len(r.Issues) != 0 {
		t.Fatal("out-of-scope namespace leaks a count or cache state")
	}
	resource := func(b *authBrowser, id int, u *unstructured.Unstructured) diagnosticDetail {
		return decodeIdentity[diagnosticDetail](t, identityRequest(t, b, "GET", diagnosticTestPath(id, u), nil, 200))
	}
	got := resource(member, 1, dev)
	if got.Instance != "observed" || got.UID != string(dev.GetUID()) || got.Sources[0].State != "stale" {
		t.Fatal("authorized detail lost instance or source information")
	}
	identityRequest(t, member, "GET", diagnosticTestPath(1, hidden), nil, 404)
	identityRequest(t, member, "GET", diagnosticTestPath(1, node), nil, 404)
	missing := diagnosticTestObject("Pod", "team", "missing", "missing")
	identityRequest(t, member, "GET", diagnosticTestPath(1, missing), nil, 404)
	nodeView := resource(owner, 1, node)
	if len(nodeView.Events) != 1 || nodeView.Events[0].UID != "node-event" {
		t.Fatal("whole-cluster owner cannot use a Node link")
	}
	for _, query := range []string{"?clusterId=0", "?page=0", "?pageSize=101", "?namespace=Bad", "?kind=ReplicaSet"} {
		identityRequest(t, member, "GET", search+query, nil, 400)
	}
	for _, path := range []string{strings.Replace(diagnosticTestPath(1, dev), "uid=dev-Deployment", "uid=", 1),
		diagnosticTestPath(1, diagnosticTestObject("ReplicaSet", "team", "orders-rs", "rs")),
		diagnosticTestPath(1, diagnosticTestObject("Node", "team", "node-1", "node-uid"))} {
		identityRequest(t, member, "GET", path, nil, 400)
	}
	identityRequest(t, admin, "DELETE", grantPath+"2", map[string]string{"scope": "namespace", "namespace": "beta"}, 204)
	denied := identityRequest(t, member, "GET", diagnosticTestPath(2, qa), nil, 404)
	unknown := identityRequest(t, member, "GET", diagnosticTestPath(99, qa), nil, 404)
	if denied.Body.String() != unknown.Body.String() || read("?kind=Deployment").Total != 1 {
		t.Fatal("old session retained or disclosed revoked access")
	}
	identityRequest(t, member, "GET", search+"?clusterId=2", nil, 404)
}

func TestDiagnosticsControllerChainsAndUIDEvents(t *testing.T) {
	cache := diagnosticTestCache()
	scope := scopeSummary{ClusterID: 1, Namespaces: []string{"app"}}
	for _, kind := range diagnosticWorkloads {
		t.Run(kind, func(t *testing.T) {
			name := strings.ToLower(kind)
			root := diagnosticTestObject(kind, "app", name, "root-"+kind)
			staleRoot := diagnosticTestObject(kind, "app", name, "old-"+kind)
			controller := root
			if kind == "Deployment" || kind == "CronJob" {
				bridgeKind := "ReplicaSet"
				if kind == "CronJob" {
					bridgeKind = "Job"
				}
				controller = diagnosticTestObject(bridgeKind, "app", "bridge-"+name, "bridge-"+kind, root)
				staleBridge := diagnosticTestObject(bridgeKind, "app", controller.GetName(), "old-bridge", root)
				otherBridge := diagnosticTestObject(bridgeKind, "app", "orphan-"+name, "orphan-"+kind, staleRoot)
				diagnosticTestPut(t, cache, controller)
				diagnosticTestPut(t, cache, otherBridge)
				diagnosticTestPut(t, cache, diagnosticTestObject("Pod", "app", name+"-old-bridge", "old-pod", staleBridge))
				diagnosticTestPut(t, cache, diagnosticTestObject("Pod", "app", name+"-old-parent", "orphan-pod", otherBridge))
			}
			pod := diagnosticTestObject("Pod", "app", name+"-pod", "pod-"+kind, controller)
			pod.Object["status"] = map[string]any{"phase": "Running", "containerStatuses": []any{
				map[string]any{"name": "main", "restartCount": int64(2)},
			}}
			weakRef := diagnosticTestObject("Pod", "app", name+"-weak", "weak-"+kind, controller)
			refs := weakRef.GetOwnerReferences()
			refs[0].Controller = new(false)
			weakRef.SetOwnerReferences(refs)
			foreign := controller.DeepCopy()
			foreign.SetAPIVersion("example.test/v1")
			wrongName := controller.DeepCopy()
			wrongName.SetName("another-name")
			for _, obj := range []*unstructured.Unstructured{root, pod, weakRef,
				diagnosticTestObject("Pod", "other", name+"-cross", "cross", controller),
				diagnosticTestObject("Pod", "app", name+"-foreign", "foreign", foreign),
				diagnosticTestObject("Pod", "app", name+"-other-name", "wrong-name", wrongName),
				diagnosticTestObject("Pod", "app", name+"-ambiguous", "ambiguous", controller, staleRoot)} {
				diagnosticTestPut(t, cache, obj)
			}
			noUID := root.DeepCopy()
			noUID.SetUID("")
			diagnosticTestEvent(t, cache, "app", "event-"+name, root)
			diagnosticTestEvent(t, cache, "app", "old-event-"+name, staleRoot)
			diagnosticTestEvent(t, cache, "app", "pod-event-"+name, pod)
			diagnosticTestEvent(t, cache, "other", "bad-ns-"+name, root)
			diagnosticTestEvent(t, cache, "app", "no-uid-"+name, noUID)
			d := cache.diagnosticDetail(scope, diagnosticTestTarget(root))
			if d.Instance != "observed" || len(d.Pods) != 1 || d.Pods[0].UID != "pod-"+kind ||
				d.Pods[0].Status.Phase != "Running" || d.Pods[0].Restarts == nil || *d.Pods[0].Restarts != 2 ||
				len(d.Events) != 1 || d.Events[0].UID != "event-"+name {
				t.Fatalf("unexpected workload relations: %#v", d)
			}
			p := cache.diagnosticDetail(scope, diagnosticTestTarget(pod))
			if len(p.Events) != 1 || p.Events[0].UID != "pod-event-"+name || len(p.Containers) != 1 {
				t.Fatalf("unexpected Pod detail: %#v", p)
			}
			old := cache.diagnosticDetail(scope, diagnosticTestTarget(staleRoot))
			if old.Instance != "replaced" || old.Status != nil || len(old.Pods)+len(old.Containers) != 0 ||
				len(old.Events) != 1 || old.Events[0].UID != "old-event-"+name {
				t.Fatal("old UID link picked up current instance data or lost its retained event")
			}
		})
	}
}

func TestDiagnosticsPartialFeedsAndRecreation(t *testing.T) {
	cache := diagnosticTestCache()
	scope := scopeSummary{Whole: true, ClusterID: 1}
	old := diagnosticTestObject("Deployment", "app", "orders", "old")
	current := diagnosticTestObject("Deployment", "app", "orders", "new")
	rs := diagnosticTestObject("ReplicaSet", "app", "orders-rs", "rs-new", current)
	pod := diagnosticTestObject("Pod", "app", "orders-pod", "pod-new", rs)
	for _, o := range []*unstructured.Unstructured{old, current, rs, pod} {
		diagnosticTestPut(t, cache, o)
	}
	diagnosticTestEvent(t, cache, "app", "old-event", old)
	diagnosticTestEvent(t, cache, "app", "current-event", current)
	detail := func(o *unstructured.Unstructured) diagnosticDetail {
		return cache.diagnosticDetail(scope, diagnosticTestTarget(o))
	}
	cache.feeds["ReplicaSet"].failed(false)
	d := detail(current)
	if len(d.Pods) != 1 || len(d.Sources) != 4 || d.Sources[3].Kind != "ReplicaSet" || d.Sources[3].State != "stale" {
		t.Fatal("stale ownership chain not qualified")
	}
	cache.feeds["ReplicaSet"].failed(true)
	d = detail(current)
	if len(d.Pods) != 0 || d.Sources[3].State != "unavailable" || len(d.Events) != 1 || d.Status == nil {
		t.Fatal("missing bridge was guessed or hid independent information")
	}
	cache.feeds["Deployment"].failed(false)
	if d = detail(old); d.Instance != "unconfirmed" || d.Status != nil || len(d.Events) != 1 || d.Events[0].UID != "old-event" {
		t.Fatal("stale mismatched UID reported a definitive replacement")
	}
	cache.feeds["Deployment"].failed(true)
	if d = detail(current); d.Instance != "unconfirmed" || d.Status != nil || d.Sources[0].State != "unavailable" {
		t.Fatal("discarded root still exposed resource state")
	}
	cache.feeds["Deployment"] = diagnosticTestCache().feeds["Deployment"]
	if d = detail(old); d.Instance != "missing" || len(d.Events) != 1 || d.Events[0].UID != "old-event" {
		t.Fatal("retained event lost with deleted root")
	}
	cache.feeds["Event"].failed(true)
	if d = detail(old); len(d.Events) != 0 || d.Sources[1].State != "unavailable" {
		t.Fatal("discarded events still visible")
	}
	if d = (*inspectionCluster)(nil).diagnosticDetail(scope, diagnosticTestTarget(current)); d.Instance != "unconfirmed" ||
		d.Sources[0].State != "syncing" || d.Status != nil || d.Events == nil {
		t.Fatal("first sync incorrectly reported a confirmed absence")
	}
}

func TestDiagnosticsContainerTypesAndResourceStatus(t *testing.T) {
	cache := diagnosticTestCache()
	root := diagnosticTestObject("Pod", "app", "orders", "p")
	root.Object["spec"] = map[string]any{
		"containers":     []any{map[string]any{"name": "main"}, map[string]any{"name": "pending"}},
		"initContainers": []any{map[string]any{"name": "init"}}, "ephemeralContainers": []any{map[string]any{"name": "debug"}},
	}
	root.Object["status"] = map[string]any{"phase": "Running", "conditions": []any{map[string]any{"type": "Ready", "status": "False"}},
		"containerStatuses": []any{map[string]any{"name": "main", "ready": true, "restartCount": int64(0), "state": map[string]any{"running": map[string]any{}}}},
		"initContainerStatuses": []any{map[string]any{"name": "init", "ready": false, "restartCount": int64(3),
			"state": map[string]any{"terminated": map[string]any{"reason": "Error", "exitCode": int64(1), "message": "private details"}}}},
		"ephemeralContainerStatuses": []any{map[string]any{"name": "debug", "restartCount": int64(2),
			"state": map[string]any{"waiting": map[string]any{"reason": "ImagePullBackOff"}}}},
	}
	diagnosticTestPut(t, cache, root)
	p := cache.feeds["Pod"].objects["app/orders"].diag
	if p.status.Phase != "Running" || p.status.Ready == nil || *p.status.Ready || len(p.containers) != 4 {
		t.Fatalf("wrong Pod status: %#v", p)
	}
	main, pending, init, ephemeral := p.containers[0], p.containers[1], p.containers[2], p.containers[3]
	if main.Type != "app" || main.State != "running" || *main.Restarts != 0 || pending.Restarts != nil || pending.State != "Unknown" ||
		init.Type != "init" || init.State != "terminated" || *init.ExitCode != 1 || *init.Restarts != 3 ||
		ephemeral.Type != "ephemeral" || ephemeral.Reason != "ImagePullBackOff" || *ephemeral.Restarts != 2 ||
		diagnosticRestarts(p.containers) != nil || *diagnosticRestarts([]diagnosticContainer{main, init, ephemeral}) != 5 {
		t.Fatal("container types, unknown counts or total restarts incorrect")
	}
	for _, tc := range []struct {
		kind, want   string
		spec, status map[string]any
	}{
		{"Node", "NotReady", nil, map[string]any{"conditions": []any{map[string]any{"type": "Ready", "status": "False"}}}},
		{"Deployment", "Progressing", map[string]any{"replicas": int64(3)}, map[string]any{"readyReplicas": int64(2)}},
		{"StatefulSet", "Ready", map[string]any{"replicas": int64(2)}, map[string]any{"readyReplicas": int64(2)}},
		{"DaemonSet", "Progressing", nil, map[string]any{"desiredNumberScheduled": int64(2), "numberReady": int64(2), "numberAvailable": int64(1)}},
		{"Job", "Failed", nil, map[string]any{"conditions": []any{map[string]any{"type": "Failed", "status": "True", "reason": "BackoffLimitExceeded"}}}},
		{"Job", "Running", nil, map[string]any{"active": int64(1), "failed": int64(2)}},
		{"CronJob", "Suspended", map[string]any{"schedule": "* * * * *", "suspend": true}, map[string]any{}},
	} {
		ns := "app"
		if tc.kind == "Node" {
			ns = ""
		}
		u := diagnosticTestObject(tc.kind, ns, "obj", "u")
		u.Object["spec"], u.Object["status"] = tc.spec, tc.status
		diagnosticTestPut(t, cache, u)
		if got := cache.feeds[tc.kind].objects[ns+"/obj"].diag.status.Phase; got != tc.want {
			t.Errorf("%s phase %s, want %s", tc.kind, got, tc.want)
		}
	}
}

func TestDiagnosticsObservedReplicaCounts(t *testing.T) {
	u := diagnosticTestObject("Deployment", "orders", "api", "d")
	u.SetGeneration(2)
	u.Object["spec"] = map[string]any{"replicas": int64(3)}
	project := func() diagnosticStatus { return projectDiagnostics(inspectionResource{kind: "Deployment"}, u).status }
	if s := project(); s.Phase != "Reconciling" || s.ReadyCount != nil || s.Available != nil {
		t.Fatal("unobserved status was presented as zero")
	}
	u.Object["status"] = map[string]any{"observedGeneration": int64(1), "readyReplicas": int64(3), "availableReplicas": int64(3)}
	if s := project(); s.Phase != "Reconciling" {
		t.Fatal("an old generation was used to confirm the new desired state")
	}
	u.Object["status"] = map[string]any{"observedGeneration": int64(2)}
	if s := project(); s.Phase != "Progressing" || s.ReadyCount == nil || *s.ReadyCount != 0 || s.Available == nil || *s.Available != 0 {
		t.Fatal("omitted zero counters in an observed Kubernetes status were not interpreted")
	}
	u.Object["spec"] = map[string]any{"replicas": int64(0)}
	if s := project(); s.Phase != "ScaledDown" {
		t.Fatal("scaled-to-zero workload status incorrect")
	}
}
