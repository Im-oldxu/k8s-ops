package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

type releaseTestSite struct {
	s                   *releaseService
	member, peer, admin *authBrowser
	memberToken         []byte
}

func newReleaseTestSite(t *testing.T) releaseTestSite {
	t.Helper()
	db, err := openStore(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	_, err = db.Exec(`INSERT INTO accounts VALUES(2,'member','unused',0,1),(3,'peer','unused',0,1),(4,'admin','unused',1,1);
		INSERT INTO user_groups VALUES(1,'orders'),(2,'payments');
		INSERT INTO group_members VALUES(1,2),(2,2),(1,3);
		INSERT INTO clusters (` + clusterColumns + `) VALUES(11,'上海','https://a.test','connected','','','','',1,'cluster-a',1),
		(12,'新加坡','https://b.test','connected','','','','',1,'cluster-b',1);
		INSERT INTO group_scopes VALUES(1,1,11,'orders',1),(2,2,12,'payments',1);`)
	if err != nil {
		t.Fatal(err)
	}
	auth := newAuthService(db, "")
	inspection := newInspection(t.Context(), auth)
	t.Cleanup(inspection.close)
	s := newReleaseService(inspection, bindTestVault(t, db, securityTestKey(t)), 0)
	mux := http.NewServeMux()
	auth.register(mux)
	auth.registerIdentityAdmin(mux)
	s.register(mux)
	browser := func(id int64) (*authBrowser, []byte) {
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		raw, err := issueSession(t.Context(), tx, id)
		if err != nil || tx.Commit() != nil {
			t.Fatal("签发隔离会话失败")
		}
		b := &authBrowser{mux: mux, cookies: map[string]*http.Cookie{sessionCookie: {Name: sessionCookie, Value: base64.RawURLEncoding.EncodeToString(raw)}}}
		b.readSession(t)
		return b, raw
	}
	member, token := browser(2)
	peer, _ := browser(3)
	admin, _ := browser(4)
	return releaseTestSite{s, member, peer, admin, token}
}

func releaseTestRequest() releaseRequest {
	return releaseRequest{RequestID: "fixture-batch", Targets: []releaseTarget{{11, "orders"}, {12, "payments"}}, Documents: []releaseDocument{{YAML: `apiVersion: v1
kind: Secret
metadata:
  name: orders-creds
  annotations:
    test.example/note: history-must-not-copy-this-annotation
stringData:
  password: isolated-secret-canary
---
apiVersion: storage.k8s.io/v1
kind: StorageClass
metadata:
  name: storage-test
provisioner: example.test/storage`}}}
}

func TestReleaseHistoryIdempotencyAndRevocation(t *testing.T) {
	site := newReleaseTestSite(t)
	req := releaseTestRequest()
	accepted := decodeIdentity[releaseAccepted](t, identityRequest(t, site.member, "POST", "/api/releases", req, 202))
	if accepted.ID <= 0 || len(accepted.Skipped) != 2 {
		t.Fatal("越权项目未逐集群回执")
	}
	db := site.s.auth.db
	identityCount(t, db, 2, `SELECT count(*) FROM release_targets`)
	identityCount(t, db, 4, `SELECT count(*) FROM release_items`)
	identityCount(t, db, 2, `SELECT count(*) FROM vault_records WHERE purpose='temporary_manifest'`)
	second := decodeIdentity[releaseAccepted](t, identityRequest(t, site.member, "POST", "/api/releases", req, 202))
	if second.ID != accepted.ID || len(second.Skipped) != 2 {
		t.Fatal("重复调用改变了批次或回执")
	}
	changed := req
	changed.Targets = []releaseTarget{{11, "orders"}}
	identityRequest(t, site.member, "POST", "/api/releases", changed, 409)
	path := fmt.Sprintf("/api/releases/%d", accepted.ID)
	response := identityRequest(t, site.peer, "GET", path, nil, 200)
	detail := decodeIdentity[releaseDetail](t, response)
	if detail.Total != 1 || detail.Pending != 1 || len(detail.Items) != 1 || detail.Items[0].ClusterID != 11 ||
		!strings.Contains(detail.Items[0].Manifest, "password") || !strings.Contains(detail.Items[0].Manifest, "••••••") {
		t.Fatal("历史可见条数或键名遮盖不正确")
	}
	for _, forbiddenText := range []string{"新加坡", "StorageClass", "isolated-secret-canary", "history-must-not-copy-this-annotation"} {
		if strings.Contains(response.Body.String(), forbiddenText) {
			t.Fatal("历史含越权资源或敏感内容")
		}
	}
	var history, sealed []byte
	if err := db.QueryRow(`SELECT i.history,v.sealed FROM release_items i JOIN vault_records v ON v.record_id=i.id WHERE v.purpose='temporary_manifest' LIMIT 1`).Scan(&history, &sealed); err != nil {
		t.Fatal(err)
	}
	for _, data := range [][]byte{history, sealed} {
		if bytes.Contains(data, []byte("isolated-secret-canary")) {
			t.Fatal("数据库含清单明文")
		}
	}
	identityRequest(t, site.admin, "GET", path, nil, 404)
	identityRequest(t, site.admin, "DELETE", "/api/groups/1/scopes/11", map[string]string{"scope": "namespace", "namespace": "orders"}, 204)
	identityRequest(t, site.peer, "GET", path, nil, 404)
	peerList := decodeIdentity[struct{ Batches []releaseSummary }](t, identityRequest(t, site.peer, "GET", "/api/releases", nil, 200))
	if len(peerList.Batches) != 0 {
		t.Fatal("撤权后仍能推断历史批次")
	}
	memberView := decodeIdentity[releaseDetail](t, identityRequest(t, site.member, "GET", path, nil, 200))
	if memberView.Total != 1 || memberView.Items[0].ClusterID != 12 {
		t.Fatal("撤权后历史未重算")
	}
	if err := site.s.processNext(t.Context(), 11); err != nil {
		t.Fatal(err)
	}
	identityCount(t, db, 1, `SELECT count(*) FROM release_items WHERE cluster_id=11 AND kind='Secret' AND status='denied'`)
	identityCount(t, db, 1, `SELECT count(*) FROM vault_records WHERE purpose='temporary_manifest'`)
}

func TestReleaseAtomicAcceptanceAndConcurrentDuplicates(t *testing.T) {
	site := newReleaseTestSite(t)
	db := site.s.auth.db
	req := releaseTestRequest()
	_, err := db.Exec(`CREATE TRIGGER fail_batch BEFORE INSERT ON audit_events WHEN NEW.action='release_submit'
		BEGIN SELECT RAISE(ABORT,'isolated test'); END`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = site.s.accept(t.Context(), site.memberToken, req); err == nil {
		t.Fatal("损坏的事务意外受理")
	}
	for _, table := range []string{"release_batches", "release_targets", "release_items", "vault_records"} {
		identityCount(t, db, 0, "SELECT count(*) FROM "+table)
	}
	if _, err = db.Exec(`DROP TRIGGER fail_batch`); err != nil {
		t.Fatal(err)
	}
	const concurrent = 6
	var wg sync.WaitGroup
	ids := make(chan int64, concurrent)
	for range concurrent {
		wg.Go(func() {
			result, err := site.s.accept(t.Context(), site.memberToken, req)
			if err != nil {
				t.Error(err)
				return
			}
			ids <- result.ID
		})
	}
	wg.Wait()
	close(ids)
	var first int64
	for id := range ids {
		if first != 0 && id != first {
			t.Fatal("并发重复提交产生多个批次")
		}
		first = id
	}
	identityCount(t, db, 1, `SELECT count(*) FROM release_batches`)
	identityCount(t, db, 1, `SELECT count(*) FROM audit_events WHERE action='release_submit' AND outcome='success'`)
}

func TestReleaseRecoveryExpiryAndRetention(t *testing.T) {
	site := newReleaseTestSite(t)
	req := releaseTestRequest()
	ctx := t.Context()
	db := site.s.auth.db
	if _, err := site.s.accept(ctx, site.memberToken, req); err != nil {
		t.Fatal(err)
	}
	// 第一项模拟进程退出前已登记发送，另一项始终未获派发。
	if _, err := db.Exec(`UPDATE release_items SET status='sending' WHERE cluster_id=11 AND kind='Secret'`); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(25 * time.Hour)
	if err := pruneSecurityData(ctx, db, future, 0); err != nil {
		t.Fatal(err)
	}
	reopened := newReleaseService(site.s.inspection, site.s.vault, time.Hour)
	if err := reopened.prune(ctx, future); err != nil {
		t.Fatal(err)
	}
	identityCount(t, db, 1, `SELECT count(*) FROM release_batches`)
	for _, id := range []int64{11, 12} {
		if err := reopened.processNext(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	identityCount(t, db, 1, `SELECT count(*) FROM release_items WHERE status='uncertain' AND next_check_ns IS NULL`)
	identityCount(t, db, 1, `SELECT count(*) FROM release_items WHERE status='failed' AND next_check_ns IS NULL`)
	identityCount(t, db, 0, `SELECT count(*) FROM vault_records WHERE purpose='temporary_manifest'`)
	if err := reopened.prune(ctx, future); err != nil {
		t.Fatal(err)
	}
	identityCount(t, db, 0, `SELECT count(*) FROM release_items`)
	identityCount(t, db, 1, `SELECT count(*) FROM audit_events WHERE action='release_submit'`)
	retry, err := reopened.accept(ctx, site.memberToken, req)
	if err != nil || retry.ID != 1 || len(retry.Skipped) != 0 {
		t.Fatal("过期批次重试没有返回原标识", err)
	}
	identityCount(t, db, 0, `SELECT count(*) FROM release_items`)
}

func TestReleaseRevocationOrdersWithDispatch(t *testing.T) {
	site := newReleaseTestSite(t)
	auth := site.s.auth
	auth.releaseDispatch.RLock()
	started, done := make(chan struct{}), make(chan error, 1)
	go func() {
		close(started)
		reply := site.admin.request("DELETE", "/api/groups/1/scopes/11", identityTestOrigin, map[string]string{"scope": "namespace", "namespace": "orders"})
		if reply.Code != 204 {
			done <- fmt.Errorf("撤权返回 %d", reply.Code)
			return
		}
		done <- nil
	}()
	<-started
	select {
	case <-done:
		auth.releaseDispatch.RUnlock()
		t.Fatal("发送过程中的撤权越过了派发顺序")
	case <-time.After(30 * time.Millisecond):
	}
	auth.releaseDispatch.RUnlock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("发送结束后未能撤权")
	}
	ok, err := releaseAllowed(context.Background(), auth.db, 2, 11, "orders")
	if ok || err != nil {
		t.Fatal("撤权后的派发仍有权限", err)
	}
}
