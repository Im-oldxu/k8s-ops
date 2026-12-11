package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/time/rate"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func metricTestObject(t *testing.T, kind, ns, name, uid string, created time.Time) inspectedObject {
	t.Helper()
	obj := inspectionTestObject(kind, ns, name, uid, "1")
	obj.SetCreationTimestamp(metav1.NewTime(created))
	if kind == "Node" {
		obj.Object["status"] = map[string]any{
			"allocatable": map[string]any{"cpu": "2", "memory": "4Gi"},
			"capacity":    map[string]any{"cpu": "8", "memory": "16Gi"},
		}
	} else {
		obj.Object["spec"] = map[string]any{
			"containers": []any{
				map[string]any{"name": "app", "resources": map[string]any{
					"limits": map[string]any{"cpu": "500m"}, "requests": map[string]any{"memory": "64Mi"}}},
				map[string]any{"name": "sidecar", "resources": map[string]any{"limits": map[string]any{"memory": "128Mi"}}},
			},
			"initContainers":      []any{map[string]any{"name": "init"}},
			"ephemeralContainers": []any{map[string]any{"name": "debug"}},
		}
	}
	for _, r := range inspectionResources {
		if r.kind == kind {
			_, projected, err := projectInspectionObject(r, obj)
			if err != nil {
				t.Fatal(err)
			}
			return projected
		}
	}
	t.Fatalf("unknown kind %s", kind)
	return inspectedObject{}
}

func metricTestCache(objects ...inspectedObject) *inspectionCluster {
	cache := &inspectionCluster{connection: "connected", feeds: map[string]*inspectionFeed{
		"Pod": {state: "current", objects: make(map[string]inspectedObject)}, "Node": {state: "current", objects: make(map[string]inspectedObject)},
	}}
	for _, obj := range objects {
		kind := "Pod"
		if obj.namespace == "" {
			kind = "Node"
		}
		cache.feeds[kind].objects[obj.namespace+"/"+obj.name] = obj
	}
	return cache
}

