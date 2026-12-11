package main

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const auditSchema = `
CREATE TABLE audit_events (
	id INTEGER PRIMARY KEY,
	actor_id INTEGER NOT NULL CHECK (actor_id >= 0),
	action TEXT NOT NULL CHECK (action IN ('bootstrap', 'login', 'logout', 'disable',
		'account_create', 'group_create', 'member_add', 'member_remove', 'cluster_add', 'cluster_rotate', 'cluster_check',
		'scope_grant', 'scope_revoke', 'import_preview', 'cluster_import', 'secret_reveal', 'alert_ack',
		'release_preview', 'release_submit', 'release_dispatch')),
	target_id INTEGER NOT NULL CHECK (target_id >= 0),
	outcome TEXT NOT NULL CHECK (outcome IN ('success', 'denied')),
	occurred_at_ns INTEGER NOT NULL
) STRICT;
CREATE INDEX audit_events_time ON audit_events (occurred_at_ns);
`

// 拒绝自由文本后才调用数据库。0 表示匿名操作者或尚未确定的目标。
func recordAudit(ctx context.Context, q securityExecer, actorID int64, action string, targetID int64, outcome string) error {
	switch action {
	case "bootstrap", "login", "logout", "disable", "account_create", "group_create", "member_add", "member_remove",
		"cluster_add", "cluster_rotate", "cluster_check", "scope_grant", "scope_revoke", "import_preview", "cluster_import", "secret_reveal", "alert_ack",
		"release_preview", "release_submit", "release_dispatch":
	default:
		return errors.New("审计动作无效")
	}
	if outcome != "success" && outcome != "denied" {
		return errors.New("审计结果无效")
	}
	if actorID < 0 || targetID < 0 {
		return errors.New("审计对象编号无效")
	}
	_, err := q.ExecContext(ctx, `INSERT INTO audit_events (actor_id, action, target_id, outcome, occurred_at_ns)
		VALUES (?, ?, ?, ?, ?)`, actorID, action, targetID, outcome, time.Now().UnixNano())
	return err
}

func pruneSecurityData(ctx context.Context, db *sql.DB, now time.Time, retention time.Duration) error {
	if now.IsZero() || retention < 0 {
		return errors.New("清理时间或审计保留期无效")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM vault_records WHERE purpose = ? AND expires_at_ns <= ?`,
		temporaryManifest, now.UnixNano()); err != nil {
		return err
	}
	if retention > 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM audit_events WHERE occurred_at_ns < ?`, now.Add(-retention).UnixNano()); err != nil {
			return err
		}
	}
	return tx.Commit()
}
