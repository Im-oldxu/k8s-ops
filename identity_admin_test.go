package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

const identityTestOrigin = "https://localhost"
const identityTestPassword = "仅供测试的本地账号密码短语"

func identityFixture(t *testing.T) (*sql.DB, *authBrowser) {
	t.Helper()
	db, err := openStore(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	const token = "identity-admin-test-bootstrap"
	service := newAuthService(db, token)
	mux := http.NewServeMux()
	service.register(mux)
	service.registerIdentityAdmin(mux)
	admin := newBrowser(t, mux)
	identityRequest(t, admin, "POST", "/api/auth/bootstrap", bootstrapBody(token), 200)
	admin.readSession(t)
	return db, admin
}

func identityRequest(t *testing.T, browser *authBrowser, method, path string, body any, want int) *httptest.ResponseRecorder {
	t.Helper()
	w := browser.request(method, path, identityTestOrigin, body)
	if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%s %s: status %d (want %d), cache %q", method, path, w.Code, want, w.Header().Get("Cache-Control"))
	}
	if want == 204 && w.Body.Len() != 0 {
		t.Fatalf("%s %s: response to 204 had a body", method, path)
	}
	if want >= 400 {
		var problem map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &problem); err != nil || len(problem) != 1 || problem["error"] == "" {
			t.Fatalf("%s %s: invalid error response", method, path)
		}
	}
	return w
}