func metricTestStore(t *testing.T) *sql.DB {
	t.Helper()
	db, err := openStore(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	_, err = db.Exec(`INSERT INTO clusters (`+clusterColumns+`)
		VALUES (1,'dev','https://dev.test','connected','','','','',1,?,1)`, testKubeUID)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func requireMetricCount(t *testing.T, db *sql.DB, query string, want int, args ...any) {
	t.Helper()
	var n int
	if err := db.QueryRow(query, args...).Scan(&n); err != nil || n != want {
		t.Fatalf("count=%d want=%d err=%v (%s)", n, want, err, query)
	}
}

func TestMetricsSourceWindowAndContainerBinding(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	at := now.Add(-3*time.Second + 54321*time.Nanosecond)
	obj := metricTestObject(t, "Pod", "orders", "worker", "new", now.Add(-time.Minute))
	body := `{"metadata":{"name":"worker","namespace":"orders","creationTimestamp":"2099-01-01T00:00:00Z"},
		"timestamp":"` + at.Format(time.RFC3339Nano) + `","window":"15.5s","containers":[
		{"name":"app","usage":{"cpu":"125000000n","memory":"32Mi"}},
		{"name":"sidecar","usage":{"cpu":"0","memory":"64Mi"}},
		{"name":"init","usage":{"cpu":"bad","memory":"1Ki"}},
		{"name":"debug","usage":{"cpu":"2m","memory":"-1"}},
		{"name":"not-in-pod","usage":{"cpu":"1"}}]}`
	var item upstreamMetric
	if err := json.Unmarshal([]byte(body), &item); err != nil {
		t.Fatal(err)
	}
	samples := item.bind(1, "Pod", obj, now)
	if len(samples) != 4 {
		t.Fatalf("container samples=%d", len(samples))
	}
	a, b, init, debug := samples[0], samples[1], samples[2], samples[3]
	if !a.at.Equal(at) || a.window != 15500*time.Millisecond || a.UID != "new" || a.Container != "app" ||
		*a.usage.cpu != 0.125 || *a.usage.memory != 32<<20 || *a.capacity.cpu != 0.5 || a.capacity.memory != nil ||
		*b.usage.cpu != 0 || *b.capacity.memory != 128<<20 || b.capacity.cpu != nil ||
		init.usage.cpu != nil || *init.usage.memory != 1024 || debug.usage.memory != nil || *debug.usage.cpu != 0.002 {
		t.Fatal("source interval, identity, units, missing usage or individual limits were lost")
	}
	for _, tc := range []struct{ name, uid, at, window string }{
		{"wrong UID", "old", item.Timestamp, "1s"}, {"old same-name Pod", "", now.Add(-2 * time.Minute).Format(time.RFC3339Nano), "1s"},
		{"window predates object", "", item.Timestamp, "2m"}, {"future", "new", now.Add(time.Second).Format(time.RFC3339Nano), "1s"},
		{"missing timestamp", "new", "", "1s"}, {"invalid window", "new", item.Timestamp, "-1s"},
		{"outside retention", "new", now.Add(-25 * time.Hour).Format(time.RFC3339Nano), "1s"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := item
			bad.Metadata.UID, bad.Timestamp, bad.Window = tc.uid, tc.at, tc.window
			if len(bad.bind(1, "Pod", obj, now)) != 0 {
				t.Fatal("unbound sample accepted")
			}
		})
	}
	obj.usage.created = time.Time{}
	if got := item.bind(1, "Pod", obj, now); len(got) != 0 {
		t.Fatal("neither creation time nor matching UID was available")
	}
	item.Metadata.UID = "new"
	if got := item.bind(1, "Pod", obj, now); len(got) != 4 {
		t.Fatal("matching explicit UID was ignored")
	}
	node := metricTestObject(t, "Node", "", "worker", "node1", now.Add(-time.Hour))
	item.Metadata.Namespace, item.Metadata.UID, item.Usage = "", "node1", map[string]any{"cpu": "1700m", "memory": "1Gi"}
	nodes := item.bind(1, "Node", node, now)
	if len(nodes) != 1 || nodes[0].Container != "" || *nodes[0].capacity.cpu != 2 || *nodes[0].capacity.memory != 4<<30 {
		t.Fatal("node sample must use allocatable")
	}
}

func TestMetricsRediscoveryAndCollection(t *testing.T) {
	db := metricTestStore(t)
	s := newInspection(t.Context(), newAuthService(db, ""))
	defer s.close()
	now := time.Now().UTC().Truncate(time.Second)
	cache := metricTestCache(metricTestObject(t, "Pod", "orders", "worker", "pod1", now.Add(-time.Hour)),
		metricTestObject(t, "Node", "", "worker", "node1", now.Add(-time.Hour)))
	s.clusters[1] = cache
	var mu sync.Mutex
	var versions, calls, identityCalls int
	var denyPods, replaceIdentity bool
	stamp := now.Add(-15 * time.Second)
	origin, ca := fixtureKubeAPI(t, func(w http.ResponseWriter, r *http.Request) bool {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if r.URL.Path == kubeSystemPath {
			identityCalls++
			if replaceIdentity && identityCalls%2 == 0 {
				fmt.Fprint(w, `{"kind":"Namespace","apiVersion":"v1","metadata":{"name":"kube-system","uid":"foreign"}}`)
				return true
			}
		}
		for i, version := range []string{"v1", "v1beta1"} {
			base := "/apis/metrics.k8s.io/" + version
			if r.URL.Path != base && !strings.HasPrefix(r.URL.Path, base+"/") {
				continue
			}
			if versions&(1<<i) == 0 {
				http.NotFound(w, r)
				return true
			}
			if r.URL.Path == base {
				return false
			}
			if r.Method != "GET" || r.URL.Query().Get("limit") != "100" || r.Header.Get("Accept") != clusterJSON {
				t.Error("unexpected Metrics request")
			}
			source := stamp.Format(time.RFC3339Nano)
			switch r.URL.Path {
			case base + "/pods":
				if denyPods {
					http.Error(w, "", http.StatusForbidden)
					return true
				}
				if r.URL.Query().Get("continue") == "" {
					fmt.Fprintf(w, `{"kind":"PodMetricsList","apiVersion":"metrics.k8s.io/%s","metadata":{"continue":"next+/=","resourceVersion":"3"},"items":[]}`, version)
					return true
				}
				if r.URL.Query().Get("continue") != "next+/=" {
					t.Error("pagination token changed")
				}
				fmt.Fprintf(w, `{"kind":"PodMetricsList","apiVersion":"metrics.k8s.io/%s","metadata":{"resourceVersion":"3"},"items":[
					{"metadata":{"name":"worker","namespace":"orders"},"timestamp":"%s","window":"12s","containers":[
					{"name":"app","usage":{"cpu":"125m","memory":"32Mi"}},{"name":"sidecar","usage":{"cpu":"12m","memory":"64Mi"}}]}]}`, version, source)
			case base + "/nodes":
				fmt.Fprintf(w, `{"kind":"NodeMetricsList","apiVersion":"metrics.k8s.io/%s","items":[
					{"metadata":{"name":"worker","uid":"node1"},"timestamp":"%s","window":"15s","usage":{"cpu":"1700m","memory":"1Gi"}}]}`, version, source)
			default:
				t.Errorf("unexpected resource %s", r.URL.Path)
			}
			return true
		}
		return false
	})
	network := fixtureClusterNetwork(t, "127.0.0.1/32")
	client, err := network.newClient(origin, connectionSecret{Token: testKubeToken, CA: ca})
	if err != nil {
		t.Fatal(err)
	}
	defer client.close()
	client.limiter = rate.NewLimiter(rate.Inf, 10)
	d := metricDiscovery{version: "../unknown"}
	poll := func(minutes int) error {
		return d.poll(t.Context(), s, 1, cache, client, testKubeUID, now.Add(time.Duration(minutes)*time.Minute))
	}
	if err := poll(0); err == nil || d.version != "" {
		t.Fatal("both discovery versions unavailable")
	}
	mu.Lock()
	before := calls
	versions = 2
	mu.Unlock()
	for i := 1; i < 5; i++ {
		if err := poll(i); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	quiet := calls == before
	mu.Unlock()
	if !quiet {
		t.Fatal("unavailable API discovery retried before the backoff elapsed")
	}
	if err := poll(5); err != nil || d.version != "v1beta1" {
		t.Fatalf("recovery without re-registering cluster: %s %v", d.version, err)
	}
	if err := poll(6); err != nil {
		t.Fatal(err)
	}
	requireMetricCount(t, db, "SELECT count(*) FROM metric_samples", 3)
	requireMetricCount(t, db, "SELECT count(*) FROM metric_samples WHERE at_ns=? AND window_ns=? AND cpu_cores=0.125 AND memory_bytes=? AND cpu_limit_cores=0.5 AND memory_limit_bytes IS NULL", 1, stamp.UnixNano(), (12 * time.Second).Nanoseconds(), 32<<20)
	mu.Lock()
	versions = 1
	stamp = stamp.Add(time.Second)
	mu.Unlock()
	if err := poll(7); err == nil || d.version != "" {
		t.Fatal("removed beta API was retained")
	}
	if err := poll(10); err != nil || d.version != "v1" {
		t.Fatalf("v1 replacement: %s %v", d.version, err)
	}
	requireMetricCount(t, db, "SELECT count(*) FROM metric_samples", 6)
	mu.Lock()
	denyPods = true
	stamp = stamp.Add(time.Second)
	mu.Unlock()
	if err := poll(11); err == nil || d.version != "v1" {
		t.Fatal("one denied feed should keep the independently working feed")
	}
	requireMetricCount(t, db, "SELECT count(*) FROM metric_samples", 7)
	mu.Lock()
	denyPods, replaceIdentity, identityCalls = false, true, 0
	stamp = stamp.Add(time.Second)
	mu.Unlock()
	if err := poll(12); !errors.Is(err, errInspectionIdentity) {
		t.Fatalf("post-fetch identity change: %v", err)
	}
	requireMetricCount(t, db, "SELECT count(*) FROM metric_samples", 7)
	requireMetricCount(t, db, "SELECT count(*) FROM clusters WHERE metrics_version='' AND revision=1", 1)
	mu.Lock()
	replaceIdentity, versions = false, 2
	mu.Unlock()
	if err := poll(13); err == nil || d.version != "" {
		t.Fatal("removed v1 API was retained")
	}
	if err := poll(15); err != nil || d.version != "v1beta1" {
		t.Fatalf("beta replacement after v1 withdrawal: %s %v", d.version, err)
	}
	requireMetricCount(t, db, "SELECT count(*) FROM metric_samples", 10)
	s.clusters[1] = metricTestCache()
	if err := poll(16); !errors.Is(err, errClusterClosed) {
		t.Fatalf("obsolete generation: %v", err)
	}
}

type metricTestTransport func(*http.Request) (*http.Response, error)

func (fn metricTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestMetricsSamplerRecoversFromEmptyRegistration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		s := newInspection(ctx, nil)
		cache := metricTestCache()
		s.clusters[1] = cache
		available := false
		probes, pods := 0, 0
		client := &clusterClient{origin: "https://metrics.test", lifetime: ctx, limiter: rate.NewLimiter(rate.Inf, 10)}
		client.http = &http.Client{Transport: metricTestTransport(func(r *http.Request) (*http.Response, error) {
			code, body := 200, ""
			switch r.URL.Path {
			case kubeSystemPath:
				body = `{"kind":"Namespace","apiVersion":"v1","metadata":{"name":"kube-system","uid":"expected"}}`
			case "/apis/metrics.k8s.io/v1", "/apis/metrics.k8s.io/v1beta1":
				probes++
				if available && r.URL.Path == "/apis/metrics.k8s.io/v1" {
					body = fmt.Sprintf(testMetricAPI, "v1")
				} else {
					code = http.StatusNotFound
				}
			case selfAccessPath:
				body = testAccess
			case "/apis/metrics.k8s.io/v1/nodes":
				body = `{"kind":"NodeMetricsList","apiVersion":"metrics.k8s.io/v1","items":[]}`
			case "/apis/metrics.k8s.io/v1/pods":
				pods++
				body = `{"kind":"PodMetricsList","apiVersion":"metrics.k8s.io/v1","items":[]}`
			default:
				t.Errorf("unexpected path %s", r.URL.Path)
			}
			return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}, nil
		})}
		done := make(chan struct{})
		go func() {
			defer close(done)
			s.sampleMetrics(ctx, 1, cache, client, "expected", "")
		}()
		time.Sleep(time.Second)
		synctest.Wait()
		if probes != 2 || pods != 0 {
			t.Fatalf("empty registration did not enter initial discovery: probes=%d pods=%d", probes, pods)
		}
		available = true
		time.Sleep(4 * time.Minute)
		synctest.Wait()
		if probes != 2 || pods != 0 {
			t.Fatal("regular sample ticks retried discovery during backoff")
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if probes != 3 || pods != 1 {
			t.Fatal("recovered API was not sampled without a new client generation")
		}
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		if probes != 3 || pods != 3 {
			t.Fatal("healthy sampling did not use the cached version at 60-second intervals")
		}
		cancel()
		<-done
	})
}

