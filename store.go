package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const currentSchemaVersion = 6

func openStore(ctx context.Context, dataDir string) (*sql.DB, error) {
	if dataDir == "" {
		return nil, errors.New("数据目录不能为空")
	}
	dir, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	path := filepath.ToSlash(filepath.Join(dir, "kubeatlas.db"))
	if !strings.HasPrefix(path, "/") {
		path = "/" + path // Windows 的盘符作为 file URI 路径的一部分。
	}
	params := url.Values{"_pragma": {"busy_timeout(5000)", "foreign_keys(ON)", "synchronous(FULL)"}}
	file := url.URL{Scheme: "file", Path: path, RawQuery: params.Encode()}
	db, err := sql.Open("sqlite", file.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := initialize(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func initialize(ctx context.Context, db *sql.DB) error {
	var journal string
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode=WAL").Scan(&journal); err != nil {
		return err
	}
	if journal != "wal" {
		return fmt.Errorf("需要支持 WAL 的本机持久目录，当前日志模式为 %s", journal)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version < 0 || version > currentSchemaVersion {
		return fmt.Errorf("当前程序无法打开模式版本 %d 的数据库", version)
	}
	if version == 0 {
		// 首次创建表、写入初始化时间和升级模式版本须同时提交。
		if _, err := tx.ExecContext(ctx, `CREATE TABLE platform_instance (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			initialized_at TEXT NOT NULL
		)`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO platform_instance (id, initialized_at) VALUES (1, ?)", time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
			return err
		}
		version = 1
	} else {
		if _, err := readInitialization(ctx, tx); err != nil {
			return fmt.Errorf("读取已有实例: %w", err)
		}
	}
	if version == 1 {
		if _, err := tx.ExecContext(ctx, authSchema+securitySchema); err != nil {
			return err
		}
	}
	if version == 2 {
		// SQLite 通过重建表扩展审计动作约束，同时保留旧事件的编号与时间。
		if _, err := tx.ExecContext(ctx, `ALTER TABLE audit_events RENAME TO old_audit_events;
			DROP INDEX audit_events_time;`+auditSchema+`
			INSERT INTO audit_events (id, actor_id, action, target_id, outcome, occurred_at_ns)
			SELECT id, actor_id, action, target_id, outcome, occurred_at_ns FROM old_audit_events;
			DROP TABLE old_audit_events;`); err != nil {
			return err
		}
	}
	if version < 3 {
		if _, err := tx.ExecContext(ctx, identityAdminSchema+clusterSchema); err != nil {
			return err
		}
	}
	if version == 3 {
		// 先保留引用旧审计事件的明细，再重建动作约束。集群 ID 必须和已有密文继续对应。
		if _, err := tx.ExecContext(ctx, `ALTER TABLE member_audit_accounts RENAME TO v3_member_audit;
			ALTER TABLE audit_events RENAME TO v3_audit;
			DROP INDEX audit_events_time;`+auditSchema+memberAuditSchema+`
			INSERT INTO audit_events SELECT * FROM v3_audit;
			INSERT INTO member_audit_accounts SELECT * FROM v3_member_audit;
			DROP TABLE v3_member_audit; DROP TABLE v3_audit;
			ALTER TABLE clusters RENAME TO v3_clusters;`+clusterSchema+`
			INSERT INTO clusters (`+clusterColumns+`) SELECT `+clusterColumns+` FROM v3_clusters;
			DROP TABLE v3_clusters;`); err != nil {
			return err
		}
	}
	if version < 4 {
		if _, err := tx.ExecContext(ctx, groupScopeSchema); err != nil {
			return err
		}
	}
	if version == 4 {
		// 保留既有审计 ID 及成员关联，同时放行逐键查看和告警确认两种新动作。
		if _, err := tx.ExecContext(ctx, `ALTER TABLE member_audit_accounts RENAME TO v4_member_audit;
			ALTER TABLE audit_events RENAME TO v4_audit;
			DROP INDEX audit_events_time;`+auditSchema+memberAuditSchema+`
			INSERT INTO audit_events SELECT * FROM v4_audit;
			INSERT INTO member_audit_accounts SELECT * FROM v4_member_audit;
			DROP TABLE v4_member_audit; DROP TABLE v4_audit;`); err != nil {
			return err
		}
	}
	if version < 5 {
		if _, err := tx.ExecContext(ctx, metricsSchema+alertsSchema+"PRAGMA user_version = 5;"); err != nil {
			return err
		}
	}
	if version == 5 {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE member_audit_accounts RENAME TO v5_member_audit;
			ALTER TABLE audit_events RENAME TO v5_audit;
			DROP INDEX audit_events_time;`+auditSchema+memberAuditSchema+`
			INSERT INTO audit_events SELECT * FROM v5_audit;
			INSERT INTO member_audit_accounts SELECT * FROM v5_member_audit;
			DROP TABLE v5_member_audit; DROP TABLE v5_audit;`); err != nil {
			return err
		}
	}
	if version < 6 {
		if _, err := tx.ExecContext(ctx, releaseSchema+`PRAGMA user_version=6;`); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DB 和初始化事务共用同一条读取路径，避免重启时重写已有实例。
func readInitialization(ctx context.Context, from rowReader) (string, error) {
	var value string
	if err := from.QueryRowContext(ctx, "SELECT initialized_at FROM platform_instance WHERE id = 1").Scan(&value); err != nil {
		return "", err
	}
	initializedAt, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return "", errors.New("数据库中的初始化时间格式无效")
	}
	return initializedAt.UTC().Format(time.RFC3339Nano), nil
}