func decodeIdentity[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func identityTestAccount(t *testing.T, b *authBrowser, username string) identityAccount {
	t.Helper()
	w := identityRequest(t, b, "POST", "/api/accounts", map[string]string{"username": username, "password": identityTestPassword}, 201)
	for _, field := range []string{"password", "password_hash", "csrfToken", identityTestPassword} {
		if strings.Contains(w.Body.String(), field) {
			t.Fatal("created account response exposed credential fields")
		}
	}
	account := decodeIdentity[identityAccount](t, w)
	if account.ID <= 0 || account.Username != username || !account.Enabled || account.IsAdmin || len(w.Result().Cookies()) != 0 {
		t.Fatal("creating a local user returned an unexpected identity or changed the session")
	}
	return account
}

func identityTestGroup(t *testing.T, b *authBrowser, name string) identityGroup {
	t.Helper()
	group := decodeIdentity[identityGroup](t, identityRequest(t, b, "POST", "/api/groups", map[string]string{"name": name}, 201))
	if group.ID <= 0 || group.Name != strings.TrimSpace(name) || group.MemberIDs == nil || len(group.MemberIDs) != 0 {
		t.Fatalf("invalid created group %v", group)
	}
	return group
}

func identityMemberPath(groupID, accountID int64) string {
	return fmt.Sprintf("/api/groups/%d/members/%d", groupID, accountID)
}

func identityCount(t *testing.T, db *sql.DB, want int, query string, args ...any) {
	t.Helper()
	var count int
	if err := db.QueryRow(query, args...).Scan(&count); err != nil || count != want {
		t.Fatalf("%s: got %d, want %d, err=%v", query, count, want, err)
	}
}

func TestIdentityAdminManyToMany(t *testing.T) {
	db, admin := identityFixture(t)
	initial := decodeIdentity[map[string][]identityGroup](t, identityRequest(t, admin, "GET", "/api/groups", nil, 200))
	if initial["groups"] == nil || len(initial["groups"]) != 0 {
		t.Fatal("empty group directory should contain an empty array")
	}
	alice := identityTestAccount(t, admin, "订单开发")
	bob := identityTestAccount(t, admin, "支付开发")
	orders := identityTestGroup(t, admin, "  订单 支持组  ")
	payments := identityTestGroup(t, admin, "支付组")
	ordersAlice := identityMemberPath(orders.ID, alice.ID)
	ordersBob := identityMemberPath(orders.ID, bob.ID)
	paymentsAlice := identityMemberPath(payments.ID, alice.ID)
	identityRequest(t, admin, "PUT", ordersAlice, struct{}{}, 204)
	identityRequest(t, admin, "PUT", ordersBob, struct{}{}, 204)
	identityRequest(t, admin, "PUT", paymentsAlice, struct{}{}, 204)
	identityRequest(t, admin, "PUT", paymentsAlice, struct{}{}, 409)

	checkGroups := func(orderMembers, paymentMembers []int64) {
		t.Helper()
		items := decodeIdentity[map[string][]identityGroup](t, identityRequest(t, admin, "GET", "/api/groups", nil, 200))["groups"]
		if len(items) != 2 || items[0].ID != orders.ID || items[1].ID != payments.ID ||
			!slices.Equal(items[0].MemberIDs, orderMembers) || !slices.Equal(items[1].MemberIDs, paymentMembers) ||
			items[1].MemberIDs == nil {
			t.Fatalf("unexpected group membership %v", items)
		}
	}
	checkGroups([]int64{alice.ID, bob.ID}, []int64{alice.ID})
	identityRequest(t, admin, "DELETE", paymentsAlice, struct{}{}, 204)
	identityRequest(t, admin, "DELETE", paymentsAlice, struct{}{}, 404)
	checkGroups([]int64{alice.ID, bob.ID}, []int64{})

	member := newBrowser(t, admin.mux)
	identityRequest(t, member, "POST", "/api/auth/login", map[string]string{"username": alice.Username, "password": identityTestPassword}, 200)
	member.readSession(t)
	if member.state.User == nil || *member.state.User != alice.localAccount {
		t.Fatal("new local account could not sign in as an ordinary member")
	}
	identityRequest(t, admin, "POST", fmt.Sprintf("/api/accounts/%d/disable", alice.ID), struct{}{}, 204)
	member.readSession(t)
	if member.state.User != nil {
		t.Fatal("disabled member retained a session")
	}
	w := identityRequest(t, admin, "GET", "/api/accounts", nil, 200)
	accounts := decodeIdentity[map[string][]identityAccount](t, w)["accounts"]
	if len(accounts) != 3 || accounts[0].ID != admin.state.User.ID || !accounts[0].IsAdmin || !accounts[0].Enabled ||
		accounts[1].ID != alice.ID || accounts[1].Enabled || accounts[2] != bob || strings.Contains(w.Body.String(), "password") {
		t.Fatalf("unexpected account directory: %v", accounts)
	}
	checkGroups([]int64{alice.ID, bob.ID}, []int64{})
	identityRequest(t, admin, "DELETE", ordersAlice, struct{}{}, 204)
	checkGroups([]int64{bob.ID}, []int64{})

	for _, event := range []struct {
		action         string
		target, member int64
	}{
		{"account_create", alice.ID, 0}, {"account_create", bob.ID, 0},
		{"group_create", orders.ID, 0}, {"group_create", payments.ID, 0},
		{"member_add", orders.ID, alice.ID}, {"member_add", orders.ID, bob.ID}, {"member_add", payments.ID, alice.ID},
		{"member_remove", payments.ID, alice.ID}, {"member_remove", orders.ID, alice.ID},
	} {
		identityCount(t, db, 1, `SELECT count(*) FROM audit_events e LEFT JOIN member_audit_accounts m ON m.event_id=e.id
			WHERE actor_id=? AND action=? AND target_id=? AND COALESCE(m.account_id,0)=? AND outcome='success'`,
			admin.state.User.ID, event.action, event.target, event.member)
	}
}

func TestIdentityAdminAccessAndValidation(t *testing.T) {
	db, admin := identityFixture(t)
	account := identityTestAccount(t, admin, "普通用户")
	group := identityTestGroup(t, admin, "测试组")
	path := identityMemberPath(group.ID, account.ID)
	guest, member := newBrowser(t, admin.mux), newBrowser(t, admin.mux)
	credentials := map[string]string{"username": account.Username, "password": identityTestPassword}
	identityRequest(t, member, "POST", "/api/auth/login", credentials, 200)
	member.readSession(t)
	identityRequest(t, admin, "PUT", path, struct{}{}, 204)
	validNew := map[string]string{"username": "其他用户", "password": identityTestPassword}
	for _, access := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/api/accounts", nil}, {"GET", "/api/groups", nil},
		{"POST", "/api/accounts", validNew}, {"POST", "/api/groups", map[string]string{"name": "其他组"}},
		{"PUT", identityMemberPath(group.ID, admin.state.User.ID), struct{}{}}, {"DELETE", path, struct{}{}},
	} {
		identityRequest(t, guest, access.method, access.path, access.body, 401)
		identityRequest(t, member, access.method, access.path, access.body, 403)
	}
	for _, invalid := range []struct {
		method, path string
		body         any
		status       int
	}{
		{"POST", "/api/accounts", map[string]any{"username": "其他用户", "password": identityTestPassword, "isAdmin": true}, 400},
		{"POST", "/api/accounts", map[string]string{"username": "带 空格", "password": identityTestPassword}, 400},
		{"POST", "/api/accounts", map[string]string{"username": "其他用户", "password": strings.Repeat("密", 11)}, 400},
		{"POST", "/api/accounts", map[string]string{"username": "其他用户", "password": strings.Repeat("密", 129)}, 400},
		{"POST", "/api/accounts", credentials, 409},
		{"POST", "/api/groups", map[string]string{"name": "　 "}, 400},
		{"POST", "/api/groups", map[string]string{"name": "组\n名称"}, 400},
		{"POST", "/api/groups", map[string]string{"name": strings.Repeat("组", 65)}, 400},
		{"POST", "/api/groups", map[string]string{"name": " " + group.Name + " "}, 409},
		{"PUT", "/api/groups/0/members/1", struct{}{}, 400},
		{"DELETE", "/api/groups/1/members/x", struct{}{}, 400},
		{"PUT", identityMemberPath(999, account.ID), struct{}{}, 404},
		{"DELETE", identityMemberPath(group.ID, 999), struct{}{}, 404},
		{"DELETE", path, map[string]bool{"isAdmin": true}, 400},
	} {
		identityRequest(t, admin, invalid.method, invalid.path, invalid.body, invalid.status)
	}
	if w := admin.request("DELETE", path, "https://other.invalid", struct{}{}); w.Code != 403 {
		t.Fatalf("unexpected origin returned %d", w.Code)
	}
	admin.state.CSRFToken = guest.state.CSRFToken
	identityRequest(t, admin, "DELETE", path, struct{}{}, 403)
	identityCount(t, db, 2, "SELECT count(*) FROM accounts")
	identityCount(t, db, 1, "SELECT count(*) FROM user_groups")
	identityCount(t, db, 1, "SELECT count(*) FROM group_members WHERE group_id=? AND account_id=?", group.ID, account.ID)
	identityCount(t, db, 1, "SELECT count(*) FROM group_members")
}

