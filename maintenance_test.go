package main

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type offlineFixture struct {
	dir, out string
	key      []byte
}

func fixtureExec(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

func newOfflineFixture(t *testing.T) offlineFixture {
	t.Helper()
	root := t.TempDir()
	f := offlineFixture{filepath.Join(root, "原始 #1%"), filepath.Join(root, "备份"), securityTestKey(t)}
	release, err := acquireRuntimeData(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	db, err := openStore(t.Context(), f.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	v := bindTestVault(t, db, f.key)
	fixtureExec(t, db, `INSERT INTO accounts VALUES(7,'operator','unused',1,1);
		UPDATE auth_bootstrap SET completed_at=1;
		INSERT INTO auth_sessions VALUES(zeroblob(32),7,4102444800);
		INSERT INTO user_groups VALUES(8,'ops'); INSERT INTO group_members VALUES(8,7);
		INSERT INTO clusters(`+clusterColumns+`) VALUES(11,'dev','https://dev.test','connected','','','','',2,'dev-uid',1);
		INSERT INTO group_scopes VALUES(21,8,11,'',1),(22,8,11,'orders',1),(23,8,11,'removed',0);
		INSERT INTO release_batches VALUES(1,7,'old-request',zeroblob(32),1);
		INSERT INTO release_targets VALUES(1,11,'orders');`)
	if err := v.put(t.Context(), db, clusterCredential, 11, []byte(`{"token":"isolated-test","ca":"test-ca"}`), time.Time{}); err != nil {
		t.Fatal(err)
	}
	for i, status := range []string{"pending", "sending", "uncertain", "submitted"} {
		id := i + 1
		name := fmt.Sprintf("config-%d", id)
		fixtureExec(t, db, `INSERT INTO release_items(id,batch_id,cluster_id,ordinal,api_version,kind,name,namespace,mode,status,marker,history,next_check_ns)
			VALUES(?,1,11,?,'v1','ConfigMap',?,'orders','apply',?,?,x'7b7d',?)`, id, i, name, status, "marker-"+name, sql.NullInt64{Int64: 1, Valid: i < 3})
		if id == 4 {
			break
		}
		item := releaseItem{ClusterID: 11, Kind: "ConfigMap", APIVersion: "v1", Namespace: "orders", Name: name, Mode: "apply",
			Manifest: map[string]any{"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]any{"name": name, "namespace": "orders"}}}
		content, err := json.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		expires := time.Now().Add(time.Hour)
		if id == 3 {
			expires = time.Now().Add(-time.Minute)
		}
		if err := v.put(t.Context(), db, temporaryManifest, int64(id), content, expires); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func checkedBackup(t *testing.T, f offlineFixture) recoveryResult {
	t.Helper()
	result, err := makeOfflineBackup(t.Context(), f.dir, f.out, f.key, false, false)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestMaintenanceIsolatedRecoveryAndReadOnlyWorker(t *testing.T) {
	ctx := t.Context()
	f := newOfflineFixture(t)
	before := testFileHash(t, filepath.Join(f.dir, databaseFile))
	backup := checkedBackup(t, f)
	original := backup.Record.Verified
	if original.Schema != 6 || original.KeyVersion != 1 || original.Permissions.WholeCluster != 1 || original.Permissions.Namespace != 1 ||
		original.Permissions.Revoked != 1 || original.Permissions.Memberships != 1 || original.Credentials != 1 || original.Manifests != 3 ||
		original.Releases != (releaseInventory{Pending: 1, Sending: 1, Uncertain: 1, Batches: 1, Scheduled: 3}) {
		t.Fatalf("source inventory %+v", original)
	}
	recovered, err := restoreOffline(ctx, backup.Path, t.TempDir(), f.key)
	if err != nil {
		t.Fatal(err)
	}
	if unlock, err := acquireRuntimeData(recovered.Path); err == nil {
		unlock()
		t.Fatal("unreviewed service was allowed to start")
	}
	if _, err := approveRestore(ctx, recovered.Path, strings.Repeat("0", 64), f.key); err == nil {
		t.Fatal("accepted a different review digest")
	}
	frozen := recovered.Record.Verified
	if frozen.Permissions != original.Permissions || frozen.Sessions != 0 || frozen.CredentialSHA256 != original.CredentialSHA256 || frozen.Manifests != 2 ||
		frozen.Releases != (releaseInventory{Uncertain: 3, Batches: 1}) {
		t.Fatalf("isolated inventory %+v", frozen)
	}
	active, err := approveRestore(ctx, recovered.Path, recovered.Record.SHA256, f.key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = approveRestore(ctx, recovered.Path, recovered.Record.SHA256, f.key); err == nil {
		t.Fatal("approved directory was overwritten")
	}
	if before != testFileHash(t, filepath.Join(f.dir, databaseFile)) || backup.Record.SHA256 != testFileHash(t, filepath.Join(backup.Path, snapshotFile)) {
		t.Fatal("operation changed original data or backup")
	}
	release, err := acquireRuntimeData(active.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	db, err := openStore(ctx, active.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	v := bindTestVault(t, db, f.key)
	credential, err := v.get(ctx, db, clusterCredential, 11)
	if err != nil || !bytes.Contains(credential, []byte("isolated-test")) {
		t.Fatal("original cluster credential unavailable")
	}
	identityCount(t, db, 4, `SELECT count(*) FROM release_items WHERE marker='marker-'||name AND history=x'7b7d'`)
	identityCount(t, db, 2, `SELECT count(*) FROM release_items WHERE status='uncertain' AND next_check_ns IS NOT NULL`)
	identityCount(t, db, 0, `SELECT count(*) FROM auth_sessions`)
	identityCount(t, db, 1, `SELECT count(*) FROM release_items WHERE status='submitted' AND next_check_ns IS NULL`)
	// 执行生产 worker 的实际选项、鉴权和网络调用路径，统计所有发往目标的动词。
	gets := map[string]int{}
	client := obsTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("restored worker sent %s %s", r.Method, r.URL.Path)
		}
		gets[r.URL.Path]++
		switch r.URL.Path {
		case kubeSystemPath:
			fmt.Fprint(w, `{"apiVersion":"v1","kind":"Namespace","metadata":{"name":"kube-system","uid":"dev-uid"}}`)
		case "/api/v1":
			fmt.Fprint(w, `{"apiVersion":"v1","kind":"APIResourceList","groupVersion":"v1","resources":[{"name":"configmaps","kind":"ConfigMap","namespaced":true,"verbs":["get","patch","create"]}]}`)
		default:
			http.NotFound(w, r)
		}
	})
	inspection := newInspection(ctx, newAuthService(db, ""))
	defer inspection.close()
	inspection.clusters[11] = &inspectionCluster{client: client, identity: "dev-uid"}
	s := newReleaseService(inspection, v, 0)
	for range 3 {
		if err := s.processNext(ctx, 11); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"config-1", "config-2"} {
		if gets["/api/v1/namespaces/orders/configmaps/"+name] != 1 {
			t.Fatalf("expected one read-only reconciliation per eligible item, got %v", gets)
		}
	}
	identityCount(t, db, 3, `SELECT count(*) FROM release_items WHERE status='uncertain'`)
}

func testFileHash(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func TestMaintenanceRefusalsAndNoOverwrite(t *testing.T) {
	ctx := t.Context()
	f := newOfflineFixture(t)
	unlock, err := acquireRuntimeData(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := makeOfflineBackup(ctx, f.dir, f.out, f.key, false, false); err == nil {
		t.Fatal("copied a running service")
	}
	if other, err := acquireRuntimeData(f.dir); err == nil {
		other()
		t.Fatal("second writer obtained lock")
	}
	unlock()
	if _, err := makeOfflineBackup(ctx, f.dir, f.out, f.key, false, true); err == nil {
		t.Fatal("upgraded with in-flight work")
	}
	if _, err := makeOfflineBackup(ctx, f.dir, filepath.Join(f.dir, "nested"), f.key, false, false); err == nil {
		t.Fatal("wrote backup inside source")
	}
	if _, err := makeOfflineBackup(ctx, f.dir, f.out, securityTestKey(t), false, false); err == nil {
		t.Fatal("backed up with wrong key")
	}
	a, b := checkedBackup(t, f), checkedBackup(t, f)
	if a.Path == b.Path {
		t.Fatal("two backups reused one directory")
	}
	target := t.TempDir()
	if _, err := restoreOffline(ctx, a.Path, target, securityTestKey(t)); err == nil {
		t.Fatal("restored with wrong key")
	}
	bad, err := os.OpenFile(filepath.Join(a.Path, snapshotFile), os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = bad.WriteAt([]byte{0x7f}, 0); err != nil {
		t.Fatal(err)
	}
	bad.Close()
	if _, err := restoreOffline(ctx, a.Path, target, f.key); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("modified snapshot accepted or wrong error: %v", err)
	}
	if entries, err := os.ReadDir(target); err != nil || len(entries) != 0 {
		t.Fatal("partial restore exposed")
	}
	restored, err := restoreOffline(ctx, b.Path, target, f.key)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(restored.Path, isolatedFile+"-wal"), []byte("foreign"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := approveRestore(ctx, restored.Path, restored.Record.SHA256, f.key); err == nil {
		t.Fatal("promoted with sidecar")
	}
}

func TestMaintenanceLegacyMigrationAndValidation(t *testing.T) {
	for _, tc := range []struct {
		name, change string
		valid        bool
	}{
		{"v5_to_v6", `DROP TABLE release_dependencies; DROP TABLE release_items; DROP TABLE release_targets; DROP TABLE release_batches; PRAGMA user_version=5`, true},
		{"future", `PRAGMA user_version=7`, false},
		{"wrong_schema", `PRAGMA user_version=5`, false},
		{"invalid_scope", `UPDATE group_scopes SET namespace='Bad.Scope' WHERE id=22`, false},
		{"bad_ciphertext", `UPDATE vault_records SET sealed=zeroblob(length(sealed)) WHERE purpose='cluster_credential'`, false},
		{"missing_credential", `DELETE FROM vault_records WHERE purpose='cluster_credential'`, false},
		{"foreign_key", `PRAGMA foreign_keys=OFF; DELETE FROM user_groups WHERE id=8`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newOfflineFixture(t)
			db, err := maintenanceDB(filepath.Join(f.dir, databaseFile), "rw", false)
			if err != nil {
				t.Fatal(err)
			}
			fixtureExec(t, db, tc.change)
			db.Close()
			backup, err := makeOfflineBackup(t.Context(), f.dir, f.out, f.key, false, false)
			if !tc.valid {
				if err == nil {
					t.Fatal("invalid source accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			recovered, err := restoreOffline(t.Context(), backup.Path, t.TempDir(), f.key)
			if err != nil || recovered.Record.Source.Schema != 5 || recovered.Record.Verified.Schema != 6 {
				t.Fatalf("migration %+v, %v", recovered.Record, err)
			}
		})
	}
}

func TestMaintenanceCLIAndCommittedWAL(t *testing.T) {
	f := newOfflineFixture(t)
	keyFile := filepath.Join(t.TempDir(), "master.key")
	if err := os.WriteFile(keyFile, []byte(base64.StdEncoding.EncodeToString(f.key)), 0600); err != nil {
		t.Fatal(err)
	}
	// 模拟崩溃后尚未 checkpoint 的数据库+WAL。只在临时测试目录复制这一对文件。
	db, err := openStore(t.Context(), f.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	fixtureExec(t, db, `PRAGMA wal_autocheckpoint=0; INSERT INTO user_groups VALUES(91,'WAL-only')`)
	crash := filepath.Join(t.TempDir(), "crash")
	if err = os.Mkdir(crash, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{databaseFile, databaseFile + "-wal"} {
		contents, err := os.ReadFile(filepath.Join(f.dir, name))
		if err != nil || len(contents) == 0 {
			t.Fatal("missing WAL fixture", name, err)
		}
		if err := os.WriteFile(filepath.Join(crash, name), contents, 0600); err != nil {
			t.Fatal(err)
		}
	}
	wal := testFileHash(t, filepath.Join(crash, databaseFile+"-wal"))
	args := []string{"maintenance", "backup", "-master-key-file", keyFile, "-data-dir", crash, "-out", f.out}
	if handled, err := handleMaintenance(args); !handled || err == nil {
		t.Fatal("legacy process needs manual stop confirmation")
	}
	if handled, err := handleMaintenance(append(args, "-legacy-offline")); !handled || err != nil {
		t.Fatal("CLI failed to create offline backup", err)
	}
	entries, err := os.ReadDir(f.out)
	if err != nil || len(entries) != 1 {
		t.Fatal("missing CLI output", err)
	}
	backup, err := readReceipt(filepath.Join(f.out, entries[0].Name()), backupReceipt, "backup", f.key)
	if err != nil || backup.Verified.Permissions.Groups != 2 || wal != testFileHash(t, filepath.Join(crash, databaseFile+"-wal")) {
		t.Fatal("lost committed WAL data or changed source WAL", err)
	}
	if handled, err := handleMaintenance([]string{"-listen", ":8443"}); handled || err != nil {
		t.Fatal("ordinary service flags intercepted")
	}
}

func TestMaintenanceRejectsIncompleteCandidateQueue(t *testing.T) {
	f := newOfflineFixture(t)
	db, err := maintenanceDB(filepath.Join(f.dir, databaseFile), "rw", false)
	if err != nil {
		t.Fatal(err)
	}
	fixtureExec(t, db, `ALTER TABLE release_items DROP COLUMN prior_uid`)
	db.Close()
	backup := checkedBackup(t, f)
	out := t.TempDir()
	if _, err = restoreOffline(t.Context(), backup.Path, out, f.key); err == nil {
		t.Fatal("candidate accepted an unusable queue")
	}
	entries, err := os.ReadDir(out)
	if err != nil || len(entries) != 0 {
		t.Fatal("partial candidate exposed", err)
	}
}
