package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"
)

type permissionInventory struct {
	Accounts     int    `json:"accounts"`
	Groups       int    `json:"groups"`
	Memberships  int    `json:"memberships"`
	WholeCluster int    `json:"activeWholeClusterGrants"`
	Namespace    int    `json:"activeNamespaceGrants"`
	Revoked      int    `json:"revokedGrants"`
	SHA256       string `json:"permissionsSHA256"`
}

type releaseInventory struct {
	Pending   int `json:"pending"`
	Sending   int `json:"sending"`
	Uncertain int `json:"uncertain"`
	Batches   int `json:"unresolvedBatches"`
	Scheduled int `json:"scheduledItems"`
}

type recoveryInventory struct {
	Schema           int                 `json:"schema"`
	KeyVersion       int64               `json:"keyVersion"`
	Initialized      string              `json:"initializedAt"`
	Permissions      permissionInventory `json:"permissions"`
	Releases         releaseInventory    `json:"releaseItems"`
	Sessions         int                 `json:"sessions"`
	Credentials      int                 `json:"clusterCredentials"`
	CredentialSHA256 string              `json:"credentialCiphertextsSHA256"`
	Manifests        int                 `json:"executionManifests"`
}

func maintenanceDB(path, mode string, immutable bool) (*sql.DB, error) {
	if _, err := regularFile(path); err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	name := filepath.ToSlash(abs)
	if !strings.HasPrefix(name, "/") {
		name = "/" + name
	}
	params := url.Values{"mode": {mode}, "_pragma": {"foreign_keys(ON)", "trusted_schema(OFF)", "synchronous(FULL)", "busy_timeout(0)"}}
	if immutable {
		params.Set("immutable", "1")
	}
	uri := url.URL{Scheme: "file", Path: name, RawQuery: params.Encode()}
	db, err := sql.Open("sqlite", uri.String())
	if err == nil {
		db.SetMaxOpenConns(1)
	}
	return db, err
}

func inspectRecoveryDB(ctx context.Context, db *sql.DB, key []byte) (s recoveryInventory, err error) {
	if err = db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&s.Schema); err != nil {
		return s, err
	}
	if s.Schema < 2 || s.Schema > 6 {
		return s, fmt.Errorf("离线工具不支持数据库模式 %d，需使用兼容版本及原主密钥", s.Schema)
	}
	var hasItems bool
	if err = db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='release_items')`).Scan(&hasItems); err != nil {
		return s, err
	}
	if hasItems != (s.Schema == 6) {
		return s, errors.New("发布资源项表与声明的数据库模式不一致")
	}
	var integrity string
	var foreignKeys int
	if err = db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		return s, errors.New("SQLite integrity_check 失败")
	}
	if err = db.QueryRowContext(ctx, "SELECT count(*) FROM pragma_foreign_key_check").Scan(&foreignKeys); err != nil || foreignKeys != 0 {
		return s, errors.New("SQLite 外键检查失败")
	}
	if s.Initialized, err = readInitialization(ctx, db); err != nil {
		return s, err
	}
	bound, err := vaultBound(ctx, db)
	if err != nil || !bound {
		return s, errors.New("数据库缺少有效的主密钥绑定，请核对备份源")
	}
	// 已确认密钥已绑定，newVault 只验证原标记；维护命令不能绑定新密钥。
	v, err := newVault(ctx, db, key)
	if err != nil {
		return s, err
	}
	if err = inspectVaultRows(ctx, db, v, &s); err != nil {
		return s, err
	}
	if err = db.QueryRowContext(ctx, `SELECT count(*) FROM auth_sessions`).Scan(&s.Sessions); err != nil {
		return s, err
	}
	if s.Permissions, err = inspectPermissions(ctx, db, s.Schema); err != nil {
		return s, err
	}
	if hasItems {
		err = db.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE status='pending'),
			count(*) FILTER (WHERE status='sending'), count(*) FILTER (WHERE status='uncertain'),
			count(DISTINCT batch_id) FILTER (WHERE status IN ('pending','sending','uncertain')),
			count(next_check_ns) FROM release_items`).
			Scan(&s.Releases.Pending, &s.Releases.Sending, &s.Releases.Uncertain, &s.Releases.Batches, &s.Releases.Scheduled)
	}
	return s, err
}