func TestIdentityAdminConcurrentWrites(t *testing.T) {
	db, admin := identityFixture(t)
	compete := func(n int, method, path string, body any, success, duplicate int) {
		t.Helper()
		start, responses := make(chan struct{}), make(chan int, n)
		for range n {
			browser := &authBrowser{mux: admin.mux, cookies: maps.Clone(admin.cookies), state: admin.state}
			go func() {
				<-start
				responses <- browser.request(method, path, identityTestOrigin, body).Code
			}()
		}
		close(start)
		counts := map[int]int{}
		for range n {
			counts[<-responses]++
		}
		if counts[success] != 1 || counts[duplicate] != n-1 {
			t.Fatalf("concurrent %s %s returned %v", method, path, counts)
		}
	}
	compete(2, "POST", "/api/accounts", map[string]string{"username": "并发账号", "password": identityTestPassword}, 201, 409)
	compete(8, "POST", "/api/groups", map[string]string{"name": "并发组"}, 201, 409)
	var groupID, accountID int64
	if err := db.QueryRow(`SELECT g.id, a.id FROM user_groups g, accounts a WHERE g.name=? AND a.username=?`,
		"并发组", "并发账号").Scan(&groupID, &accountID); err != nil {
		t.Fatal(err)
	}
	path := identityMemberPath(groupID, accountID)
	compete(8, "PUT", path, struct{}{}, 204, 409)
	identityCount(t, db, 1, "SELECT count(*) FROM group_members")
	compete(8, "DELETE", path, struct{}{}, 204, 404)
	identityCount(t, db, 0, "SELECT count(*) FROM group_members")
	for _, action := range []string{"account_create", "group_create", "member_add", "member_remove"} {
		identityCount(t, db, 1, `SELECT count(*) FROM audit_events WHERE action=? AND outcome='success'`, action)
	}
}

