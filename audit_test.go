package main

import (
	"bytes"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAuditStoresOnlyAllowedMetadata(t *testing.T) {
	db, _ := newSecurityTestDB(t)
	ctx := t.Context()
	const privateInput = "synthetic-private-username-and-request-text"
	for _, event := range []struct {
		actor   int64
		action  string
		target  int64
		outcome string
	}{
		{0, privateInput, 0, "denied"},
		{0, "login", 0, privateInput},
		{-1, "login", 0, "denied"},
		{0, "login", -1, "denied"},
	} {
		err := recordAudit(ctx, db, event.actor, event.action, event.target, event.outcome)
		if err == nil || strings.Contains(err.Error(), privateInput) {
			t.Fatal("invalid audit metadata was accepted or echoed")
		}
	}
	before := time.Now().UnixNano()
	events := []struct {
		actor   int64
		action  string
		target  int64
		outcome string
	}{
		{0, "bootstrap", 7, "success"},
		{0, "login", 0, "denied"},
		{7, "logout", 7, "success"},
		{7, "disable", 12, "success"},
	}
	for _, event := range events {
		if err := recordAudit(ctx, db, event.actor, event.action, event.target, event.outcome); err != nil {
			t.Fatal(err)
		}
	}
	after := time.Now().UnixNano()
	rows, err := db.Query(`SELECT * FROM audit_events ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil || !slices.Equal(columns, []string{"id", "actor_id", "action", "target_id", "outcome", "occurred_at_ns"}) {
		t.Fatalf("unexpected audit columns %v, %v", columns, err)
	}
	for i, event := range events {
		if !rows.Next() {
			t.Fatal("audit event missing")
		}
		var id, actor, target, occurredAt int64
		var action, outcome string
		if err := rows.Scan(&id, &actor, &action, &target, &outcome, &occurredAt); err != nil {
			t.Fatal(err)
		}
		if id != int64(i+1) || actor != event.actor || action != event.action || target != event.target ||
			outcome != event.outcome || occurredAt < before || occurredAt > after {
			t.Fatalf("wrong stored metadata for event %d", i)
		}
	}
	if rows.Next() || rows.Err() != nil {
		t.Fatalf("unexpected audit rows: %v", rows.Err())
	}
	// 即使绕过 Go 入口，数据库也只接受白名单动作和结果。
	for _, fields := range [][2]string{{privateInput, "denied"}, {"login", privateInput}} {
		if _, err := db.Exec(`INSERT INTO audit_events (actor_id, action, target_id, outcome, occurred_at_ns)
			VALUES (0, ?, 0, ?, ?)`, fields[0], fields[1], before); err == nil {
			t.Fatal("database accepted unrestricted audit text")
		}
	}
}

func TestAuditAndManifestShareBusinessTransaction(t *testing.T) {
	db, _ := newSecurityTestDB(t)
	ctx := t.Context()
	v := bindTestVault(t, db, securityTestKey(t))
	for _, commit := range []bool{false, true} {
		func() {
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if err := v.put(ctx, tx, temporaryManifest, 12, []byte("fixture"), time.Now().Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
			if err := recordAudit(ctx, tx, 7, "disable", 12, "success"); err != nil {
				t.Fatal(err)
			}
			if commit {
				if err := tx.Commit(); err != nil {
					t.Fatal(err)
				}
			}
		}()
		var records, events int
		err := db.QueryRow(`SELECT (SELECT COUNT(*) FROM vault_records), (SELECT COUNT(*) FROM audit_events)`).Scan(&records, &events)
		want := 0
		if commit {
			want = 1
		}
		if err != nil || records != want || events != want {
			t.Fatalf("commit=%v: records=%d, events=%d, err=%v", commit, records, events, err)
		}
	}
}

func TestPruneSecurityDataRetentionBoundaries(t *testing.T) {
	db, _ := newSecurityTestDB(t)
	ctx := t.Context()
	v := bindTestVault(t, db, securityTestKey(t))
	now := time.Now().UTC()
	retention := 3 * time.Hour
	cutoff := now.Add(-retention)
	for i, stamp := range []time.Time{cutoff.Add(-time.Nanosecond), cutoff, cutoff.Add(time.Nanosecond), now} {
		if _, err := db.Exec(`INSERT INTO audit_events (actor_id, action, target_id, outcome, occurred_at_ns)
			VALUES (0, 'login', ?, 'denied', ?)`, i+1, stamp.UnixNano()); err != nil {
			t.Fatal(err)
		}
	}
	for i, expiry := range []time.Time{now.Add(-time.Nanosecond), now, now.Add(time.Nanosecond)} {
		if err := v.put(ctx, db, temporaryManifest, int64(i+1), []byte("fixture"), expiry); err != nil {
			t.Fatal(err)
		}
	}
	if err := v.put(ctx, db, clusterCredential, 1, []byte("persistent fixture"), time.Time{}); err != nil {
		t.Fatal(err)
	}
	checkIDs := func(wantManifests, wantEvents string) {
		t.Helper()
		var manifests, events string
		err := db.QueryRow(`SELECT
			(SELECT group_concat(record_id, ',' ORDER BY record_id) FROM vault_records WHERE purpose = 'temporary_manifest'),
			(SELECT group_concat(target_id, ',' ORDER BY target_id) FROM audit_events)`).Scan(&manifests, &events)
		if err != nil || manifests != wantManifests || events != wantEvents {
			t.Fatalf("retained manifest IDs %q, event targets %q, err=%v", manifests, events, err)
		}
	}
	if err := pruneSecurityData(ctx, db, now, -time.Second); err == nil {
		t.Fatal("accepted negative retention")
	}
	checkIDs("1,2,3", "1,2,3,4")
	if err := pruneSecurityData(ctx, db, now, 0); err != nil {
		t.Fatal(err)
	}
	checkIDs("3", "1,2,3,4")
	for range 2 {
		if err := pruneSecurityData(ctx, db, now, retention); err != nil {
			t.Fatal(err)
		}
		checkIDs("3", "2,3,4")
	}
	if got, err := v.get(ctx, db, clusterCredential, 1); err != nil || !bytes.Equal(got, []byte("persistent fixture")) {
		t.Fatal("pruning removed an unrelated credential")
	}
}

func TestPruneSecurityDataRollsBackOnFailure(t *testing.T) {
	db, _ := newSecurityTestDB(t)
	ctx := t.Context()
	now := time.Now()
	v := bindTestVault(t, db, securityTestKey(t))
	if err := v.put(ctx, db, temporaryManifest, 1, nil, now); err != nil {
		t.Fatal(err)
	}
	if err := recordAudit(ctx, db, 0, "login", 0, "denied"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TRIGGER reject_test_prune BEFORE DELETE ON audit_events
		BEGIN SELECT RAISE(ABORT, 'test failure'); END`); err != nil {
		t.Fatal(err)
	}
	if err := pruneSecurityData(ctx, db, now.Add(24*time.Hour), time.Hour); err == nil {
		t.Fatal("expected pruning to fail")
	}
	var records, events int
	err := db.QueryRow(`SELECT (SELECT COUNT(*) FROM vault_records), (SELECT COUNT(*) FROM audit_events)`).Scan(&records, &events)
	if err != nil || records != 1 || events != 1 {
		t.Fatalf("partial prune persisted: records=%d, events=%d, err=%v", records, events, err)
	}
}

func TestDeleteTerminalManifestUsesPurposeAndRecordID(t *testing.T) {
	db, _ := newSecurityTestDB(t)
	ctx := t.Context()
	v := bindTestVault(t, db, securityTestKey(t))
	if err := v.put(ctx, db, clusterCredential, 1, []byte("credential"), time.Time{}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{1, 2} {
		if err := v.put(ctx, db, temporaryManifest, id, []byte("manifest"), time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := deleteTerminalManifest(ctx, tx, 1); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if _, err := v.get(ctx, db, temporaryManifest, 1); err != nil {
		t.Fatal("rollback lost the pending manifest")
	}
	for range 2 {
		if err := deleteTerminalManifest(ctx, db, 1); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := v.get(ctx, db, temporaryManifest, 1); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("terminal manifest still present")
	}
	if _, err := v.get(ctx, db, clusterCredential, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := v.get(ctx, db, temporaryManifest, 2); err != nil {
		t.Fatal(err)
	}
}
