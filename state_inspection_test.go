package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func stateTestObject(kind, uid string, status map[string]any) *unstructured.Unstructured {
	ns := "orders"
	if kind == "Node" {
		ns = ""
	}
	u := inspectionTestObject(kind, ns, "worker", uid, "1")
	for _, r := range inspectionResources {
		if r.kind == kind {
			u.SetAPIVersion(r.gvr.GroupVersion().String())
		}
	}
	u.Object["status"] = status
	return u
}

func stateTestCondition(name, value string) map[string]any {
	return map[string]any{"conditions": []any{map[string]any{"type": name, "status": value}}}
}

func stateTestPod(uid string, count int64, state map[string]any) *unstructured.Unstructured {
	u := stateTestObject("Pod", uid, map[string]any{
		"containerStatuses": []any{map[string]any{"name": "app", "state": state, "restartCount": count}},
	})
	u.Object["spec"] = map[string]any{"containers": []any{map[string]any{"name": "app"}}}
	return u
}

type stateInspectionTest struct {
	t       *testing.T
	service *inspection
	cache   *inspectionCluster
	h       healthObserver
	base    time.Time
}

func newStateInspectionTest(t *testing.T) *stateInspectionTest {
	t.Helper()
	db, err := openStore(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`INSERT INTO clusters (` + clusterColumns + `)
		VALUES(1,'测试','https://example.test','connected','','','','',1,'kube-uid',1)`); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	cache := &inspectionCluster{identity: "kube-uid", connection: "connected", healthProbeAt: base, feeds: make(map[string]*inspectionFeed)}
	for _, r := range inspectionResources {
		cache.feeds[r.kind] = &inspectionFeed{
			state: "current", checkpoint: base, objects: make(map[string]inspectedObject),
			namespaceChanges: make(map[string]time.Time),
		}
	}
	service := newInspection(t.Context(), newAuthService(db, ""))
	t.Cleanup(service.close)
	service.clusters[1] = cache
	return &stateInspectionTest{t, service, cache, healthObserver{policy: trialHealthPolicy()}, base}
}

func (r *stateInspectionTest) put(u *unstructured.Unstructured, when time.Duration) {
	r.t.Helper()
	for _, resource := range inspectionResources {
		if u.GetKind() == resource.kind {
			key, o, err := projectInspectionObject(resource, u)
			if err != nil {
				r.t.Fatal(err)
			}
			feed := r.cache.feeds[resource.kind]
			if prev, ok := feed.objects[key]; ok && prev.uid == o.uid && feed.state == "current" {
				o.health.follow(prev.health, r.base.Add(when))
			}
			feed.objects[key] = o
			return
		}
	}
	r.t.Fatal("未知资源", u.GetKind())
}

func (r *stateInspectionTest) tick(when time.Duration) {
	r.t.Helper()
	if err := r.service.healthCycle(r.t.Context(), 1, r.cache, &r.h, r.base.Add(when)); err != nil {
		r.t.Fatal(err)
	}
}

func (r *stateInspectionTest) counts(uid, rule string, fired, active int) {
	r.t.Helper()
	var total, open int
	err := r.service.auth.db.QueryRow(`SELECT count(*),count(*) FILTER (WHERE a.recovered_at_ns IS NULL)
		FROM alert_instances a JOIN alert_series s ON s.id=a.series_id
		WHERE s.uid=? AND s.rule=? AND a.fired_at_ns IS NOT NULL`, uid, rule).Scan(&total, &open)
	if err != nil || total != fired || open != active {
		r.t.Fatalf("%s/%s fired=%d active=%d, want %d/%d, err %v", uid, rule, total, open, fired, active, err)
	}
}

