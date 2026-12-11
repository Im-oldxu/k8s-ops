package main

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func TestStoreReopenPreservesCommittedInitialization(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "数据 #01%")
	ctx := context.Background()
	db, err := openStore(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for pragma, want := range map[string]string{"journal_mode": "wal", "foreign_keys": "1", "synchronous": "2"} {
		var got string
		if err := db.QueryRow("PRAGMA " + pragma).Scan(&got); err != nil || got != want {
			t.Fatalf("PRAGMA %s = %q, want %q (err=%v)", pragma, got, want, err)
		}
	}
	const saved = "2025-06-15T10:30:00Z"
	if _, err := db.Exec("UPDATE platform_instance SET initialized_at = ? WHERE id = 1", saved); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := openStore(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got, err := readInitialization(ctx, reopened)
	if err != nil || got != saved {
		t.Fatalf("reopen = %q, want %q (err=%v)", got, saved, err)
	}
}

func TestInspectionMigrationPreservesV4AuditAndGrants(t *testing.T) {
	dir := t.TempDir()
	legacy, err := sql.Open("sqlite", filepath.Join(dir, "kubeatlas.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	securityV4 := strings.Replace(securitySchema, ", 'secret_reveal', 'alert_ack'", "", 1)
	if _, err = legacy.Exec(`PRAGMA foreign_keys=ON;
		CREATE TABLE platform_instance(id INTEGER PRIMARY KEY, initialized_at TEXT);
		INSERT INTO platform_instance VALUES(1,'2026-01-02T00:00:00Z');` +
		authSchema + securityV4 + identityAdminSchema + clusterSchema + groupScopeSchema + `
		INSERT INTO accounts VALUES(7,'迁移账号','test',1,1);
		INSERT INTO user_groups VALUES(31,'开发组'); INSERT INTO group_members VALUES(31,7);
		INSERT INTO audit_events VALUES(82,7,'member_add',31,'success',1000000000);
		INSERT INTO member_audit_accounts VALUES(82,7);
		INSERT INTO clusters (` + clusterColumns + `) VALUES(20,'开发集群','https://dev.test','connected','','','','',2,'dev',1);
		INSERT INTO group_scopes VALUES(42,31,20,'orders',1);
		PRAGMA user_version=4;`); err != nil {
		t.Fatal(err)
	}
	if err = legacy.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := openStore(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	identityCount(t, db, currentSchemaVersion, "PRAGMA user_version")
	identityCount(t, db, 0, "SELECT count(*) FROM pragma_foreign_key_check")
	identityCount(t, db, 1, `SELECT count(*) FROM member_audit_accounts m JOIN audit_events a ON a.id=m.event_id
		JOIN group_members g ON g.account_id=m.account_id AND g.group_id=a.target_id
		JOIN group_scopes s ON s.group_id=g.group_id WHERE a.id=82 AND s.id=42 AND s.namespace='orders' AND s.active=1`)
	if err := recordAudit(t.Context(), db, 7, "secret_reveal", 20, "success"); err != nil {
		t.Fatal(err)
	}
}

func TestStoreRejectsUnsupportedOrIncompleteSchema(t *testing.T) {
	for name, change := range map[string]string{
		"newer_version": "PRAGMA user_version = 999",
		"missing_row":   "DELETE FROM platform_instance",
		"invalid_time":  "UPDATE platform_instance SET initialized_at = 'invalid'",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			ctx := context.Background()
			db, err := openStore(ctx, dir)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(change); err != nil {
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			if reopened, err := openStore(ctx, dir); err == nil {
				reopened.Close()
				t.Fatal("expected startup to reject the existing database")
			}
		})
	}
}
