package main

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestEffectiveScopesAfterGroupChanges(t *testing.T) {
	db, admin := identityFixture(t)
	for id := 1; id <= 4; id++ {
		c := clusterRecord{Name: fmt.Sprintf("范围测试-%d", id), Endpoint: fmt.Sprintf("https://cluster-%d.test", id),
			Status: "connected", identity: fmt.Sprint(id), secretVersion: 1}
		if id == 4 {
			c.Status, c.identity, c.secretVersion = "pending", "", 0
		}
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if err := saveCluster(t.Context(), tx, &c); err != nil {
			tx.Rollback()
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	account := identityTestAccount(t, admin, "多组成员")
	orders, payments := identityTestGroup(t, admin, "订单组"), identityTestGroup(t, admin, "支付组")
	member := newBrowser(t, admin.mux)
	identityRequest(t, member, "GET", "/api/me/scopes", nil, 401)
	identityRequest(t, member, "POST", "/api/auth/login", map[string]string{"username": account.Username, "password": identityTestPassword}, 200)
	member.readSession(t)
	scope := func(group, cluster int64, namespace string, grant bool, status int) {
		t.Helper()
		kind, method := "namespace", "PUT"
		if namespace == "" {
			kind = "cluster"
		}
		if !grant {
			method = "DELETE"
		}
		identityRequest(t, admin, method, fmt.Sprintf("/api/groups/%d/scopes/%d", group, cluster),
			map[string]string{"scope": kind, "namespace": namespace}, status)
	}
	list := func() []scopeSummary {
		t.Helper()
		reply := identityRequest(t, member, "GET", "/api/me/scopes", nil, 200)
		for _, private := range []string{"endpoint", "revision", "version", "metrics", "checkedAt", "status", "cluster-1.test", "范围测试-3", "范围测试-4"} {
			if strings.Contains(reply.Body.String(), private) {
				t.Fatal("member scope response contained an inventory field or ungranted cluster")
			}
		}
		return decodeIdentity[map[string][]scopeSummary](t, reply)["clusters"]
	}
	scope(orders.ID, 1, "common", true, 204)
	scope(orders.ID, 1, "common", true, 409)
	scope(orders.ID, 1, "orders", true, 204)
	scope(payments.ID, 1, "common", true, 204)
	scope(payments.ID, 1, "payments", true, 204)
	scope(payments.ID, 2, "", true, 204)
	scope(orders.ID, 4, "", true, 404)
	scope(orders.ID, 1, "INVALID", true, 400)
	if items := list(); items == nil || len(items) != 0 {
		t.Fatal("unassigned account saw granted data")
	}
	for _, g := range []identityGroup{orders, payments} {
		identityRequest(t, admin, "PUT", identityMemberPath(g.ID, account.ID), struct{}{}, 204)
	}
	items := list()
	if len(items) != 2 || items[0].Whole || !slices.Equal(items[0].Namespaces, []string{"common", "orders", "payments"}) ||
		!items[1].Whole || len(items[1].Namespaces) != 0 {
		t.Fatal("incorrect cross-cluster scope union")
	}
	scope(orders.ID, 1, "", true, 204)
	if top := list()[0]; !top.Whole || len(top.Namespaces) != 0 {
		t.Fatal("whole-cluster grant did not cover narrower grants")
	}
	adminPath := fmt.Sprintf("/api/groups/%d/scopes", orders.ID)
	identityRequest(t, member, "GET", adminPath, nil, 403)
	identityRequest(t, member, "PUT", adminPath+"/1", map[string]string{"scope": "cluster"}, 403)
	identityRequest(t, admin, "PUT", adminPath+"/1", struct{}{}, 400)
	identityRequest(t, member, "GET", "/api/me/scopes/3", nil, 404)
	scope(orders.ID, 1, "", false, 204)
	identityRequest(t, admin, "DELETE", identityMemberPath(payments.ID, account.ID), struct{}{}, 204)
	items = list()
	if len(items) != 1 || items[0].Whole || !slices.Equal(items[0].Namespaces, []string{"common", "orders"}) {
		t.Fatal("leaving one group changed overlap or preserved its exclusive grants")
	}
	missing := identityRequest(t, member, "GET", "/api/me/scopes/2", nil, 404)
	unknown := identityRequest(t, member, "GET", "/api/me/scopes/9876", nil, 404)
	if missing.Body.String() != unknown.Body.String() {
		t.Fatal("direct reads disclosed existence")
	}
	scope(orders.ID, 1, "common", false, 204)
	scope(orders.ID, 1, "common", false, 404)
	scope(orders.ID, 1, "common", true, 204)
	if _, err := db.Exec(`CREATE TRIGGER fail_scope_audit BEFORE INSERT ON audit_events
		WHEN NEW.action='scope_revoke' BEGIN SELECT RAISE(ABORT,'test rollback'); END`); err != nil {
		t.Fatal(err)
	}
	scope(orders.ID, 1, "orders", false, 503)
	detail := decodeIdentity[scopeSummary](t, identityRequest(t, member, "GET", "/api/me/scopes/1", nil, 200))
	if !slices.Equal(detail.Namespaces, []string{"common", "orders"}) {
		t.Fatal("failed audit committed a revocation")
	}
	identityCount(t, db, 1, `SELECT COUNT(*) FROM group_scopes WHERE group_id=? AND cluster_id=1 AND namespace='common'`, orders.ID)
	identityRequest(t, admin, "POST", fmt.Sprintf("/api/accounts/%d/disable", account.ID), struct{}{}, 204)
	identityRequest(t, member, "GET", "/api/me/scopes/1", nil, 401)
}

func TestScopeMigrationPreservesV3RelationshipsAndCredential(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "kubeatlas.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE platform_instance(id INTEGER PRIMARY KEY, initialized_at TEXT);
		INSERT INTO platform_instance VALUES(1,'2025-10-01T00:00:00Z');` + authSchema + securitySchema + identityAdminSchema + `
		CREATE TABLE clusters(id INTEGER PRIMARY KEY,name TEXT,endpoint TEXT UNIQUE,status TEXT,version TEXT,
		  metrics_version TEXT,message TEXT,checked_at TEXT,revision INTEGER,cluster_uid TEXT,credential_version INTEGER);
		INSERT INTO accounts VALUES(7,'迁移前账号','old-hash',1,1);
		INSERT INTO user_groups VALUES(21,'迁移前组'); INSERT INTO group_members VALUES(21,7);
		INSERT INTO audit_events VALUES(92,7,'member_add',21,'success',1700000000);
		INSERT INTO member_audit_accounts VALUES(92,7);
		INSERT INTO clusters VALUES(45,'原有集群','https://original.test','connected','v1.37.0','','','',4,'original',1);
		PRAGMA user_version=3;`)
	if err != nil {
		t.Fatal(err)
	}
	key := securityTestKey(t)
	if err := bindTestVault(t, db, key).put(t.Context(), db, clusterCredential, 45, []byte(`{"token":"legacy-fixture","ca":"test-ca"}`), time.Time{}); err != nil {
		t.Fatal(err)
	}
	db.Close()
	upgraded, err := openStore(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	identityCount(t, upgraded, 1, `SELECT count(*) FROM member_audit_accounts m JOIN audit_events a ON a.id=m.event_id
		JOIN group_members g ON g.group_id=a.target_id AND g.account_id=m.account_id WHERE a.id=92 AND a.occurred_at_ns=1700000000`)
	identityCount(t, upgraded, 0, "SELECT count(*) FROM pragma_foreign_key_check")
	identityCount(t, upgraded, 1, `SELECT count(*) FROM clusters WHERE id=45 AND revision=4 AND cluster_uid='original'`)
	plain, err := bindTestVault(t, upgraded, key).get(t.Context(), upgraded, clusterCredential, 45)
	if err != nil || string(plain) != `{"token":"legacy-fixture","ca":"test-ca"}` {
		t.Fatal("legacy credential did not survive v3 upgrade")
	}
}