func inspectVaultRows(ctx context.Context, db *sql.DB, v *vault, s *recoveryInventory) error {
	if s.Schema >= 3 {
		var missing int
		err := db.QueryRowContext(ctx, `SELECT count(*) FROM clusters c WHERE c.status='connected' AND NOT EXISTS
			(SELECT 1 FROM vault_records v WHERE v.purpose='cluster_credential' AND v.record_id=c.id)`).Scan(&missing)
		if err != nil || missing != 0 {
			return errors.New("已接入的集群缺少已登记的加密凭据")
		}
	}
	rows, err := db.QueryContext(ctx, `SELECT purpose, record_id, key_version, sealed, expires_at_ns FROM vault_records ORDER BY purpose,record_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	s.KeyVersion = vaultKeyVersion
	credentialHash := sha256.New()
	for rows.Next() {
		var purpose vaultPurpose
		var id, version int64
		var sealed []byte
		var expiry sql.NullInt64
		if err := rows.Scan(&purpose, &id, &version, &sealed, &expiry); err != nil {
			return err
		}
		if !validVaultRecord(purpose, id) || version != vaultKeyVersion || expiry.Valid != (purpose == temporaryManifest) {
			return errors.New("受保护记录的用途、密钥版本或有效期无效")
		}
		// 也验证已过期但尚未清理的密文，只检查认证标签，不返回明文。
		plain, err := v.aead.Open(nil, nil, sealed, vaultAAD(purpose, id, version, expiry.Int64))
		clear(plain)
		if err != nil {
			return errors.New("受保护记录认证失败")
		}
		if purpose == temporaryManifest {
			s.Manifests++
		} else {
			s.Credentials++
			fmt.Fprintf(credentialHash, "%d %d %x\n", id, version, sha256.Sum256(sealed))
		}
	}
	s.CredentialSHA256 = hex.EncodeToString(credentialHash.Sum(nil))
	return rows.Err()
}

func inspectPermissions(ctx context.Context, db *sql.DB, schema int) (p permissionInventory, err error) {
	// 逐行规范编码，计数相同的撤权、换组、账号停用或目标 UID 变化也会改变摘要。
	h := sha256.New()
	type inventoryQuery struct {
		tag, query string
		count      *int
	}
	queries := []inventoryQuery{
		{"account", `SELECT json_array(id,username,is_admin,enabled) FROM accounts ORDER BY id`, &p.Accounts},
	}
	if schema >= 3 {
		queries = append(queries,
			inventoryQuery{"group", `SELECT json_array(id,name) FROM user_groups ORDER BY id`, &p.Groups},
			inventoryQuery{"member", `SELECT json_array(group_id,account_id) FROM group_members ORDER BY group_id,account_id`, &p.Memberships},
			inventoryQuery{"cluster", `SELECT json_array(id,endpoint,cluster_uid) FROM clusters ORDER BY id`, nil})
	}
	for _, q := range queries {
		rows, err := db.QueryContext(ctx, q.query)
		if err != nil {
			return p, err
		}
		for rows.Next() {
			var row string
			if err = rows.Scan(&row); err != nil {
				rows.Close()
				return p, err
			}
			fmt.Fprintf(h, "%s %s\n", q.tag, row)
			if q.count != nil {
				(*q.count)++
			}
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return p, err
		}
	}
	if schema >= 4 {
		rows, err := db.QueryContext(ctx, `SELECT id,group_id,cluster_id,namespace,active FROM group_scopes ORDER BY id`)
		if err != nil {
			return p, err
		}
		defer rows.Close()
		for rows.Next() {
			var id, group, cluster int64
			var namespace string
			var active bool
			if err = rows.Scan(&id, &group, &cluster, &namespace, &active); err != nil {
				return p, err
			}
			if id < 1 || group < 1 || cluster < 1 || (namespace != "" && len(validation.IsDNS1123Label(namespace)) > 0) {
				return p, errors.New("组授权的编号或命名空间无效")
			}
			fmt.Fprintf(h, "scope %d %d %d %q %t\n", id, group, cluster, namespace, active)
			switch {
			case !active:
				p.Revoked++
			case namespace == "":
				p.WholeCluster++
			default:
				p.Namespace++
			}
		}
		if err = rows.Err(); err != nil {
			return p, err
		}
	}
	p.SHA256 = hex.EncodeToString(h.Sum(nil))
	return p, nil
}
