package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

const authSchema = `
CREATE TABLE auth_bootstrap (
	id INTEGER PRIMARY KEY CHECK(id = 1),
	completed_at INTEGER
);
INSERT INTO auth_bootstrap(id) VALUES (1);
CREATE TABLE accounts (
	id INTEGER PRIMARY KEY,
	username TEXT NOT NULL UNIQUE,
	password_hash TEXT NOT NULL,
	is_admin INTEGER NOT NULL CHECK(is_admin IN (0,1)),
	enabled INTEGER NOT NULL DEFAULT 1 CHECK(enabled IN (0,1))
);
CREATE TABLE auth_sessions (
	token_hash BLOB PRIMARY KEY NOT NULL CHECK(length(token_hash) = 32),
	account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
	expires_at INTEGER NOT NULL
);
CREATE INDEX auth_sessions_expiry ON auth_sessions(expires_at);
CREATE INDEX auth_sessions_account ON auth_sessions(account_id);
CREATE TRIGGER revoke_disabled_sessions AFTER UPDATE OF enabled ON accounts
WHEN NEW.enabled = 0 BEGIN
	DELETE FROM auth_sessions WHERE account_id = NEW.id;
END;`

const passwordPrefix = "$argon2id$v=19$m=65536,t=3,p=4$"
const sessionTTL = 12 * time.Hour

type localAccount struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	IsAdmin  bool   `json:"isAdmin"`
}

type rowReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func needsBootstrap(ctx context.Context, db rowReader) (bool, error) {
	var needed bool
	err := db.QueryRowContext(ctx, "SELECT completed_at IS NULL FROM auth_bootstrap WHERE id=1").Scan(&needed)
	return needed, err
}

func validUsername(s string) bool {
	return s != "" && utf8.RuneCountInString(s) <= 64 &&
		strings.IndexFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) == -1
}

func newPasswordHash(password string) string {
	salt := make([]byte, 16)
	rand.Read(salt)
	digest := argon2.IDKey([]byte(password), salt, 3, 64*1024, 4, 32)
	return passwordPrefix + base64.RawStdEncoding.EncodeToString(salt) + "$" + base64.RawStdEncoding.EncodeToString(digest)
}

func verifyPassword(password, encoded string) bool {
	params, ok := strings.CutPrefix(encoded, passwordPrefix)
	saltText, hashText, split := strings.Cut(params, "$")
	salt, saltErr := base64.RawStdEncoding.DecodeString(saltText)
	hash, hashErr := base64.RawStdEncoding.DecodeString(hashText)
	if !ok || !split || saltErr != nil || hashErr != nil || len(salt) != 16 || len(hash) != 32 {
		return false
	}
	actual := argon2.IDKey([]byte(password), salt, 3, 64*1024, 4, 32)
	return subtle.ConstantTimeCompare(actual, hash) == 1
}

func randomToken() []byte {
	raw := make([]byte, 32)
	rand.Read(raw)
	return raw
}

func sessionAccount(ctx context.Context, db rowReader, token []byte) (*localAccount, error) {
	if len(token) != 32 {
		return nil, nil
	}
	hash := sha256.Sum256(token)
	var user localAccount
	err := db.QueryRowContext(ctx, `SELECT a.id,a.username,a.is_admin FROM auth_sessions AS s
		JOIN accounts AS a ON a.id=s.account_id
		WHERE s.token_hash=? AND s.expires_at>? AND a.enabled=1`,
		hash[:], time.Now().Unix()).Scan(&user.ID, &user.Username, &user.IsAdmin)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &user, err
}

func issueSession(ctx context.Context, tx *sql.Tx, accountID int64) ([]byte, error) {
	token := randomToken()
	hash := sha256.Sum256(token)
	_, err := tx.ExecContext(ctx, "INSERT INTO auth_sessions(token_hash, account_id, expires_at) VALUES(?,?,?)",
		hash[:], accountID, time.Now().Add(sessionTTL).Unix())
	return token, err
}