func TestStateInspectionNodeContinuity(t *testing.T) {
	r := newStateInspectionTest(t)
	minute := time.Minute
	missing := stateTestObject("Node", "node-a", map[string]any{})
	failing := stateTestObject("Node", "node-a", stateTestCondition("Ready", "False"))
	unknown := stateTestObject("Node", "node-a", stateTestCondition("Ready", "Unknown"))
	ready := stateTestObject("Node", "node-a", stateTestCondition("Ready", "True"))
	r.put(failing, 0)
	for i := range 4 {
		r.tick(time.Duration(i) * minute)
	}
	// 监听曾失去权限并很快重列成功，两次巡检都可能只见到 current。
	feed := r.cache.feeds["Node"]
	feed.failed(true)
	feed.state, feed.checkpoint, feed.objects = "current", r.base.Add(4*minute), make(map[string]inspectedObject)
	r.put(unknown, 4*minute)
	r.tick(4 * minute)
	for i := 5; i <= 8; i++ {
		r.tick(time.Duration(i) * minute)
	}
	r.tick(9*minute - time.Nanosecond)
	r.counts("node-a", healthNodeRule, 0, 0)
	r.put(failing, 9*minute)
	r.tick(9 * minute)
	r.counts("node-a", healthNodeRule, 1, 1)
	r.put(missing, 10*minute)
	r.tick(10 * minute)
	feed.failed(true)
	r.tick(11 * minute)
	r.counts("node-a", healthNodeRule, 1, 1)
	feed.state, feed.checkpoint, feed.objects = "current", r.base.Add(12*minute), make(map[string]inspectedObject)
	r.put(ready, 12*minute)
	r.tick(12 * minute)
	r.counts("node-a", healthNodeRule, 1, 0)
}

func TestStateInspectionInterveningChangesAndNewGeneration(t *testing.T) {
	r := newStateInspectionTest(t)
	missing := stateTestObject("Node", "node-a", map[string]any{})
	failing := stateTestObject("Node", "node-a", stateTestCondition("Ready", "False"))
	healthy := stateTestObject("Node", "node-a", stateTestCondition("Ready", "True"))
	r.h.policy.persistence = 10 * time.Second
	second := time.Second
	r.put(failing, 0)
	r.tick(0)
	r.tick(5 * second)
	r.put(missing, 6*second)
	r.put(failing, 7*second)
	r.tick(10 * second)
	r.counts("node-a", healthNodeRule, 0, 0)
	// 即使新进程能在 90 秒内重连，也只能从自己的可信读数重新累计。
	r.h = healthObserver{policy: r.h.policy}
	r.tick(18 * second)
	r.tick(27 * second)
	r.counts("node-a", healthNodeRule, 0, 0)
	r.tick(28 * second)
	r.counts("node-a", healthNodeRule, 1, 1)
	addNodeEvent := func(uid string, when time.Duration) {
		u := inspectionTestObject("Event", "default", uid, uid, "rv")
		u.SetCreationTimestamp(metav1.NewTime(r.base.Add(when)))
		u.Object["type"], u.Object["reason"] = "Normal", "NodeCondition"
		u.Object["involvedObject"] = map[string]any{"apiVersion": "v1", "kind": "Node", "name": "worker", "uid": "node-a"}
		r.put(u, when)
	}
	addNodeEvent("node-ready", 29*second)
	r.put(healthy, 29*second)
	addNodeEvent("node-unready", 30*second)
	r.put(failing, 30*second)
	r.tick(31 * second)
	r.counts("node-a", healthNodeRule, 1, 0)
	identityCount(t, r.service.auth.db, 1, `SELECT count(*) FROM alert_evidence e JOIN alert_instances a ON a.id=e.alert_id
		WHERE a.recovered_at_ns IS NOT NULL AND e.event_uid='node-ready'`)
	identityCount(t, r.service.auth.db, 0, `SELECT count(*) FROM alert_evidence e JOIN alert_instances a ON a.id=e.alert_id
		WHERE a.recovered_at_ns IS NOT NULL AND e.event_uid='node-unready'`)
	r.tick(41 * second)
	r.counts("node-a", healthNodeRule, 2, 1)
	stale := r.cache
	r.service.clusters[1] = &inspectionCluster{}
	if err := r.service.healthCycle(t.Context(), 1, stale, &r.h, r.base.Add(time.Hour)); !errors.Is(err, context.Canceled) {
		t.Fatalf("旧代写入 %v", err)
	}
	r.counts("node-a", healthNodeRule, 2, 1)
}

