package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// 由 v2 迁移事务一次执行。版本 0 的标记行只用于等待首次绑定主密钥。
const securitySchema = `
CREATE TABLE vault_key_check (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	key_version INTEGER NOT NULL,
	verifier BLOB,
	CHECK ((key_version = 0 AND verifier IS NULL) OR
	       (key_version > 0 AND verifier IS NOT NULL AND length(verifier) = 28))
) STRICT;
INSERT INTO vault_key_check (id, key_version, verifier) VALUES (1, 0, NULL);

CREATE TABLE vault_records (
	purpose TEXT NOT NULL CHECK (purpose IN ('cluster_credential', 'temporary_manifest')),
	record_id INTEGER NOT NULL CHECK (record_id > 0),
	key_version INTEGER NOT NULL CHECK (key_version > 0),
	sealed BLOB NOT NULL CHECK (length(sealed) >= 28),
	expires_at_ns INTEGER,
	PRIMARY KEY (purpose, record_id),
	CHECK ((purpose = 'cluster_credential' AND expires_at_ns IS NULL) OR
	       (purpose = 'temporary_manifest' AND expires_at_ns IS NOT NULL))
) STRICT;
CREATE INDEX vault_records_expiry ON vault_records (expires_at_ns) WHERE expires_at_ns IS NOT NULL;
` + auditSchema

type vaultPurpose string

const (
	clusterCredential vaultPurpose = "cluster_credential"
	temporaryManifest vaultPurpose = "temporary_manifest"
	vaultKeyVersion   int64        = 1
)

type vault struct {
	aead       cipher.AEAD
	requestKey []byte
}

type securityExecer = interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// 固定用途和十进制整数字段以 / 分隔。清单的有效期也参与认证。
func vaultAAD(purpose vaultPurpose, recordID, version, expiryNS int64) []byte {
	return fmt.Appendf(nil, "kubeatlas/vault/%s/%d/%d/%d", purpose, recordID, version, expiryNS)
}

// 只在迁移留下完整的初始状态时返回 nil, nil。单条 SELECT 取得同一快照。
func readVaultVerifier(ctx context.Context, db *sql.DB) ([]byte, error) {
	var version int64
	var verifier []byte
	var hasRecords bool
	err := db.QueryRowContext(ctx, `SELECT key_version, verifier, EXISTS (SELECT 1 FROM vault_records)
		FROM vault_key_check WHERE id = 1`).Scan(&version, &verifier, &hasRecords)
	if err != nil {
		return nil, fmt.Errorf("读取主密钥绑定标记: %w", err)
	}
	switch {
	case version == 0 && verifier == nil && !hasRecords:
		return nil, nil
	case version == vaultKeyVersion && len(verifier) == 28:
		return verifier, nil
	default:
		return nil, errors.New("主密钥绑定标记无效或版本不受支持")
	}
}

// vaultBound 供开发模式在创建密钥文件之前检查。只有 false, nil 允许首次生成。
func vaultBound(ctx context.Context, db *sql.DB) (bool, error) {
	verifier, err := readVaultVerifier(ctx, db)
	return verifier != nil, err
}

