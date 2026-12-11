package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

type authBrowser struct {
	mux     http.Handler
	cookies map[string]*http.Cookie
	state   sessionState
}

func newBrowser(t *testing.T, mux http.Handler) *authBrowser {
	t.Helper()
	b := &authBrowser{mux: mux, cookies: make(map[string]*http.Cookie)}
	b.readSession(t)
	return b
}

func (b *authBrowser) request(method, route, origin string, payload any) *httptest.ResponseRecorder {
	body, _ := json.Marshal(payload)
	r := httptest.NewRequest(method, "https://localhost"+route, bytes.NewReader(body))
	r.Header.Set("Origin", origin)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-CSRF-Token", b.state.CSRFToken)
	for _, cookie := range b.cookies {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	b.mux.ServeHTTP(w, r)
	for _, c := range w.Result().Cookies() {
		if c.MaxAge < 0 {
			delete(b.cookies, c.Name)
		} else {
			b.cookies[c.Name] = c
		}
	}
	return w
}

func (b *authBrowser) readSession(t *testing.T) {
	t.Helper()
	w := b.request("GET", "/api/auth/session", "", nil)
	if w.Code != 200 || json.NewDecoder(w.Body).Decode(&b.state) != nil || b.state.CSRFToken == "" {
		t.Fatal("cannot obtain session state")
	}
}

func authFixture(t *testing.T) (*sql.DB, http.Handler, string) {
	t.Helper()
	db, err := openStore(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	token := base64.StdEncoding.EncodeToString(randomToken())
	mux := http.NewServeMux()
	newAuthService(db, token).register(mux)
	return db, mux, token
}

func bootstrapBody(token string) map[string]string {
	return map[string]string{"username": "管理员", "password": "local test passphrase", "bootstrapToken": token}
}

func TestBootstrapIsAtomicAndSingleUse(t *testing.T) {
	db, mux, token := authFixture(t)
	one, two := newBrowser(t, mux), newBrowser(t, mux)
	body := bootstrapBody(token)
	if w := one.request("POST", "/api/auth/bootstrap", "https://other.invalid", body); w.Code != 403 {
		t.Fatal("accepted a different origin")
	}
	one.state.CSRFToken = two.state.CSRFToken
	if w := one.request("POST", "/api/auth/bootstrap", "https://localhost", body); w.Code != 403 {
		t.Fatal("accepted a CSRF token from another browser")
	}
	one.readSession(t)
	if w := one.request("POST", "/api/auth/bootstrap", "https://localhost", bootstrapBody("invalid")); w.Code != 403 {
		t.Fatal("accepted an invalid setup token")
	}
	results := make(chan int, 2)
	for _, b := range []*authBrowser{one, two} {
		go func() { results <- b.request("POST", "/api/auth/bootstrap", "https://localhost", body).Code }()
	}
	counts := map[int]int{}
	counts[<-results]++
	counts[<-results]++
	var accounts int
	if err := db.QueryRow("SELECT count(*) FROM accounts").Scan(&accounts); err != nil || accounts != 1 || counts[200] != 1 || counts[409] != 1 {
		t.Fatalf("concurrent initialization: accounts=%d status=%v err=%v", accounts, counts, err)
	}
	two.readSession(t)
	if two.state.SetupRequired {
		t.Fatal("bootstrap remained enabled")
	}
}

func TestLocalSessionsLogoutDisableAndExpiry(t *testing.T) {
	db, mux, token := authFixture(t)
	admin := newBrowser(t, mux)
	if w := admin.request("POST", "/api/auth/bootstrap", "https://localhost", bootstrapBody(token)); w.Code != 200 {
		t.Fatalf("setup status %d", w.Code)
	}
	admin.readSession(t)
	cookie := admin.cookies[sessionCookie]
	if cookie == nil || !cookie.Secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode || cookie.Path != "/" {
		t.Fatal("session cookie lacks required attributes")
	}
	if admin.state.User == nil || !admin.state.User.IsAdmin {
		t.Fatal("missing admin session")
	}
	var stored string
	if err := db.QueryRow("SELECT password_hash FROM accounts WHERE id=?", admin.state.User.ID).Scan(&stored); err != nil || !strings.HasPrefix(stored, passwordPrefix) || !verifyPassword(bootstrapBody(token)["password"], stored) {
		t.Fatal("unexpected stored password verifier")
	}
	if w := admin.request("POST", "/api/accounts/"+strconv.FormatInt(admin.state.User.ID, 10)+"/disable", "https://localhost", struct{}{}); w.Code != 409 {
		t.Fatal("last enabled administrator could be disabled")
	}
	credentials := map[string]string{"username": "开发成员", "password": "another test passphrase"}
	res, err := db.Exec("INSERT INTO accounts(username,password_hash,is_admin) VALUES(?,?,0)", credentials["username"], newPasswordHash(credentials["password"]))
	if err != nil {
		t.Fatal(err)
	}
	memberID, _ := res.LastInsertId()
	member, second := newBrowser(t, mux), newBrowser(t, mux)
	for _, b := range []*authBrowser{member, second} {
		if w := b.request("POST", "/api/auth/login", "https://localhost", credentials); w.Code != 200 {
			t.Fatalf("login status %d", w.Code)
		}
		b.readSession(t)
	}
	disable := "/api/accounts/" + strconv.FormatInt(memberID, 10) + "/disable"
	if w := member.request("POST", disable, "https://localhost", struct{}{}); w.Code != 403 {
		t.Fatal("group member could disable an account")
	}
	if w := admin.request("POST", disable, "https://localhost", struct{}{}); w.Code != 204 {
		t.Fatalf("disable status %d", w.Code)
	}
	for _, b := range []*authBrowser{member, second} {
		b.readSession(t)
		if b.state.User != nil {
			t.Fatal("disabled account kept a session")
		}
	}
	if w := member.request("POST", "/api/auth/login", "https://localhost", credentials); w.Code != 401 {
		t.Fatal("disabled account logged in")
	}
	if _, err := db.Exec("UPDATE accounts SET enabled=1 WHERE id=?", memberID); err != nil {
		t.Fatal(err)
	}
	member.readSession(t)
	if member.state.User != nil {
		t.Fatal("re-enabled account revived a revoked session")
	}
	if w := admin.request("POST", "/api/auth/logout", "https://localhost", struct{}{}); w.Code != 204 {
		t.Fatalf("logout status %d", w.Code)
	}
	admin.cookies[sessionCookie] = cookie
	admin.readSession(t)
	if admin.state.User != nil {
		t.Fatal("logged-out session accepted again")
	}
	if w := member.request("POST", "/api/auth/login", "https://localhost", credentials); w.Code != 200 {
		t.Fatalf("new login status %d", w.Code)
	}
	if _, err := db.Exec("UPDATE auth_sessions SET expires_at=0"); err != nil {
		t.Fatal(err)
	}
	member.readSession(t)
	if member.state.User != nil {
		t.Fatal("expired session remained active")
	}
}

func TestFailedBootstrapAuditPreservesSetupEligibility(t *testing.T) {
	db, mux, token := authFixture(t)
	b := newBrowser(t, mux)
	_, err := db.Exec(`CREATE TRIGGER simulate_full_audit BEFORE INSERT ON audit_events
		BEGIN SELECT RAISE(ABORT, 'audit unavailable'); END`)
	if err != nil {
		t.Fatal(err)
	}
	w := b.request("POST", "/api/auth/bootstrap", "https://localhost", bootstrapBody(token))
	if w.Code != 503 || strings.Contains(w.Body.String(), "audit unavailable") || b.cookies[sessionCookie] != nil {
		t.Fatal("failed audit leaked details or authenticated the client")
	}
	b.readSession(t)
	if !b.state.SetupRequired || b.state.User != nil {
		t.Fatal("failed initialization consumed bootstrap eligibility")
	}
	if _, err := db.Exec("DROP TRIGGER simulate_full_audit"); err != nil {
		t.Fatal(err)
	}
	if w := b.request("POST", "/api/auth/bootstrap", "https://localhost", bootstrapBody(token)); w.Code != 200 {
		t.Fatalf("retry after audit recovery returned %d", w.Code)
	}
}

func TestMigrationPreservesExistingInstallation(t *testing.T) {
	dir := t.TempDir()
	first, err := sql.Open("sqlite", filepath.Join(dir, "kubeatlas.db"))
	if err != nil {
		t.Fatal(err)
	}
	const stamp = "2025-01-01T00:00:00Z"
	_, err = first.Exec(`CREATE TABLE platform_instance(id INTEGER PRIMARY KEY, initialized_at TEXT NOT NULL);
		INSERT INTO platform_instance VALUES(1, '2025-01-01T00:00:00Z'); PRAGMA user_version=1`)
	first.Close()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	db, err := openStore(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	initialized, err := readInitialization(ctx, db)
	if err != nil || initialized != stamp {
		t.Fatal("migration modified the original installation")
	}
	if needed, err := needsBootstrap(ctx, db); err != nil || !needed {
		t.Fatal("migrated instance did not expose first-time setup")
	}
}