func TestStateInspectionEventIdentityAndDeletion(t *testing.T) {
	r := newStateInspectionTest(t)
	failed := stateTestObject("Job", "job-old", stateTestCondition("Failed", "True"))
	r.put(failed, 0)
	event := func(uid, ns, targetNS, targetUID, version, name string, offset time.Duration) {
		u := stateTestObject("Event", uid, nil)
		u.SetName(uid)
		u.SetNamespace(ns)
		u.SetCreationTimestamp(metav1.NewTime(r.base.Add(offset)))
		u.Object["type"], u.Object["reason"] = "Warning", "BackoffLimitExceeded"
		u.Object["message"] = "原始消息不应进入证据"
		u.Object["involvedObject"] = map[string]any{"kind": "Job", "apiVersion": version, "name": name, "uid": targetUID, "namespace": targetNS}
		r.put(u, 0)
	}
	for i := range 7 {
		event(fmt.Sprintf("e%d", i), "orders", "orders", "job-old", "batch/v1", "worker", time.Duration(i-10)*time.Second)
	}
	event("new-instance", "orders", "orders", "job-new", "batch/v1", "worker", 0)
	event("other-space", "other", "orders", "job-old", "batch/v1", "worker", 0)
	event("missing-uid", "orders", "orders", "", "batch/v1", "worker", 0)
	event("other-api", "orders", "orders", "job-old", "example/v1", "worker", 0)
	event("other-name", "orders", "orders", "job-old", "batch/v1", "different", 0)
	r.tick(0)
	r.counts("job-old", healthJobRule, 1, 1)
	assertEvidence := func(uid string, want []string) {
		t.Helper()
		rows, err := r.service.auth.db.Query(`SELECT e.event_uid FROM alert_evidence e JOIN alert_instances a
			ON a.id=e.alert_id JOIN alert_series s ON s.id=a.series_id WHERE s.uid=? ORDER BY e.event_uid`, uid)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var got []string
		for rows.Next() {
			var eventUID string
			if err := rows.Scan(&eventUID); err != nil {
				t.Fatal(err)
			}
			got = append(got, eventUID)
		}
		if err := rows.Err(); err != nil || !slices.Equal(got, want) {
			t.Fatalf("对象 %s 的证据 %v, want %v, err %v", uid, got, want, err)
		}
	}
	latest := []string{"e2", "e3", "e4", "e5", "e6"}
	assertEvidence("job-old", latest)
	marked := failed.DeepCopy()
	deleting := metav1.NewTime(r.base.Add(time.Second))
	marked.SetDeletionTimestamp(&deleting)
	r.put(marked, time.Second)
	r.tick(time.Second)
	r.counts("job-old", healthJobRule, 1, 1)
	feed := r.cache.feeds["Job"]
	feed.failed(true)
	r.h = healthObserver{policy: trialHealthPolicy()}
	r.tick(2 * time.Second)
	r.counts("job-old", healthJobRule, 1, 1)
	feed.state, feed.checkpoint, feed.objects = "current", r.base, make(map[string]inspectedObject)
	feed.namespaceChanges = make(map[string]time.Time)
	r.put(stateTestObject("Job", "job-new", stateTestCondition("Failed", "True")), 3*time.Second)
	r.tick(3 * time.Second)
	r.counts("job-old", healthJobRule, 1, 0)
	r.counts("job-new", healthJobRule, 1, 1)
	assertEvidence("job-old", latest)
	assertEvidence("job-new", []string{"new-instance"})
	event("unverified", "orders", "orders", "job-new", "batch/v1", "worker", 0)
	r.cache.feeds["Event"].failed(false)
	feed.apply("orders/worker", inspectedObject{uid: "job-new"}, "9", true)
	r.tick(4 * time.Second)
	r.counts("job-new", healthJobRule, 1, 0)
	assertEvidence("job-new", []string{"new-instance"})
}