func newVault(ctx context.Context, db *sql.DB, key []byte) (*vault, error) {
	if len(key) != 32 {
		return nil, errors.New("主密钥必须为 32 字节")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	verifier, err := readVaultVerifier(ctx, db)
	if err != nil {
		return nil, err
	}
	aad := vaultAAD("key_check", 1, vaultKeyVersion, 0)
	if verifier == nil {
		// 加密空消息生成验证标记。并发启动只允许一个密钥绑定，随后各自复读并验证。
		_, err = db.ExecContext(ctx, `UPDATE vault_key_check SET key_version = ?, verifier = ?
			WHERE id = 1 AND key_version = 0 AND verifier IS NULL AND NOT EXISTS (SELECT 1 FROM vault_records)`,
			vaultKeyVersion, aead.Seal(nil, nil, nil, aad))
		if err != nil {
			return nil, err
		}
		verifier, err = readVaultVerifier(ctx, db)
		if err != nil {
			return nil, err
		}
	}
	if _, err := aead.Open(nil, nil, verifier, aad); err != nil {
		return nil, errors.New("主密钥验证失败或绑定标记已损坏")
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("kubeatlas/release-idempotency/v1"))
	return &vault{aead: aead, requestKey: mac.Sum(nil)}, nil
}

func validVaultRecord(purpose vaultPurpose, recordID int64) bool {
	return recordID > 0 && (purpose == clusterCredential || purpose == temporaryManifest)
}

// q 可以是当前业务事务。凭据传零值时间，临时清单必须指定到期时间。
func (v *vault) put(ctx context.Context, q securityExecer, purpose vaultPurpose, recordID int64, plaintext []byte, expiresAt time.Time) error {
	if !validVaultRecord(purpose, recordID) {
		return errors.New("受保护记录的用途或编号无效")
	}
	expiry := sql.NullInt64{}
	if purpose == temporaryManifest {
		if expiresAt.IsZero() {
			return errors.New("临时清单必须有到期时间")
		}
		expiry = sql.NullInt64{Int64: expiresAt.UnixNano(), Valid: true}
	} else if !expiresAt.IsZero() {
		return errors.New("集群凭据不能设置清单到期时间")
	}
	// Seal 每次独立生成随机 nonce。SQLite 只接收 nonce、密文和认证标签组成的 BLOB。
	sealed := v.aead.Seal(nil, nil, plaintext, vaultAAD(purpose, recordID, vaultKeyVersion, expiry.Int64))
	_, err := q.ExecContext(ctx, `INSERT INTO vault_records (purpose, record_id, key_version, sealed, expires_at_ns)
		VALUES (?, ?, ?, ?, ?) ON CONFLICT (purpose, record_id) DO UPDATE SET
		key_version = excluded.key_version, sealed = excluded.sealed, expires_at_ns = excluded.expires_at_ns`,
		purpose, recordID, vaultKeyVersion, sealed, expiry)
	return err
}

func (v *vault) get(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, purpose vaultPurpose, recordID int64) ([]byte, error) {
	if !validVaultRecord(purpose, recordID) {
		return nil, errors.New("受保护记录的用途或编号无效")
	}
	var version int64
	var sealed []byte
	var expiry sql.NullInt64
	err := q.QueryRowContext(ctx, `SELECT key_version, sealed, expires_at_ns FROM vault_records
		WHERE purpose = ? AND record_id = ?`, purpose, recordID).Scan(&version, &sealed, &expiry)
	if err != nil {
		return nil, err
	}
	if expiry.Valid != (purpose == temporaryManifest) {
		return nil, errors.New("受保护记录的到期时间无效")
	}
	// 等待数据库连接期间也可能到期，取得记录后再判定是否允许解密。
	if expiry.Valid && !time.Now().Before(time.Unix(0, expiry.Int64)) {
		return nil, sql.ErrNoRows
	}
	if version != vaultKeyVersion {
		return nil, errors.New("受保护记录的密钥版本不受支持")
	}
	plaintext, err := v.aead.Open(nil, nil, sealed, vaultAAD(purpose, recordID, version, expiry.Int64))
	if err != nil {
		return nil, errors.New("受保护记录认证失败")
	}
	return plaintext, nil
}

// 终态与清单删除可使用同一事务。不同用途允许使用相同业务编号。
func deleteTerminalManifest(ctx context.Context, q securityExecer, recordID int64) error {
	if recordID <= 0 {
		return errors.New("临时清单编号无效")
	}
	_, err := q.ExecContext(ctx, `DELETE FROM vault_records WHERE purpose = ? AND record_id = ?`, temporaryManifest, recordID)
	return err
}