func TestIdentityAdminAuditFailureRollsBack(t *testing.T) {
	db, admin := identityFixture(t)
	account := identityTestAccount(t, admin, "成员")
	group := identityTestGroup(t, admin, "已有组")
	present, absent := identityMemberPath(group.ID, account.ID), identityMemberPath(group.ID, admin.state.User.ID)
	identityRequest(t, admin, "PUT", present, struct{}{}, 204)

	_, err := db.Exec(`CREATE TRIGGER reject_identity_audit BEFORE INSERT ON audit_events WHEN NEW.outcome='success'
		BEGIN SELECT RAISE(ABORT, 'test audit failure'); END`)
	if err != nil {
		t.Fatal(err)
	}
	identityRequest(t, admin, "POST", "/api/accounts", map[string]string{"username": "应回滚", "password": identityTestPassword}, 503)
	identityRequest(t, admin, "POST", "/api/groups", map[string]string{"name": "应回滚"}, 503)
	identityRequest(t, admin, "PUT", absent, struct{}{}, 503)
	identityRequest(t, admin, "DELETE", present, struct{}{}, 503)
	identityCount(t, db, 2, "SELECT count(*) FROM accounts")
	identityCount(t, db, 1, "SELECT count(*) FROM user_groups")

	_, err = db.Exec(`DROP TRIGGER reject_identity_audit;
		CREATE TRIGGER reject_member_detail BEFORE INSERT ON member_audit_accounts
		BEGIN SELECT RAISE(ABORT, 'test detail failure'); END`)
	if err != nil {
		t.Fatal(err)
	}
	identityRequest(t, admin, "PUT", absent, struct{}{}, 503)
	identityRequest(t, admin, "DELETE", present, struct{}{}, 503)
	identityCount(t, db, 1, "SELECT count(*) FROM group_members")
	identityCount(t, db, 1, "SELECT count(*) FROM group_members WHERE group_id=? AND account_id=?", group.ID, account.ID)
	identityCount(t, db, 1, `SELECT count(*) FROM audit_events WHERE action IN ('member_add','member_remove') AND outcome='success'`)
	if _, err := db.Exec("DELETE FROM audit_events WHERE action='member_add'"); err != nil {
		t.Fatal(err)
	}
	identityCount(t, db, 0, "SELECT count(*) FROM member_audit_accounts")
}

type identityBodyAfterCheck struct {
	io.Reader
	onRead func()
}

func (b *identityBodyAfterCheck) Read(p []byte) (int, error) {
	if b.onRead != nil {
		b.onRead()
		b.onRead = nil
	}
	return b.Reader.Read(p)
}

func TestIdentityAdminRevocationBeforeCommit(t *testing.T) {
	db, admin := identityFixture(t)
	// 请求已通过管理员入口；在读取正文时注销，使事务内的身份复查成为决定因素。
	body := &identityBodyAfterCheck{Reader: strings.NewReader(`{"name":"已注销的请求"}`), onRead: func() {
		identityRequest(t, admin, "POST", "/api/auth/logout", struct{}{}, 204)
	}}
	r := httptest.NewRequest("POST", identityTestOrigin+"/api/groups", body)
	r.Header.Set("Origin", identityTestOrigin)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-CSRF-Token", admin.state.CSRFToken)
	r.AddCookie(admin.cookies[sessionCookie])
	w := httptest.NewRecorder()
	admin.mux.ServeHTTP(w, r)
	if w.Code != 401 || body.onRead != nil {
		t.Fatalf("in-flight request after logout returned %d", w.Code)
	}
	identityCount(t, db, 0, "SELECT count(*) FROM user_groups")
	identityCount(t, db, 0, `SELECT count(*) FROM audit_events WHERE action='group_create' AND outcome='success'`)
}