func TestStateInspectionPodRestarts(t *testing.T) {
	r := newStateInspectionTest(t)
	run := map[string]any{"running": map[string]any{}}
	const uid = "pod"
	put := func(when time.Duration, count int64) {
		r.put(stateTestPod(uid, count, run), when)
		r.tick(when)
	}
	put(0, 80)
	put(10*time.Second, 82)
	r.counts(uid, healthRestartsRule, 0, 0)
	put(20*time.Second, 83)
	r.counts(uid, healthRestartsRule, 1, 1)
	// 当增量跨过 5 分钟窗口的左边界，需要足够的有效读数才能恢复。
	for i := 1; i <= 5; i++ {
		put(time.Duration(i)*time.Minute, 83)
	}
	put(5*time.Minute+5*time.Second, 83)
	r.counts(uid, healthRestartsRule, 1, 1)
	put(5*time.Minute+10*time.Second, 83)
	r.counts(uid, healthRestartsRule, 1, 0)
	put(6*time.Minute, 86)
	r.counts(uid, healthRestartsRule, 2, 1)
	r.put(stateTestPod(uid, 0, run), 6*time.Minute+time.Second)
	put(6*time.Minute+2*time.Second, 86)
	r.counts(uid, healthRestartsRule, 2, 1)
	first := 6*time.Minute + 2*time.Second
	for i := 1; i < 5; i++ {
		put(first+time.Duration(i)*time.Minute, 86)
	}
	r.counts(uid, healthRestartsRule, 2, 1)
	put(first+5*time.Minute, 86)
	r.counts(uid, healthRestartsRule, 2, 0)
	feed := r.cache.feeds["Pod"]
	feed.failed(false)
	r.tick(12 * time.Minute)
	feed.state = "current"
	put(12*time.Minute+time.Second, 240)
	r.counts(uid, healthRestartsRule, 2, 0)
}

func TestStateInspectionPodContainerCoverage(t *testing.T) {
	pod := stateTestPod("pod", 12, map[string]any{"running": map[string]any{}})
	spec := pod.Object["spec"].(map[string]any)
	status := pod.Object["status"].(map[string]any)
	spec["initContainers"] = []any{map[string]any{"name": "init"}}
	spec["ephemeralContainers"] = []any{map[string]any{"name": "debug"}}
	check := func(verdict healthVerdict, counts int) {
		t.Helper()
		got := projectHealth(inspectionResource{kind: "Pod"}, pod)
		if got.verdict != verdict || len(got.restarts) != counts {
			t.Fatalf("Pod 状态 %v，计数 %v，want %v/%d", got.verdict, got.restarts, verdict, counts)
		}
	}
	check(healthUnknown, 0)
	init := map[string]any{"name": "init", "restartCount": int64(2), "state": map[string]any{"waiting": map[string]any{"reason": "ErrImagePull"}}}
	status["initContainerStatuses"] = []any{init}
	check(healthFailing, 0)
	debug := map[string]any{"name": "debug", "restartCount": int64(1), "state": map[string]any{"running": map[string]any{}}}
	status["ephemeralContainerStatuses"] = []any{debug}
	init["state"] = map[string]any{"terminated": map[string]any{"exitCode": int64(0)}}
	check(healthOK, 3)
	debug["state"] = map[string]any{"waiting": map[string]any{"reason": "ImagePullBackOff"}}
	check(healthFailing, 3)
	debug["state"] = map[string]any{"waiting": map[string]any{}}
	check(healthUnknown, 3)
	debug["state"] = map[string]any{"waiting": map[string]any{"reason": "UnrecognizedState"}}
	check(healthUnknown, 3)
	delete(debug, "restartCount")
	check(healthUnknown, 0)
}