func metricTestSample(cluster int64, ns, uid, container string, at time.Time, cpu, mem *float64) metricSample {
	kind := "Pod"
	if ns == "" {
		kind = "Node"
	}
	return metricSample{metricObject: metricObject{ClusterID: cluster, Namespace: ns, Name: "worker", UID: uid, Container: container},
		kind: kind, at: at.UTC(), window: 15 * time.Second, usage: metricAmounts{cpu, mem}}
}

func TestMetricsRetentionAndAlertTransaction(t *testing.T) {
	db := metricTestStore(t)
	ctx := t.Context()
	now := time.Now().UTC()
	at := now.Add(-10 * time.Minute)
	cpu, limit, memory := 0.85, 1.0, 128.0
	sample := metricTestSample(1, "orders", "pod1", "app", at, &cpu, &memory)
	sample.capacity.cpu = &limit
	store := func(at time.Time) {
		t.Helper()
		sample.at = at
		if err := storeMetricBatch(ctx, db, []metricSample{sample}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 5; i++ {
		store(at.Add(time.Duration(i) * time.Minute))
	}
	// 4 分钟后重放同一来源时刻及不同上限，不能推进计时或改写原样本。
	limit = 3
	store(at.Add(4 * time.Minute))
	requireMetricCount(t, db, "SELECT count(*) FROM metric_samples WHERE cpu_limit_cores=1", 5)
	requireMetricCount(t, db, "SELECT count(*) FROM alert_instances WHERE fired_at_ns IS NOT NULL", 0)
	limit = 1
	store(at.Add(5 * time.Minute))
	store(at.Add(6 * time.Minute))
	requireMetricCount(t, db, "SELECT count(*) FROM alert_instances WHERE fired_at_ns=? AND recovered_at_ns IS NULL", 1, at.Add(5*time.Minute).UnixNano())
	cpu = .84
	store(at.Add(7 * time.Minute))
	requireMetricCount(t, db, "SELECT count(*) FROM alert_instances WHERE recovered_at_ns=?", 1, at.Add(7*time.Minute).UnixNano())
	requireMetricCount(t, db, "SELECT count(*) FROM alert_series WHERE rule='memory'", 0)
	store(now.Add(-metricsRetention - time.Nanosecond))
	store(now.Add(-metricsRetention))
	if err := pruneMetrics(ctx, db, now); err != nil {
		t.Fatal(err)
	}
	requireMetricCount(t, db, "SELECT count(*) FROM metric_samples WHERE at_ns<=?", 1, now.Add(-metricsRetention).UnixNano())
	requireMetricCount(t, db, "SELECT count(*) FROM alert_instances WHERE recovered_at_ns IS NOT NULL", 1)
	_, err := db.Exec(`CREATE TRIGGER metric_test_abort BEFORE INSERT ON alert_series BEGIN SELECT RAISE(ABORT,'rollback'); END`)
	if err != nil {
		t.Fatal(err)
	}
	sample.at, sample.UID = now, "rollback-uid"
	if err := storeMetricBatch(ctx, db, []metricSample{sample}); err == nil {
		t.Fatal("expected alert failure")
	}
	requireMetricCount(t, db, "SELECT count(*) FROM metric_samples WHERE uid='rollback-uid'", 0)
}

func TestMetricsScopedHistoryAndObjectSelection(t *testing.T) {
	db, admin, owner, _, group, account := delegationFixture(t)
	s := newInspection(t.Context(), newAuthService(db, ""))
	defer s.close()
	s.registerMetrics(admin.mux.(*http.ServeMux))
	now := time.Now().UTC()
	base := now.Truncate(time.Minute).Add(-10 * time.Minute)
	s.clusters[1] = metricTestCache(metricTestObject(t, "Pod", "orders", "worker", "new", base),
		metricTestObject(t, "Pod", "private", "worker", "secret-pod", base), metricTestObject(t, "Node", "", "worker", "secret-node", base))
	s.clusters[2] = metricTestCache(metricTestObject(t, "Pod", "orders", "worker", "other-cluster", base))
	one, two, zero := 1.0, 2.0, 0.0
	old := metricTestSample(1, "orders", "old", "app", now.Add(-8*time.Second), &two, nil)
	first := metricTestSample(1, "orders", "new", "app", base.Add(2*time.Second), &one, nil)
	second := first
	second.at = first.at.Add(90 * time.Second)
	third := second
	third.at = second.at.Add(90*time.Second + time.Nanosecond)
	live := metricTestSample(1, "orders", "new", "app", now.Add(-4*time.Second), &zero, &two)
	sidecar := metricTestSample(1, "orders", "new", "sidecar", now.Add(-3*time.Second), &one, nil)
	private := metricTestSample(1, "private", "secret-pod", "app", now.Add(-2*time.Second), &two, &two)
	node := metricTestSample(1, "", "secret-node", "", now.Add(-time.Second), &two, &two)
	other := metricTestSample(2, "orders", "other-cluster", "app", now.Add(-time.Second), &two, &two)
	if err := storeMetricBatch(t.Context(), db, []metricSample{first, second, third, old, live, sidecar, private, node, other}); err != nil {
		t.Fatal(err)
	}
	const path = "/api/inspection/metrics"
	read := func(b *authBrowser, query string) metricResult {
		t.Helper()
		return decodeIdentity[metricResult](t, identityRequest(t, b, "GET", path+query, nil, 200))
	}
	member := newBrowser(t, admin.mux)
	identityRequest(t, member, "GET", path, nil, 401)
	identityRequest(t, member, "POST", "/api/auth/login", map[string]string{"username": account.Username, "password": identityTestPassword}, 200)
	member.readSession(t)
	if result := read(admin, ""); len(result.Objects) != 0 || result.CPU.Current != nil {
		t.Fatal("admin without grants received metrics")
	}
	memberPath := identityMemberPath(group.ID, account.ID)
	identityRequest(t, admin, "PUT", memberPath, struct{}{}, 204)
	identityRequest(t, admin, "PUT", fmt.Sprintf("/api/groups/%d/scopes/1", group.ID), map[string]string{"scope": "namespace", "namespace": "orders"}, 204)
	overlap := identityTestGroup(t, admin, "重复订单授权")
	identityRequest(t, admin, "PUT", identityMemberPath(overlap.ID, account.ID), struct{}{}, 204)
	identityRequest(t, admin, "PUT", fmt.Sprintf("/api/groups/%d/scopes/1", overlap.ID), map[string]string{"scope": "namespace", "namespace": "orders"}, 204)
	memberView := read(member, "?clusterId=1")
	if memberView.CanViewNodes || memberView.CPU.Current == nil || memberView.CPU.Current.Value != 1 ||
		memberView.CPU.Current.Sources != 2 || memberView.Memory.Current.Value != 2 || memberView.Memory.Current.Sources != 1 {
		t.Fatalf("incorrect scope, live UID, partial coverage or duplicate grants: %+v", memberView)
	}
	if whole := read(owner, ""); !whole.CanViewNodes || whole.CPU.Current.Value != 5 {
		t.Fatal("multi-cluster container rollup incorrectly includes node usage or omits an authorized namespace")
	}
	if nodes := read(owner, "?kind=Node&clusterId=1"); len(nodes.Objects) != 1 || nodes.CPU.Current.Value != 2 {
		t.Fatal("independent node view missing")
	}
	const selected = "?clusterId=1&targetClusterId=1&namespace=orders&uid=new&container=app"
	object := read(member, selected)
	if object.CPU.Current.Value != 0 || object.Memory.Current.Capacity != nil || object.Memory.Current.Value != 2 ||
		len(object.CPU.Points) != 4 || object.CPU.Points[1].BreakBefore || !object.CPU.Points[2].BreakBefore ||
		!object.CPU.Points[2].At.Equal(third.at) || object.CPU.Points[2].WindowSeconds != 15 {
		t.Fatalf("zero, unknown limit, source times or 90 s boundary lost: %+v", object)
	}
	oldView := read(member, strings.Replace(selected, "uid=new", "uid=old", 1))
	if oldView.CPU.Current != nil || len(oldView.CPU.Points) != 1 || oldView.Memory.Current != nil || len(oldView.Memory.Points) != 0 {
		t.Fatal("historical UID populated a current card or generated missing memory")
	}
	const ns = "?clusterId=1&targetClusterId=1&namespace=orders"
	if r := read(member, ns); r.CPU.Current.Value != 1 {
		t.Fatal("namespace rollup")
	}
	denied := identityRequest(t, member, "GET", path+"?clusterId=1&kind=Node", nil, 404)
	for _, q := range []string{"?clusterId=2", "?clusterId=999", "?clusterId=1&targetClusterId=1&namespace=private&uid=secret-pod&container=app"} {
		if resp := identityRequest(t, member, "GET", path+q, nil, 404); resp.Body.String() != denied.Body.String() {
			t.Fatal("unauthorized target distinction")
		}
	}
	if raw := identityRequest(t, member, "GET", path, nil, 200).Body.String(); strings.Contains(raw, "secret-") || strings.Contains(raw, "other-cluster") {
		t.Fatal("scope leak in choices, time, or trends")
	}
	identityRequest(t, admin, "DELETE", memberPath, struct{}{}, 204)
	if r := read(member, selected); r.CPU.Current.Value != 0 {
		t.Fatal("overlapping grant should remain")
	}
	identityRequest(t, admin, "DELETE", identityMemberPath(overlap.ID, account.ID), struct{}{}, 204)
	identityRequest(t, member, "GET", path+selected, nil, 404)
	if r := read(member, ""); len(r.Objects) != 0 || len(r.CPU.Points) != 0 {
		t.Fatal("revoked scope retained historical usage")
	}
	identityRequest(t, owner, "GET", path+"?clusterId=0", nil, 400)

	scopes := []scopeSummary{{ClusterID: 1, Whole: true}}
	late, err := s.readMetrics(context.Background(), metricFilter{cluster: 1, kind: "Pod"}, scopes, now.Add(2*time.Minute))
	if err != nil || late.CPU.Current != nil || late.Memory.Current != nil || len(late.CPU.Points) == 0 {
		t.Fatal("expired current samples must remain history only")
	}
}
