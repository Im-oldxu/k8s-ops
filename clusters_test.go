package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func clusterFixture(t *testing.T) (*clusterRegistry, *authBrowser, http.Handler) {
	t.Helper()
	db, err := openStore(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	token := "fixture bootstrap token"
	auth := newAuthService(db, token)
	registry := newClusterRegistry(auth, bindTestVault(t, db, securityTestKey(t)), clusterNetwork{})
	t.Cleanup(registry.close)
	registry.connect = func(_ context.Context, _ string, secret connectionSecret) (*clusterClient, clusterCheck) {
		token := secret.Token
		if strings.HasPrefix(token, "reject") {
			return nil, clusterCheck{Message: "连接验证失败"}
		}
		identity := "first-cluster"
		if token == "different-cluster" {
			identity = "another-cluster"
		}
		return new(clusterClient), clusterCheck{Ready: true, Identity: identity, Version: "v1.37.0"}
	}
	mux := http.NewServeMux()
	auth.register(mux)
	registry.register(mux)
	admin := newBrowser(t, mux)
	if w := admin.request("POST", "/api/auth/bootstrap", "https://localhost", bootstrapBody(token)); w.Code != 200 {
		t.Fatal("could not create isolated administrator", w.Code)
	}
	admin.readSession(t)
	return registry, admin, mux
}

func TestClusterRegistrationRetryAndRotation(t *testing.T) {
	s, admin, mux := clusterFixture(t)
	const origin = "https://localhost"
	body := map[string]any{"name": "测试集群", "endpoint": "https://10.2.0.1:6443", "token": "reject-initial", "ca": "test CA"}
	guest := newBrowser(t, mux)
	if w := guest.request("GET", "/api/clusters", "", nil); w.Code != 401 {
		t.Fatal("anonymous inventory status", w.Code)
	}
	if _, err := s.auth.db.Exec(`INSERT INTO accounts(username,password_hash,is_admin) VALUES(?,?,0)`, "local-member", newPasswordHash("local member passphrase")); err != nil {
		t.Fatal(err)
	}
	if w := guest.request("POST", "/api/auth/login", origin, map[string]string{"username": "local-member", "password": "local member passphrase"}); w.Code != 200 {
		t.Fatal("member login status", w.Code)
	}
	guest.readSession(t)
	for _, method := range []string{"GET", "POST"} {
		if w := guest.request(method, "/api/clusters", origin, body); w.Code != 403 {
			t.Fatal("member inventory status", w.Code)
		}
	}
	if w := admin.request("POST", "/api/clusters", "https://other.invalid", body); w.Code != 403 {
		t.Fatal("missing origin enforcement")
	}
	result := admin.request("POST", "/api/clusters", origin, body)
	var pending clusterRecord
	if result.Code != 201 || json.Unmarshal(result.Body.Bytes(), &pending) != nil || pending.Status != "pending" || pending.Revision != 1 {
		t.Fatal("failed verification did not create a pending item", result.Code)
	}
	var records int
	if err := s.auth.db.QueryRow(`SELECT count(*) FROM vault_records`).Scan(&records); err != nil || records != 0 {
		t.Fatal("unverified credential stored")
	}
	base := "/api/clusters/" + strconv.FormatInt(pending.ID, 10)
	update := map[string]any{"revision": 1, "token": "accepted-first-secret", "ca": "private-fixture-CA", "endpoint": "https://10.2.0.2:6443"}
	result = admin.request("PUT", base+"/credentials", origin, update)
	var connected clusterRecord
	if result.Code != 200 || json.Unmarshal(result.Body.Bytes(), &connected) != nil || connected.ID != pending.ID ||
		connected.Status != "connected" || connected.Revision != 2 || connected.Metrics != "" || connected.Endpoint != update["endpoint"] {
		t.Fatal("credential correction did not activate the same item", result.Code)
	}
	delete(update, "endpoint")
	update["revision"], update["token"] = 2, "reject-new"
	if w := admin.request("PUT", base+"/credentials", origin, update); w.Code != 422 {
		t.Fatal("bad rotation status", w.Code)
	}
	update["token"] = "different-cluster"
	if w := admin.request("PUT", base+"/credentials", origin, update); w.Code != 409 {
		t.Fatal("different cluster identity accepted", w.Code)
	}
	update["token"] = "accepted-second-secret"
	if w := admin.request("PUT", base+"/credentials", origin, update); w.Code != 200 {
		t.Fatal("rotation status", w.Code)
	}
	if w := admin.request("PUT", base+"/credentials", origin, update); w.Code != 409 {
		t.Fatal("stale rotation accepted")
	}
	var sealed []byte
	if err := s.auth.db.QueryRow(`SELECT sealed FROM vault_records WHERE record_id=?`, connected.ID).Scan(&sealed); err != nil ||
		bytes.Contains(sealed, []byte("accepted-")) || bytes.Contains(sealed, []byte("private-fixture")) {
		t.Fatal("credential was not stored as ciphertext")
	}
	var persisted connectionSecret
	plain, err := s.vault.get(t.Context(), s.auth.db, clusterCredential, connected.ID)
	if err != nil || json.Unmarshal(plain, &persisted) != nil || persisted.Token != update["token"] {
		t.Fatal("accepted credential was not recoverable")
	}
	if w := admin.request("GET", "/api/clusters", "", nil); w.Code != 200 ||
		strings.Contains(w.Body.String(), "private-fixture") || strings.Contains(w.Body.String(), "accepted-") {
		t.Fatal("inventory included private inputs")
	}
	// 新进程没有上次验证的客户端，应能使用数据库中的当前凭据重新连接。
	restarted := newClusterRegistry(s.auth, s.vault, clusterNetwork{})
	defer restarted.close()
	restarted.connect = func(ctx context.Context, endpoint string, secret connectionSecret) (*clusterClient, clusterCheck) {
		if secret != persisted {
			t.Fatal("recheck received obsolete credentials")
		}
		return s.connect(ctx, endpoint, secret)
	}
	fresh := http.NewServeMux()
	restarted.register(fresh)
	admin.mux = fresh
	if w := admin.request("POST", base+"/check", origin, map[string]int{"revision": 3}); w.Code != 200 {
		t.Fatal("saved credential recheck status", w.Code)
	}
	var credentialVersion int
	if err := s.auth.db.QueryRow(`SELECT credential_version FROM clusters WHERE id=?`, pending.ID).Scan(&credentialVersion); err != nil || credentialVersion != 2 {
		t.Fatal("recheck rewrote the credential version")
	}
}

func TestClusterRevokedDuringProbeAndAuditFailure(t *testing.T) {
	s, admin, _ := clusterFixture(t)
	body := map[string]string{"name": "事务测试", "endpoint": "https://10.2.0.5", "token": "fixture-token", "ca": "fixture CA"}
	if _, err := s.auth.db.Exec(`CREATE TRIGGER fail_registration BEFORE INSERT ON audit_events
		WHEN NEW.action='cluster_add' BEGIN SELECT RAISE(ABORT,'test rollback'); END`); err != nil {
		t.Fatal(err)
	}
	if w := admin.request("POST", "/api/clusters", "https://localhost", body); w.Code != 503 {
		t.Fatal("audit write failure was accepted", w.Code)
	}
	if _, err := s.auth.db.Exec(`DROP TRIGGER fail_registration`); err != nil {
		t.Fatal(err)
	}
	connect := s.connect
	s.connect = func(ctx context.Context, ep string, secret connectionSecret) (*clusterClient, clusterCheck) {
		if _, err := s.auth.db.ExecContext(ctx, `DELETE FROM auth_sessions`); err != nil {
			t.Fatal(err)
		}
		return connect(ctx, ep, secret)
	}
	if w := admin.request("POST", "/api/clusters", "https://localhost", body); w.Code != 401 {
		t.Fatal("session revoked during verification still committed", w.Code)
	}
	var count int
	if err := s.auth.db.QueryRow(`SELECT (SELECT COUNT(*) FROM clusters)+(SELECT COUNT(*) FROM vault_records)`).Scan(&count); err != nil || count != 0 {
		t.Fatal("rejected changes left partial records")
	}
}

func TestManagementMigrationPreservesV2(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "kubeatlas.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE platform_instance(id INTEGER PRIMARY KEY, initialized_at TEXT NOT NULL);
		INSERT INTO platform_instance VALUES(1,'2025-06-15T10:30:00Z');` + authSchema + securitySchema + `
		INSERT INTO accounts VALUES(9,'保留账号','old-hash',1,1);
		INSERT INTO audit_events VALUES(17,9,'login',9,'success',1700000000);
		UPDATE auth_bootstrap SET completed_at=1 WHERE id=1; PRAGMA user_version=2;`); err != nil {
		t.Fatal(err)
	}
	key := securityTestKey(t)
	store := bindTestVault(t, db, key)
	if err := store.put(ctx, db, temporaryManifest, 15, []byte("fixture"), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	db.Close()
	upgraded, err := openStore(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	var count int
	if err := upgraded.QueryRow(`SELECT COUNT(*) FROM accounts a JOIN audit_events e ON a.id=e.actor_id
		WHERE e.id=17 AND a.username='保留账号' AND e.occurred_at_ns=1700000000`).Scan(&count); err != nil || count != 1 {
		t.Fatal("existing actor or audit event lost during migration")
	}
	if required, err := needsBootstrap(ctx, upgraded); err != nil || required {
		t.Fatal("migration reset administrator setup")
	}
	plain, err := bindTestVault(t, upgraded, key).get(ctx, upgraded, temporaryManifest, 15)
	if err != nil || string(plain) != "fixture" {
		t.Fatal("migration invalidated the vault binding")
	}
}