func TestStateInspectionImageAndReplicaPersistence(t *testing.T) {
	r := newStateInspectionTest(t)
	pull := map[string]any{"waiting": map[string]any{"reason": "ImagePullBackOff"}}
	pod := stateTestPod("pull-uid", 0, pull)
	status := map[string]any{"observedGeneration": int64(1), "availableReplicas": int64(1)}
	deployment := stateTestObject("Deployment", "deploy-uid", status)
	deployment.Object["spec"] = map[string]any{"replicas": int64(2)}
	deployment.SetGeneration(1)
	r.put(pod, 0)
	r.put(deployment, 0)
	for i := range 5 {
		r.tick(time.Duration(i) * time.Minute)
	}
	r.counts("pull-uid", healthPullRule, 0, 0)
	r.counts("deploy-uid", healthReplicasRule, 0, 0)
	r.tick(5 * time.Minute)
	deployment.SetGeneration(2)
	status["availableReplicas"] = int64(2)
	r.put(deployment, 6*time.Minute)
	r.put(stateTestPod("pull-uid", 0, map[string]any{}), 6*time.Minute)
	r.tick(6 * time.Minute)
	r.counts("pull-uid", healthPullRule, 1, 1)
	r.counts("deploy-uid", healthReplicasRule, 1, 1)
	deployment.Object["spec"].(map[string]any)["replicas"] = int64(0)
	status["observedGeneration"] = int64(2)
	delete(status, "availableReplicas") // 已观察的新目标为零。
	r.put(deployment, 7*time.Minute)
	r.put(stateTestPod("pull-uid", 0, map[string]any{"running": map[string]any{}}), 7*time.Minute)
	r.tick(7 * time.Minute)
	r.counts("pull-uid", healthPullRule, 1, 0)
	r.counts("deploy-uid", healthReplicasRule, 1, 0)
}

func TestStateInspectionRestartCounterMembership(t *testing.T) {
	var window podRestartWindow
	base := time.Unix(10, 0)
	policy := trialHealthPolicy()
	sample := func(seconds int, counts map[string]int64, want healthVerdict) {
		t.Helper()
		got, _ := window.observe(base.Add(time.Duration(seconds)*time.Second), counts, policy)
		if got != want {
			t.Fatalf("第 %d 秒计数 %v 得到 %v，want %v", seconds, counts, got, want)
		}
	}
	sample(0, map[string]int64{"app": 10, "sidecar": 20}, healthUnknown)
	sample(10, map[string]int64{"app": 11, "sidecar": 22}, healthFailing)
	sample(11, map[string]int64{"app": 90, "sidecar": 1}, healthUnknown)
	sample(12, map[string]int64{"app": 90, "sidecar": 1, "debug": 32}, healthUnknown)
	sample(20, nil, healthUnknown)
	sample(21, map[string]int64{"app": 101}, healthUnknown)
}

func TestStateInspectionReplicasAndJobTerminal(t *testing.T) {
	for _, kind := range []string{"Deployment", "StatefulSet", "DaemonSet"} {
		t.Run(kind, func(t *testing.T) {
			availableField := "availableReplicas"
			status := map[string]any{"observedGeneration": int64(2), "readyReplicas": int64(3)}
			u := stateTestObject(kind, "controller", status)
			u.SetGeneration(3)
			u.Object["spec"] = map[string]any{"replicas": int64(3)}
			if kind == "DaemonSet" {
				availableField = "numberAvailable"
				status["desiredNumberScheduled"] = int64(3)
			}
			check := func(want healthVerdict) {
				t.Helper()
				got := projectHealth(inspectionResource{kind: kind}, u)
				if got.verdict != want {
					t.Fatalf("状态 %v，want %v", got, want)
				}
			}
			status[availableField] = int64(2)
			check(healthUnknown)
			status["observedGeneration"] = int64(3)
			check(healthFailing)
			status[availableField] = int64(3)
			check(healthOK)
			delete(status, availableField)
			if kind == "StatefulSet" {
				check(healthUnknown)
			} else {
				check(healthFailing)
			}
			status[availableField] = "3"
			check(healthUnknown)
		})
	}
	for _, tc := range []struct {
		status map[string]any
		want   healthVerdict
	}{
		{map[string]any{"failed": int64(3)}, healthUnknown},
		{stateTestCondition("FailureTarget", "True"), healthUnknown},
		{stateTestCondition("Failed", "True"), healthFailing},
		{stateTestCondition("Complete", "True"), healthOK},
	} {
		got := projectHealth(inspectionResource{kind: "Job"}, stateTestObject("Job", "j", tc.status))
		if got.verdict != tc.want {
			t.Fatalf("Job %v，want %v", tc.status, tc.want)
		}
	}
}

