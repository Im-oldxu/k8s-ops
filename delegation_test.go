package main

import (
	"database/sql"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// 两个真实的本地平台账号和独立 SQLite；委派只读取集群登记和平台授权。
func delegationFixture(t *testing.T) (*sql.DB, *authBrowser, *authBrowser, identityGroup, identityGroup, identityAccount) {
	t.Helper()
	db, admin := identityFixture(t)
	_, err := db.Exec(`INSERT INTO clusters
		(id,name,endpoint,status,version,metrics_version,message,checked_at,revision,cluster_uid,credential_version)
		VALUES (1,'开发集群','https://dev.test','connected','','','','',1,'dev',1),
		       (2,'集成集群','https://qa.test','connected','','','','',1,'qa',1),
		       (3,'其他集群','https://other.test','connected','','','','',1,'other',1),
		       (4,'待接入','https://pending.test','pending','','','','',1,'',0)`)
	if err != nil {
		t.Fatal(err)
	}
	owner := identityTestAccount(t, admin, "双集群负责人")
	member := identityTestAccount(t, admin, "订单开发")
	owners := identityTestGroup(t, admin, "集群负责人组")
	orders := identityTestGroup(t, admin, "订单组")
	identityRequest(t, admin, "PUT", identityMemberPath(owners.ID, owner.ID), struct{}{}, 204)
	for _, id := range []int{1, 2} {
		identityRequest(t, admin, "PUT", fmt.Sprintf("/api/groups/%d/scopes/%d", owners.ID, id), map[string]string{"scope": "cluster"}, 204)
	}
	identityRequest(t, admin, "PUT", fmt.Sprintf("/api/groups/%d/scopes/3", owners.ID),
		map[string]string{"scope": "namespace", "namespace": "reader"}, 204)
	browser := newBrowser(t, admin.mux)
	identityRequest(t, browser, "POST", "/api/auth/login", map[string]string{"username": owner.Username, "password": identityTestPassword}, 200)
	browser.readSession(t)
	return db, admin, browser, owners, orders, member
}

func TestDelegatedNamespaceAndMembership(t *testing.T) {
	db, admin, owner, owners, orders, member := delegationFixture(t)
	base := fmt.Sprintf("/api/delegations/1/groups/%d", orders.ID)
	other := fmt.Sprintf("/api/delegations/2/groups/%d", orders.ID)
	ns := map[string]string{"namespace": "orders"}
	account := map[string]string{"username": member.Username}
	detail := func(path string) delegatedGroup {
		t.Helper()
		return decodeIdentity[delegatedGroup](t, identityRequest(t, owner, "GET", path, nil, 200))
	}
	// 无整集群授权、待接入与未知编号均不透露登记状态。目录只提供可选组名称及编号。
	guest := newBrowser(t, admin.mux)
	identityRequest(t, guest, "GET", base, nil, 401)
	identityRequest(t, guest, "PUT", base+"/members", account, 401)
	for _, id := range []int{3, 4, 999} {
		path := fmt.Sprintf("/api/delegations/%d/groups", id)
		w := identityRequest(t, owner, "GET", path, nil, 404)
		if w.Body.String() != identityRequest(t, owner, "GET", "/api/delegations/999/groups", nil, 404).Body.String() {
			t.Fatal("cluster existence disclosed")
		}
		identityRequest(t, owner, "PUT", fmt.Sprintf("%s/%d/namespaces", path, orders.ID), ns, 404)
	}
	groups := decodeIdentity[map[string][]map[string]any](t, identityRequest(t, owner, "GET", "/api/delegations/1/groups", nil, 200))["groups"]
	if len(groups) != 2 || len(groups[0]) != 2 || groups[1]["name"] != orders.Name {
		t.Fatal("group selector must contain only existing IDs and names")
	}
	identityRequest(t, owner, "GET", "/api/accounts", nil, 403)
	identityRequest(t, owner, "POST", "/api/groups", map[string]string{"name": "应拒绝"}, 403)
	identityRequest(t, owner, "GET", "/api/delegations/1/groups/999", nil, 404)
	if group := detail(base); group.CanManageMembers || group.Members != nil || group.Namespaces == nil {
		t.Fatal("empty scope group exposed roster or member control")
	}
	identityRequest(t, owner, "PUT", base+"/members", account, 403)
	for _, invalid := range []any{struct{}{}, map[string]string{"namespace": ""}, map[string]string{"namespace": "A"},
		map[string]string{"namespace": "fixed", "scope": "cluster"}} {
		identityRequest(t, owner, "PUT", base+"/namespaces", invalid, 400)
	}
	if w := owner.request("PUT", base+"/namespaces", "https://other.invalid", ns); w.Code != 403 {
		t.Fatal("cross-origin grant accepted")
	}
	identityRequest(t, owner, "PUT", base+"/namespaces", ns, 204)
	identityRequest(t, owner, "PUT", base+"/namespaces", ns, 409)
	identityRequest(t, owner, "PUT", base+"/members", map[string]string{"username": "不存在"}, 404)
	identityRequest(t, owner, "PUT", base+"/members", account, 204)
	identityRequest(t, owner, "PUT", base+"/members", account, 409)
	if group := detail(base); !group.CanManageMembers || !slices.Equal(group.Members, []string{member.Username}) ||
		!slices.Equal(group.Namespaces, []string{"orders"}) {
		t.Fatal("single-cluster namespace group could not be managed")
	}
	identityCount(t, db, 1, `SELECT count(*) FROM member_audit_accounts m JOIN audit_events e ON e.id=m.event_id
		WHERE e.actor_id=? AND e.target_id=? AND e.action='member_add' AND e.outcome='success' AND m.account_id=?`,
		owner.state.User.ID, orders.ID, member.ID)
	identityCount(t, db, 1, `SELECT count(*) FROM audit_events e JOIN group_scopes s ON s.id=e.target_id
		WHERE e.actor_id=? AND e.action='scope_grant' AND e.outcome='success' AND s.group_id=? AND s.namespace='orders'`,
		owner.state.User.ID, orders.ID)
	remote := map[string]string{"namespace": "private-qa"}
	identityRequest(t, owner, "PUT", other+"/namespaces", remote, 204)
	for _, path := range []string{base, other} {
		group := detail(path)
		if group.CanManageMembers || group.Members != nil || len(group.Namespaces) != 1 {
			t.Fatal("multi-cluster group exposed roster, even though caller owns both clusters")
		}
		identityRequest(t, owner, "DELETE", path+"/members", account, 403)
	}
	if slices.Contains(detail(base).Namespaces, "private-qa") {
		t.Fatal("cluster view included another cluster's namespace")
	}
	identityRequest(t, owner, "DELETE", other+"/namespaces", remote, 204)
	wholePath := fmt.Sprintf("/api/groups/%d/scopes/1", orders.ID)
	identityRequest(t, admin, "PUT", wholePath, map[string]string{"scope": "cluster"}, 204)
	if group := detail(base); group.CanManageMembers || group.Members != nil {
		t.Fatal("mixed namespace and whole-cluster group passed membership policy")
	}
	identityRequest(t, owner, "DELETE", base+"/members", account, 403)
	identityRequest(t, owner, "DELETE", wholePath, map[string]string{"scope": "cluster"}, 403)
	identityRequest(t, admin, "DELETE", wholePath, map[string]string{"scope": "cluster"}, 204)
	identityRequest(t, owner, "DELETE", base+"/members", account, 204)
	identityRequest(t, owner, "DELETE", base+"/members", account, 404)
	identityRequest(t, owner, "DELETE", base+"/namespaces", ns, 204)
	identityRequest(t, owner, "DELETE", base+"/namespaces", ns, 404)
	identityRequest(t, owner, "PUT", base+"/members", account, 403)
	identityRequest(t, admin, "DELETE", identityMemberPath(owners.ID, owner.state.User.ID), struct{}{}, 204)
	identityRequest(t, owner, "GET", base, nil, 404)
	identityRequest(t, owner, "PUT", base+"/namespaces", ns, 404)
}

func TestDelegationRechecksAfterRequestStarts(t *testing.T) {
	db, admin, owner, owners, orders, member := delegationFixture(t)
	base := fmt.Sprintf("/api/delegations/1/groups/%d", orders.ID)
	ns := map[string]string{"namespace": "orders"}
	identityRequest(t, owner, "PUT", base+"/namespaces", ns, 204)
	inFlight := func(path, input string, beforeCommit func(), want int) {
		t.Helper()
		body := &identityBodyAfterCheck{Reader: strings.NewReader(input), onRead: beforeCommit}
		r := httptest.NewRequest("PUT", identityTestOrigin+path, body)
		r.Header.Set("Origin", identityTestOrigin)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", owner.state.CSRFToken)
		r.AddCookie(owner.cookies[sessionCookie])
		w := httptest.NewRecorder()
		owner.mux.ServeHTTP(w, r)
		if w.Code != want || body.onRead != nil {
			t.Fatalf("in-flight delegation returned %d, want %d", w.Code, want)
		}
	}
	// 成员请求已通过同源与会话检查。管理员在写事务前为目标组新授其他集群的命名空间。
	inFlight(base+"/members", `{"username":"订单开发"}`, func() {
		identityRequest(t, admin, "PUT", fmt.Sprintf("/api/groups/%d/scopes/3", orders.ID),
			map[string]string{"scope": "namespace", "namespace": "other"}, 204)
	}, 403)
	identityCount(t, db, 0, `SELECT count(*) FROM group_members WHERE group_id=? AND account_id=?`, orders.ID, member.ID)
	inFlight(base+"/namespaces", `{"namespace":"late"}`, func() {
		identityRequest(t, admin, "DELETE", fmt.Sprintf("/api/groups/%d/scopes/1", owners.ID), map[string]string{"scope": "cluster"}, 204)
	}, 404)
	identityCount(t, db, 0, `SELECT count(*) FROM group_scopes WHERE namespace='late'`)
	identityRequest(t, admin, "PUT", fmt.Sprintf("/api/groups/%d/scopes/1", owners.ID), map[string]string{"scope": "cluster"}, 204)
	inFlight(base+"/namespaces", `{"namespace":"disabled"}`, func() {
		identityRequest(t, admin, "POST", fmt.Sprintf("/api/accounts/%d/disable", owner.state.User.ID), struct{}{}, 204)
	}, 401)
	identityCount(t, db, 0, `SELECT count(*) FROM group_scopes WHERE namespace='disabled'`)
}

func TestDelegationAuditRollback(t *testing.T) {
	db, _, owner, _, orders, member := delegationFixture(t)
	base := fmt.Sprintf("/api/delegations/1/groups/%d", orders.ID)
	identityRequest(t, owner, "PUT", base+"/namespaces", map[string]string{"namespace": "orders"}, 204)
	if _, err := db.Exec(`CREATE TRIGGER fail_detail BEFORE INSERT ON member_audit_accounts
		BEGIN SELECT RAISE(ABORT,'test rollback'); END;
		CREATE TRIGGER fail_grant BEFORE INSERT ON audit_events WHEN NEW.action='scope_revoke'
		BEGIN SELECT RAISE(ABORT,'test rollback'); END`); err != nil {
		t.Fatal(err)
	}
	identityRequest(t, owner, "PUT", base+"/members", map[string]string{"username": member.Username}, 503)
	identityRequest(t, owner, "DELETE", base+"/namespaces", map[string]string{"namespace": "orders"}, 503)
	identityCount(t, db, 0, `SELECT count(*) FROM group_members WHERE group_id=?`, orders.ID)
	identityCount(t, db, 0, `SELECT count(*) FROM audit_events WHERE actor_id=? AND action='member_add' AND outcome='success'`, owner.state.User.ID)
	identityCount(t, db, 1, `SELECT count(*) FROM group_scopes WHERE group_id=? AND active=1`, orders.ID)
}
