package main

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func openSecurityTestDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(`PRAGMA busy_timeout = 5000; PRAGMA journal_mode = WAL`); err != nil {
		t.Fatal(err)
	}
	return db
}

func newSecurityTestDB(t *testing.T) (*sql.DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "security.db")
	db := openSecurityTestDB(t, path)
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(t.Context(), securitySchema); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return db, path
}

func securityTestKey(t *testing.T) []byte {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	return key
}

func bindTestVault(t *testing.T, db *sql.DB, key []byte) *vault {
	t.Helper()
	v, err := newVault(t.Context(), db, key)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestVaultBoundAndWrongKeyOnReopen(t *testing.T) {
	ctx := t.Context()
	db, path := newSecurityTestDB(t)
	if bound, err := vaultBound(ctx, db); err != nil || bound {
		t.Fatalf("fresh binding = %v, %v", bound, err)
	}
	for _, length := range []int{0, 16, 24, 31, 33} {
		if _, err := newVault(ctx, db, make([]byte, length)); err == nil {
			t.Fatalf("accepted %d-byte key", length)
		}
	}
	if bound, err := vaultBound(ctx, db); err != nil || bound {
		t.Fatal("invalid key bound a fresh database")
	}
	key := securityTestKey(t)
	bindTestVault(t, db, key)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = openSecurityTestDB(t, path)
	if bound, err := vaultBound(ctx, db); err != nil || !bound {
		t.Fatalf("binding after reopen = %v, %v", bound, err)
	}
	wrongKey := bytes.Clone(key)
	wrongKey[0] ^= 1
	if v, err := newVault(ctx, db, wrongKey); err == nil || v != nil {
		t.Fatal("wrong key opened an already-bound empty vault")
	}
	bindTestVault(t, db, key)

	var verifier []byte
	if err := db.QueryRow(`SELECT verifier FROM vault_key_check WHERE id = 1`).Scan(&verifier); err != nil {
		t.Fatal(err)
	}
	verifier[len(verifier)-1] ^= 1
	if _, err := db.Exec(`UPDATE vault_key_check SET verifier = ? WHERE id = 1`, verifier); err != nil {
		t.Fatal(err)
	}
	if bound, err := vaultBound(ctx, db); err != nil || !bound {
		t.Fatal("a damaged tag must still prevent key-file generation")
	}
	if v, err := newVault(ctx, db, key); err == nil || v != nil {
		t.Fatal("damaged verifier passed authentication")
	}
}

func TestVaultBindingRejectsIncompleteState(t *testing.T) {
	for name, change := range map[string]string{
		"missing_table":       `DROP TABLE vault_key_check`,
		"missing_row":         `DELETE FROM vault_key_check`,
		"unknown_key_version": `UPDATE vault_key_check SET key_version = 2, verifier = zeroblob(28)`,
		"orphaned_record": `INSERT INTO vault_records (purpose, record_id, key_version, sealed)
			VALUES ('cluster_credential', 1, 1, zeroblob(28))`,
	} {
		t.Run(name, func(t *testing.T) {
			db, _ := newSecurityTestDB(t)
			if _, err := db.Exec(change); err != nil {
				t.Fatal(err)
			}
			if _, err := vaultBound(t.Context(), db); err == nil {
				t.Fatal("invalid database would permit generating a replacement key")
			}
			if v, err := newVault(t.Context(), db, securityTestKey(t)); err == nil || v != nil {
				t.Fatal("started with invalid key binding")
			}
		})
	}
}

func TestVaultConcurrentInitialBinding(t *testing.T) {
	db, path := newSecurityTestDB(t)
	other := openSecurityTestDB(t, path)
	keys := [][]byte{securityTestKey(t), securityTestKey(t)}
	start := make(chan struct{})
	results := make(chan int, 2)
	ctx := t.Context()
	for index, conn := range []*sql.DB{db, other} {
		go func() {
			<-start
			if _, err := newVault(ctx, conn, keys[index]); err == nil {
				results <- index
			} else {
				results <- -1
			}
		}()
	}
	close(start)
	first, second := <-results, <-results
	if (first < 0) == (second < 0) {
		t.Fatal("exactly one distinct key must win first binding")
	}
	winner := max(first, second)
	bindTestVault(t, other, keys[winner])
	if _, err := newVault(ctx, db, keys[1-winner]); err == nil {
		t.Fatal("another key replaced the first binding")
	}
}

func securityTestEnvelope(t *testing.T, db *sql.DB, purpose vaultPurpose, recordID int64) []byte {
	t.Helper()
	var sealed []byte
	if err := db.QueryRow(`SELECT sealed FROM vault_records WHERE purpose = ? AND record_id = ?`,
		purpose, recordID).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	return sealed
}

func TestVaultPersistsOnlyCiphertextWithFreshNonces(t *testing.T) {
	ctx := t.Context()
	db, path := newSecurityTestDB(t)
	key := securityTestKey(t)
	v := bindTestVault(t, db, key)
	credential := []byte("synthetic-cluster-credential-for-storage-test")
	manifest := []byte("stringData:\n  dummy: synthetic-manifest-value-for-storage-test\n")
	expiry := time.Now().Add(time.Hour)
	if err := v.put(ctx, db, clusterCredential, 17, credential, time.Time{}); err != nil {
		t.Fatal(err)
	}
	old := securityTestEnvelope(t, db, clusterCredential, 17)
	if err := v.put(ctx, db, clusterCredential, 17, credential, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := v.put(ctx, db, temporaryManifest, 17, manifest, expiry); err != nil {
		t.Fatal(err)
	}
	current := securityTestEnvelope(t, db, clusterCredential, 17)
	temporary := securityTestEnvelope(t, db, temporaryManifest, 17)
	if len(old) != len(credential)+28 || len(current) != len(credential)+28 || len(temporary) != len(manifest)+28 {
		t.Fatal("unexpected AES-GCM envelope length")
	}
	if bytes.Equal(old[:12], current[:12]) || bytes.Equal(current[:12], temporary[:12]) || bytes.Equal(old[:12], temporary[:12]) {
		t.Fatal("independent writes reused a nonce")
	}
	checkDisk := func(path string) {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil || len(data) == 0 {
			t.Fatalf("reading %s: %v", filepath.Base(path), err)
		}
		for _, secret := range [][]byte{credential, []byte("synthetic-manifest-value-for-storage-test"), key} {
			if bytes.Contains(data, secret) {
				t.Fatalf("found cleartext in %s", filepath.Base(path))
			}
		}
	}
	checkDisk(path + "-wal")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	checkDisk(path)
	db = openSecurityTestDB(t, path)
	v = bindTestVault(t, db, key)
	for purpose, want := range map[vaultPurpose][]byte{clusterCredential: credential, temporaryManifest: manifest} {
		got, err := v.get(ctx, db, purpose, 17)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("could not recover %s after reopen: %v", purpose, err)
		}
	}
}

func TestVaultRejectsTamperedEnvelopeAndMetadata(t *testing.T) {
	db, _ := newSecurityTestDB(t)
	ctx := t.Context()
	v := bindTestVault(t, db, securityTestKey(t))
	expiry := time.Now().Add(time.Hour)
	value := []byte("synthetic-record-authentication-value")
	if err := v.put(ctx, db, temporaryManifest, 41, value, expiry); err != nil {
		t.Fatal(err)
	}
	sealed := securityTestEnvelope(t, db, temporaryManifest, 41)
	nonce, ciphertext, tag := bytes.Clone(sealed), bytes.Clone(sealed), bytes.Clone(sealed)
	nonce[0] ^= 1
	ciphertext[12] ^= 1
	tag[len(tag)-1] ^= 1
	for _, test := range []struct {
		name    string
		purpose vaultPurpose
		id      int64
		version int64
		expiry  any
		sealed  []byte
	}{
		{"nonce", temporaryManifest, 41, 1, expiry.UnixNano(), nonce},
		{"ciphertext", temporaryManifest, 41, 1, expiry.UnixNano(), ciphertext},
		{"tag", temporaryManifest, 41, 1, expiry.UnixNano(), tag},
		{"record_id", temporaryManifest, 42, 1, expiry.UnixNano(), sealed},
		{"purpose", clusterCredential, 41, 1, nil, sealed},
		{"key_version", temporaryManifest, 41, 2, expiry.UnixNano(), sealed},
		{"expiry", temporaryManifest, 41, 1, expiry.Add(time.Hour).UnixNano(), sealed},
		{"aad_purpose", temporaryManifest, 41, 1, expiry.UnixNano(),
			v.aead.Seal(nil, nil, value, vaultAAD(clusterCredential, 41, 1, expiry.UnixNano()))},
		{"aad_version", temporaryManifest, 41, 1, expiry.UnixNano(),
			v.aead.Seal(nil, nil, value, vaultAAD(temporaryManifest, 41, 2, expiry.UnixNano()))},
	} {
		t.Run(test.name, func(t *testing.T) {
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			_, err = tx.Exec(`UPDATE vault_records SET purpose = ?, record_id = ?, key_version = ?, expires_at_ns = ?, sealed = ?`,
				test.purpose, test.id, test.version, test.expiry, test.sealed)
			if err != nil {
				t.Fatal(err)
			}
			got, err := v.get(ctx, tx, test.purpose, test.id)
			if err == nil || errors.Is(err, sql.ErrNoRows) || got != nil || bytes.Contains([]byte(err.Error()), value) {
				t.Fatal("tampering did not produce a redacted authentication/version error")
			}
		})
	}
}

func TestVaultValidatesPurposeIdentityAndExpiry(t *testing.T) {
	db, _ := newSecurityTestDB(t)
	v := bindTestVault(t, db, securityTestKey(t))
	ctx := t.Context()
	for _, test := range []struct {
		purpose vaultPurpose
		id      int64
		expiry  time.Time
	}{
		{"key_check", 1, time.Time{}},
		{clusterCredential, 0, time.Time{}},
		{clusterCredential, 1, time.Now()},
		{temporaryManifest, 1, time.Time{}},
	} {
		if err := v.put(ctx, db, test.purpose, test.id, nil, test.expiry); err == nil {
			t.Fatal("invalid record accepted")
		}
	}
	if err := v.put(ctx, db, temporaryManifest, 1, []byte("fixture"), time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if got, err := v.get(ctx, db, temporaryManifest, 1); !errors.Is(err, sql.ErrNoRows) || got != nil {
		t.Fatal("expired but unpruned manifest remained readable")
	}
}