func TestStateInspectionIndependentProbe(t *testing.T) {
	r := newStateInspectionTest(t)
	r.cache.connection, r.cache.healthProbeAt = "unavailable", time.Time{}
	r.tick(0)
	r.counts("kube-uid", healthClusterRule, 0, 0)
	r.cache.healthProbeAt = r.base.Add(time.Second)
	r.tick(2 * time.Second)
	r.counts("kube-uid", healthClusterRule, 1, 1)
	r.cache.connection, r.cache.healthProbeAt = "checking", time.Time{}
	r.tick(3 * time.Second)
	r.counts("kube-uid", healthClusterRule, 1, 1)
	r.cache.connection, r.cache.healthProbeAt = "connected", r.base.Add(4*time.Second)
	r.cache.feeds["Node"].failed(true)
	r.tick(5 * time.Second)
	r.counts("kube-uid", healthClusterRule, 1, 0)
	var fired, recovered sql.NullInt64
	err := r.service.auth.db.QueryRow(`SELECT fired_at_ns,recovered_at_ns FROM alert_instances`).Scan(&fired, &recovered)
	if err != nil || fired.Int64 != r.base.Add(time.Second).UnixNano() || recovered.Int64 != r.base.Add(4*time.Second).UnixNano() {
		t.Fatalf("独立核验时间 %v %v，err %v", fired, recovered, err)
	}
}

func TestStateInspectionWatchTracksBetweenPolls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &inspectionFeed{state: "current", objects: make(map[string]inspectedObject), namespaceChanges: make(map[string]time.Time)}
		send := func(status string) {
			key, o, err := projectInspectionObject(inspectionResources[0], stateTestObject("Node", "n", stateTestCondition("Ready", status)))
			if err != nil {
				t.Fatal(err)
			}
			f.apply(key, o, "rv", false)
		}
		send("False")
		time.Sleep(time.Second)
		at := time.Now()
		send("True")
		time.Sleep(time.Second)
		send("Unknown")
		got := f.objects["/worker"].health
		if got.verdict != healthFailing || !got.lastHealthy.Equal(at) || got.stateRun != 2 {
			t.Fatalf("丢失两次轮询之间的就绪状态 %v", got)
		}
	})
}

func TestStateInspectionObserveHealthCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newStateInspectionTest(t)
		r.base = time.Now()
		start := func(cache *inspectionCluster) (context.CancelFunc, <-chan struct{}) {
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() {
				defer close(done)
				r.service.observeHealth(ctx, 1, cache)
			}()
			return cancel, done
		}
		job := func(uid string) *unstructured.Unstructured {
			return stateTestObject("Job", uid, stateTestCondition("Failed", "True"))
		}
		r.put(job("first-job"), 0)
		stopFirst, stopped := start(r.cache)
		defer stopFirst()
		synctest.Wait()
		r.counts("first-job", healthJobRule, 1, 1)

		time.Sleep(time.Second)
		next := &inspectionCluster{
			identity: "kube-uid", connection: "connected", healthProbeAt: time.Now(),
			feeds: map[string]*inspectionFeed{"Job": {
				state: "current", checkpoint: time.Now(), objects: make(map[string]inspectedObject),
			}},
		}
		r.service.mu.Lock()
		stopFirst()
		r.service.clusters[1] = next
		r.service.mu.Unlock()
		r.cache = next
		r.put(job("second-job"), time.Second)
		stopNext, _ := start(next)
		defer stopNext()
		synctest.Wait()
		select {
		case <-stopped:
		default:
			t.Fatal("切换后旧代仍在运行")
		}
		r.counts("first-job", healthJobRule, 1, 0)
		r.counts("second-job", healthJobRule, 1, 1)
		r.put(job("third-job"), 2*time.Second)
		time.Sleep(healthPollPeriod)
		synctest.Wait()
		r.counts("second-job", healthJobRule, 1, 0)
		r.counts("third-job", healthJobRule, 1, 1)
	})
}
