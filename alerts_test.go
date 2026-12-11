package main

import (
	"database/sql"
	"fmt"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"
)

func alertTestStore(t *testing.T, dir string) *sql.DB {
	t.Helper()
	db, err := openStore(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func alertTestClusters(t *testing.T, db *sql.DB) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO clusters(id,name,endpoint,status,version,metrics_version,message,checked_at,revision,cluster_uid,credential_version)
		VALUES(1,'东区','https://east.test','connected','','','','',1,'east',1),
		      (2,'西区','https://west.test','connected','','','','',1,'west',1)`)
	if err != nil {
		t.Fatal(err)
	}
}

func writeTestAlerts(t *testing.T, db *sql.DB, work func(*sql.Tx) error) {
	t.Helper()
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := work(tx); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestAlertsMetricWindowSurvivesRestartAndReplay(t *testing.T) {
	dir := t.TempDir()
	db := alertTestStore(t, dir)
	alertTestClusters(t, db)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	write := func(seconds int, usage, capacity float64) {
		t.Helper()
		writeTestAlerts(t, db, func(tx *sql.Tx) error {
			return recordMetricAlert(t.Context(), tx, metricAlertInput{
				ClusterID: 1, Kind: "Node", Name: "worker", UID: "worker-1", Metric: "cpu",
				At: base.Add(time.Duration(seconds) * time.Second), Usage: usage, Capacity: capacity,
			})
		})
	}
	for _, at := range []int{0, 60, 120, 180, 240} {
		write(at, 85, 100)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = alertTestStore(t, dir)
	write(240, 0, 100)
	write(230, 0, 100)
	write(299, 85, 100)
	identityCount(t, db, 0, `SELECT count(*) FROM alert_instances WHERE fired_at_ns IS NOT NULL`)
	write(300, 85, 100)
	write(301, 0, 0)
	write(350, math.NaN(), 100)
	write(380, 0, math.Inf(1))
	identityCount(t, db, 1, `SELECT count(*) FROM alert_series WHERE last_at_ns=? AND since_ns=?`,
		base.Add(5*time.Minute).UnixNano(), base.UnixNano())
	write(391, 91, 100)
	write(391, 0, 100)
	identityCount(t, db, 1, `SELECT count(*) FROM alert_instances WHERE started_at_ns=? AND fired_at_ns=? AND recovered_at_ns IS NULL`,
		base.UnixNano(), base.Add(5*time.Minute).UnixNano())
	identityCount(t, db, 1, `SELECT count(*) FROM alert_series WHERE since_ns=?`, base.Add(391*time.Second).UnixNano())
	write(392, 84.999, 100)
	write(392, 100, 100)
	write(391, 100, 100)
	identityCount(t, db, 0, `SELECT count(*) FROM alert_instances WHERE recovered_at_ns IS NULL`)
	for _, at := range []int{420, 510, 600, 690, 720} {
		write(at, 85, 100)
	}
	identityCount(t, db, 1, `SELECT count(*) FROM alert_instances WHERE fired_at_ns=? AND recovered_at_ns IS NULL`,
		base.Add(720*time.Second).UnixNano())
	identityCount(t, db, 1, `SELECT count(*) FROM alert_instances WHERE recovered_at_ns=?`, base.Add(392*time.Second).UnixNano())
}

func TestAlertsMetricGapAndIndependentSeries(t *testing.T) {
	db := alertTestStore(t, t.TempDir())
	alertTestClusters(t, db)
	base := time.Now().UTC()
	first := metricAlertInput{ClusterID: 1, Kind: "Pod", Namespace: "orders", Name: "api", UID: "pod-a",
		Container: "web", Metric: "memory", Usage: 90, Capacity: 100}
	samples := []metricAlertInput{first, first, first, first, first, first}
	samples[1].Metric = "cpu"
	samples[2].Container = "sidecar"
	samples[3].UID = "pod-b"
	samples[4].ClusterID = 2
	samples[5].Capacity = 0
	samples[5].Container = "unlimited"
	for _, at := range []int{0, 60, 120, 180, 240, 331, 421, 511, 601, 631} {
		writeTestAlerts(t, db, func(tx *sql.Tx) error {
			for _, sample := range samples {
				sample.At = base.Add(time.Duration(at) * time.Second)
				if err := recordMetricAlert(t.Context(), tx, sample); err != nil {
					return err
				}
			}
			return nil
		})
		if at == 601 {
			identityCount(t, db, 0, `SELECT count(*) FROM alert_instances WHERE fired_at_ns IS NOT NULL`)
		}
	}
	identityCount(t, db, 5, `SELECT count(*) FROM alert_instances WHERE fired_at_ns=? AND started_at_ns=?`,
		base.Add(631*time.Second).UnixNano(), base.Add(331*time.Second).UnixNano())
	identityCount(t, db, 0, `SELECT count(*) FROM alert_series WHERE container='unlimited'`)
}

func TestAlertsConditionEvidenceTracksInstance(t *testing.T) {
	db := alertTestStore(t, t.TempDir())
	alertTestClusters(t, db)
	base := time.Now().UTC()
	o := conditionAlertInput{ClusterID: 1, Kind: "Pod", Namespace: "orders", Name: "api", UID: "pod-a",
		Rule: "image-pull-failed", Summary: "镜像拉取失败", Failing: true, Delay: 2 * time.Minute}
	event := func(id string, second int) overviewEvent {
		return overviewEvent{objectUID: o.UID, ClusterID: 1, Kind: "Pod", Namespace: "orders", Name: "api",
			UID: id, Type: "Warning", Reason: "Failed", Time: base.Add(time.Duration(second) * time.Second)}
	}
	observe := func(at int, evidence ...overviewEvent) {
		t.Helper()
		o.At, o.Evidence = base.Add(time.Duration(at)*time.Second), evidence
		writeTestAlerts(t, db, func(tx *sql.Tx) error { return recordConditionAlert(t.Context(), tx, o) })
	}
	observe(0, event("abandoned", 0))
	observe(91, event("pending", 90))
	observe(151)
	observe(211)
	identityCount(t, db, 1, `SELECT count(*) FROM alert_evidence e JOIN alert_instances a ON a.id=e.alert_id
		WHERE a.fired_at_ns IS NOT NULL AND e.event_uid='pending'`)
	identityCount(t, db, 0, `SELECT count(*) FROM alert_evidence WHERE event_uid='abandoned'`)
	var many []overviewEvent
	for i := range 17 {
		many = append(many, event(fmt.Sprintf("event-%02d", i), 212+i))
	}
	for i := range 6 {
		bad := event(fmt.Sprintf("rejected-%d", i), 260+i)
		switch i {
		case 0:
			bad.objectUID = "same-name-other-uid"
		case 1:
			bad.objectUID = ""
		case 2:
			bad.Namespace = "private"
		case 3:
			bad.ClusterID = 2
		case 4:
			bad.Kind = "Job"
		case 5:
			bad.Name = "other"
		}
		many = append(many, bad)
	}
	observe(270, many...)
	observe(272, event("event-05", 270), event("event-05", 215))
	identityCount(t, db, 12, `SELECT count(*) FROM alert_evidence`)
	identityCount(t, db, 0, `SELECT count(*) FROM alert_evidence WHERE event_uid LIKE 'rejected-%' OR event_uid='event-04'`)
	identityCount(t, db, 1, `SELECT count(*) FROM alert_evidence WHERE event_uid='event-05' AND at_ns=?`, base.Add(270*time.Second).UnixNano())
	o.Failing = false
	observe(275, event("recovery", 275))
	o.Failing, o.Delay = true, 0
	observe(280, event("new-occurrence", 280))
	o.UID = "pod-b"
	observe(280, event("replacement", 280))
	identityCount(t, db, 12, `SELECT count(*) FROM alert_instances a JOIN alert_evidence e ON e.alert_id=a.id WHERE a.recovered_at_ns IS NOT NULL`)
	identityCount(t, db, 2, `SELECT count(*) FROM alert_instances a JOIN alert_evidence e ON e.alert_id=a.id
		WHERE a.recovered_at_ns IS NULL AND e.event_uid IN ('new-occurrence','replacement')`)
	identityCount(t, db, 0, `SELECT count(*) FROM alert_instances a JOIN alert_evidence e ON e.alert_id=a.id
		WHERE a.recovered_at_ns IS NULL AND e.event_uid NOT IN ('new-occurrence','replacement')`)
}

func TestAlertsPermissionsCountsHistoryAndAck(t *testing.T) {
	db, admin, owner, _, group, account := delegationFixture(t)
	service := newInspection(t.Context(), newAuthService(db, ""))
	defer service.close()
	service.registerAlerts(admin.mux.(*http.ServeMux))
	guest := newBrowser(t, admin.mux)
	identityRequest(t, guest, "GET", "/api/alerts", nil, 401)
	identityRequest(t, guest, "POST", "/api/alerts/1/ack", struct{}{}, 401)
	member := newBrowser(t, admin.mux)
	identityRequest(t, member, "POST", "/api/auth/login", map[string]string{"username": account.Username, "password": identityTestPassword}, 200)
	member.readSession(t)
	identityRequest(t, admin, "PUT", identityMemberPath(group.ID, account.ID), struct{}{}, 204)
	scope := fmt.Sprintf("/api/groups/%d/scopes/1", group.ID)
	orders := map[string]string{"scope": "namespace", "namespace": "orders"}
	identityRequest(t, admin, "PUT", scope, orders, 204)
	overlap := identityTestGroup(t, admin, "订单备班")
	identityRequest(t, admin, "PUT", identityMemberPath(overlap.ID, account.ID), struct{}{}, 204)
	identityRequest(t, admin, "PUT", fmt.Sprintf("/api/groups/%d/scopes/1", overlap.ID), orders, 204)
	base := time.Now().UTC().Add(-10 * time.Minute)
	record := func(cluster int64, kind, ns, uid string, sec int, failing bool) {
		t.Helper()
		at := base.Add(time.Duration(sec) * time.Second)
		writeTestAlerts(t, db, func(tx *sql.Tx) error {
			return recordConditionAlert(t.Context(), tx, conditionAlertInput{
				ClusterID: cluster, Kind: kind, Namespace: ns, Name: "api", UID: uid, Rule: "state",
				At: at, Failing: failing, Summary: uid, Evidence: []overviewEvent{{
					objectUID: uid, ClusterID: cluster, UID: "event-" + uid, Kind: kind, Name: "api", Namespace: ns,
					Type: "Warning", Reason: "Failed", Time: at,
				}},
			})
		})
	}
	record(1, "Pod", "orders", "visible", 0, true)
	record(1, "Pod", "orders", "visible", 30, false)
	record(1, "Pod", "orders", "visible", 35, true)
	record(1, "Node", "", "private-node", 40, true)
	record(1, "Cluster", "", "private-cluster", 41, true)
	record(1, "Pod", "secret", "private-space", 42, true)
	record(2, "Pod", "orders", "private-remote", 43, true)
	record(2, "Pod", "orders", "private-remote", 44, false)
	list := func(b *authBrowser, query string) alertList {
		t.Helper()
		return decodeIdentity[alertList](t, identityRequest(t, b, "GET", "/api/alerts"+query, nil, 200))
	}
	api := func(id int64) string { return fmt.Sprintf("/api/alerts/%d/ack", id) }
	if d := list(admin, ""); d.Counts != (alertCounts{}) || d.Total != 0 || d.Items == nil || len(d.Choices) != 0 {
		t.Fatal("平台管理员通过管理身份获取了未授权的巡检数据")
	}
	if d := list(owner, ""); d.Counts != (alertCounts{4, 4, 2}) || d.Total != 6 {
		t.Fatalf("整集群及跨集群统计错误 %+v", d.Counts)
	}
	if d := list(owner, "?status=unacknowledged&limit=1"); d.Total != 4 || d.Counts.Unacknowledged != 4 ||
		len(d.Items) != 1 || d.Items[0].UID != "private-space" {
		t.Fatal("导航提醒必须返回最近触发的一项及全部可见活动未确认数")
	}
	visible := list(member, "?clusterId=1")
	if visible.Counts != (alertCounts{1, 1, 1}) || visible.Total != 2 || len(visible.Items) != 2 || len(visible.Choices) != 1 {
		t.Fatalf("授权、重叠组或计数错误 %+v", visible)
	}
	active, history := visible.Items[0], visible.Items[1]
	if active.Status != "active" || history.Status != "recovered" || active.ID == history.ID ||
		!active.ObservationInterrupted || history.ObservationInterrupted || history.RecoveredAt == nil ||
		len(history.Evidence) != 1 || history.Evidence[0].UID != "event-visible" || len(active.Evidence) != 1 {
		t.Fatalf("活动、恢复实例或事件归属错误 %+v", visible.Items)
	}
	page := list(member, "?limit=1&offset=1")
	if page.Counts != visible.Counts || page.Total != 2 || len(page.Items) != 1 || page.Items[0].ID != history.ID {
		t.Fatal("分页改变了可见统计或引入不可见实例")
	}
	writeTestAlerts(t, db, func(tx *sql.Tx) error {
		for _, gap := range []time.Duration{alertMaxGap, alertMaxGap + time.Nanosecond} {
			at := active.LastObservedAt.Add(gap)
			d, err := readAlertList(t.Context(), tx, account.ID, alertFilter{status: "active", limit: 1}, at)
			if err != nil {
				return err
			}
			if len(d.Items) != 1 || d.Items[0].ObservationInterrupted != (gap > alertMaxGap) ||
				d.Items[0].ID != active.ID || d.Counts != visible.Counts {
				t.Fatalf("缺测时间 %v 错误地改变了观测状态或活动实例", gap)
			}
		}
		return nil
	})
	for _, id := range []int64{history.ID, history.ID} {
		identityRequest(t, member, "POST", api(id), struct{}{}, 204)
	}
	if d := list(member, "?status=unacknowledged"); d.Total != 1 || d.Items[0].ID != active.ID || d.Items[0].AcknowledgedAt != nil {
		t.Fatal("旧实例的确认抑制了当前复发实例")
	}
	if w := member.request("POST", api(active.ID), "https://other.invalid", struct{}{}); w.Code != 403 {
		t.Fatal("确认接口接受了其他来源")
	}
	token := member.state.CSRFToken
	member.state.CSRFToken = ""
	identityRequest(t, member, "POST", api(active.ID), struct{}{}, 403)
	member.state.CSRFToken = token
	if _, err := db.Exec(`CREATE TEMP TRIGGER fail_alert_ack_audit BEFORE INSERT ON audit_events
		WHEN NEW.action='alert_ack' BEGIN SELECT RAISE(ABORT,'audit unavailable'); END;`); err != nil {
		t.Fatal(err)
	}
	identityRequest(t, member, "POST", api(active.ID), struct{}{}, 503)
	identityCount(t, db, 0, `SELECT count(*) FROM alert_acknowledgements WHERE alert_id=? AND account_id=?`, active.ID, account.ID)
	if _, err := db.Exec(`DROP TRIGGER fail_alert_ack_audit`); err != nil {
		t.Fatal(err)
	}
	identityRequest(t, member, "POST", api(active.ID), struct{}{}, 204)
	identityRequest(t, member, "POST", api(active.ID), struct{}{}, 204)
	if d := list(member, "?status=active"); d.Counts != (alertCounts{1, 0, 1}) ||
		d.Total != 1 || d.Items[0].ID != active.ID || d.Items[0].AcknowledgedAt == nil {
		t.Fatal("确认应只改变本人的确认状态与未确认数")
	}
	if d := list(owner, "?clusterId=1&status=unacknowledged"); d.Total != 4 || len(d.Items) != 4 {
		t.Fatal("一个账号的确认影响了另一账号")
	}
	identityCount(t, db, 2, `SELECT count(*) FROM audit_events WHERE actor_id=? AND action='alert_ack' AND outcome='success'`, account.ID)
	hidden := list(owner, "?clusterId=1&status=active").Items[0]
	unknown := identityRequest(t, member, "POST", api(9999), struct{}{}, 404)
	denied := identityRequest(t, member, "POST", api(hidden.ID), struct{}{}, 404)
	if denied.Body.String() != unknown.Body.String() {
		t.Fatal("按编号确认可推断未授权的告警")
	}
	identityRequest(t, admin, "DELETE", scope, orders, 204)
	if d := list(member, ""); d.Total != 2 {
		t.Fatal("撤销重叠授权中的一项意外收回了另一项")
	}
	identityRequest(t, admin, "DELETE", identityMemberPath(overlap.ID, account.ID), struct{}{}, 204)
	if d := list(member, ""); d.Total != 0 || d.Counts != (alertCounts{}) || len(d.Items)+len(d.Choices) != 0 {
		t.Fatal("撤权后列表或数量仍然可见")
	}
	if w := identityRequest(t, member, "POST", api(active.ID), struct{}{}, 404); w.Body.String() != unknown.Body.String() {
		t.Fatal("撤权后仍能确认或判断原告警存在")
	}
	gone := identityRequest(t, member, "GET", "/api/alerts?clusterId=1", nil, 404)
	missing := identityRequest(t, member, "GET", "/api/alerts?clusterId=9999", nil, 404)
	if gone.Body.String() != missing.Body.String() || strings.Contains(gone.Body.String(), "visible") {
		t.Fatal("指定集群查询泄露了历史实例或证据")
	}
	for _, query := range []string{"?clusterId=0", "?limit=101", "?offset=-1", "?status=x", "?clusterId=1&clusterId=2"} {
		identityRequest(t, owner, "GET", "/api/alerts"+query, nil, 400)
	}
}
