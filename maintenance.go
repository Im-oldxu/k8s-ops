package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	databaseFile  = "kubeatlas.db"
	snapshotFile  = "snapshot.sqlite"
	backupReceipt = "backup.json"
	isolatedFile  = "isolated.sqlite"
	incomingFile  = ".incoming.sqlite"
	reviewReceipt = "review.json"
)

type recoveryRecord struct {
	Format       int               `json:"format"`
	Kind         string            `json:"kind"`
	Created      time.Time         `json:"createdUTC"`
	SHA256       string            `json:"databaseSHA256"`
	SourceSHA256 string            `json:"backupSHA256,omitempty"`
	Source       recoveryInventory `json:"source"`
	Verified     recoveryInventory `json:"verified"`
}

type signedRecoveryRecord struct {
	Record recoveryRecord `json:"record"`
	MAC    []byte         `json:"hmacSHA256"`
}

type recoveryResult struct {
	Path   string         `json:"path"`
	State  string         `json:"state"`
	Record recoveryRecord `json:"record"`
}

func handleMaintenance(args []string) (bool, error) {
	if len(args) == 0 || args[0] != "maintenance" {
		return false, nil
	}
	if len(args) < 2 {
		return true, errors.New("用法: kubeatlas maintenance backup|restore|approve-restore [参数]")
	}
	fs := flag.NewFlagSet("maintenance "+args[1], flag.ContinueOnError)
	keyPath := fs.String("master-key-file", "/run/kubeatlas/master.key", "独立挂载的原主密钥")
	var data, from, out, review string
	var legacy, drained bool
	switch args[1] {
	case "backup":
		fs.StringVar(&data, "data-dir", "data", "已停机的本机数据目录")
		fs.StringVar(&out, "out", "", "备份父目录，默认 data-dir 的同级 backups")
		fs.BoolVar(&legacy, "legacy-offline", false, "确认所有未实现运行锁的旧程序已经停机")
		fs.BoolVar(&drained, "require-drained", false, "升级检查，要求没有未决发布项")
	case "restore":
		fs.StringVar(&from, "from", "", "备份目录")
		fs.StringVar(&out, "out", "restores", "新隔离副本的父目录")
	case "approve-restore":
		fs.StringVar(&data, "data-dir", "", "已经核对的隔离副本目录")
		fs.StringVar(&review, "review-sha256", "", "复核报告中的隔离数据库 SHA-256")
	default:
		return true, fmt.Errorf("未知维护子命令 %q", args[1])
	}
	if err := fs.Parse(args[2:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return true, nil
		}
		return true, err
	}
	if fs.NArg() != 0 {
		return true, errors.New("维护命令不接受额外的位置参数")
	}
	text, err := readSecretFile(*keyPath)
	if err != nil {
		return true, fmt.Errorf("读取独立主密钥文件: %w", err)
	}
	key, err := decodeMasterKey(text)
	if err != nil {
		return true, err
	}
	defer clear(key)
	ctx := context.Background()
	var result recoveryResult
	switch args[1] {
	case "backup":
		if out == "" {
			out = filepath.Join(filepath.Dir(filepath.Clean(data)), "backups")
		}
		result, err = makeOfflineBackup(ctx, data, out, key, legacy, drained)
	case "restore":
		result, err = restoreOffline(ctx, from, out, key)
	case "approve-restore":
		result, err = approveRestore(ctx, data, review, key)
	}
	if err == nil {
		err = json.NewEncoder(os.Stdout).Encode(result)
	}
	return true, err
}

func regularFile(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err == nil && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("需要普通文件: %s", path)
	}
	return info, err
}

func recoveryMAC(record recoveryRecord, key []byte) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte("kubeatlas/offline-recovery/v1\x00"))
	data, _ := json.Marshal(record)
	h.Write(data)
	return h.Sum(nil)
}

func writeReceipt(path string, record recoveryRecord, key []byte) error {
	envelope := signedRecoveryRecord{record, recoveryMAC(record, key)}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	err = json.NewEncoder(f).Encode(envelope)
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

func readReceipt(dir, name, kind string, key []byte) (r recoveryRecord, err error) {
	path := filepath.Join(dir, name)
	info, err := regularFile(path)
	if err != nil {
		return r, err
	}
	if info.Size() > 64<<10 {
		return r, errors.New("维护清单超过长度限制")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return r, err
	}
	var envelope signedRecoveryRecord
	if err := json.Unmarshal(data, &envelope); err != nil {
		return r, errors.New("维护清单格式无效")
	}
	r = envelope.Record
	if r.Format != 1 || r.Kind != kind || !hmac.Equal(envelope.MAC, recoveryMAC(r, key)) {
		return r, errors.New("维护清单认证失败，请核对原主密钥、清单及备份来源")
	}
	return r, nil
}

// 输出目录必须在输入目录之外。解析已存在的祖先，处理尚未创建的目录及符号链接别名。
func resolvedPath(path string) (string, error) {
	if path == "" {
		return "", errors.New("目录不能为空")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if errors.Is(err, os.ErrNotExist) && filepath.Dir(abs) != abs {
		if _, linkErr := os.Lstat(abs); linkErr == nil {
			return "", fmt.Errorf("无法解析目标路径: %s", abs)
		}
		parent, err := resolvedPath(filepath.Dir(abs))
		if err != nil {
			return "", err
		}
		return filepath.Join(parent, filepath.Base(abs)), nil
	}
	return resolved, err
}

func recoveryOutput(source, out, prefix string) (string, error) {
	in, err := resolvedPath(source)
	if err != nil {
		return "", err
	}
	parent, err := resolvedPath(out)
	if err != nil {
		return "", err
	}
	if rel, err := filepath.Rel(in, parent); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("输出目录必须独立于输入目录")
	}
	if err := prepareSecretDir(parent, ""); err != nil {
		return "", err
	}
	return os.MkdirTemp(parent, prefix+time.Now().UTC().Format("20060102T150405Z")+"-")
}

func copyWithDigest(path string, dst io.Writer) (string, error) {
	if _, err := regularFile(path); err != nil {
		return "", err
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(io.MultiWriter(h, dst), f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func inspectSnapshot(ctx context.Context, path string, key []byte) (s recoveryInventory, err error) {
	db, err := maintenanceDB(path, "ro", true)
	if err != nil {
		return s, err
	}
	defer db.Close()
	return inspectRecoveryDB(ctx, db, key)
}

func makeOfflineBackup(ctx context.Context, data, out string, key []byte, legacy, drained bool) (result recoveryResult, err error) {
	path := filepath.Join(data, databaseFile)
	if _, err := regularFile(path); err != nil {
		return result, err
	}
	release, err := lockDataDirectory(data, legacy)
	if errors.Is(err, os.ErrNotExist) {
		return result, errors.New("源目录缺少运行锁；旧版本需停掉全部进程和写入方，再显式指定 -legacy-offline")
	}
	if err != nil {
		return result, err
	}
	defer release()
	db, err := maintenanceDB(path, "ro", false)
	if err != nil {
		return result, err
	}
	defer db.Close()
	source, err := inspectRecoveryDB(ctx, db, key)
	if err != nil {
		return result, err
	}
	if drained && (source.Releases.Pending+source.Releases.Sending+source.Releases.Scheduled != 0) {
		return result, fmt.Errorf("升级前需核实未决项 pending=%d sending=%d uncertain=%d", source.Releases.Pending, source.Releases.Sending, source.Releases.Uncertain)
	}
	dir, err := recoveryOutput(data, out, "backup-")
	if err != nil {
		return result, err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir) // 本次独占创建的目录，从不删除输入或已有备份。
		}
	}()
	snapshot := filepath.Join(dir, snapshotFile)
	// 从 SQLite 读取包括已提交 WAL 页在内的一致快照，源连接为只读。
	if _, err = db.ExecContext(ctx, "VACUUM INTO ?", snapshot); err != nil {
		return result, fmt.Errorf("创建 SQLite 一致性快照: %w", err)
	}
	if err = os.Chmod(snapshot, 0600); err != nil {
		return result, err
	}
	verified, err := inspectSnapshot(ctx, snapshot, key)
	if err != nil {
		return result, err
	}
	if verified != source {
		return result, errors.New("快照和源库的权限、密钥或待处理状态不一致")
	}
	digest, err := copyWithDigest(snapshot, io.Discard)
	if err != nil {
		return result, err
	}
	record := recoveryRecord{Format: 1, Kind: "backup", Created: time.Now().UTC(), SHA256: digest, Source: source, Verified: verified}
	if err = writeReceipt(filepath.Join(dir, backupReceipt), record, key); err != nil {
		return result, err
	}
	return recoveryResult{dir, "backup_verified", record}, nil
}

func restoreOffline(ctx context.Context, from, out string, key []byte) (result recoveryResult, err error) {
	if from == "" {
		return result, errors.New("请用 -from 指定备份目录")
	}
	backup, err := readReceipt(from, backupReceipt, "backup", key)
	if err != nil {
		return result, err
	}
	dir, err := recoveryOutput(from, out, "restore-")
	if err != nil {
		return result, err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir)
		}
	}()
	release, err := lockDataDirectory(dir, true)
	if err != nil {
		return result, err
	}
	defer release()
	incoming := filepath.Join(dir, incomingFile)
	f, err := os.OpenFile(incoming, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return result, err
	}
	digest, copyErr := copyWithDigest(filepath.Join(from, snapshotFile), f)
	if err = errors.Join(copyErr, f.Close()); err != nil {
		return result, err
	}
	if digest != backup.SHA256 {
		return result, errors.New("备份数据库 SHA-256 不匹配")
	}
	source, err := inspectSnapshot(ctx, incoming, key)
	if err != nil {
		return result, err
	}
	if source != backup.Verified || source != backup.Source {
		return result, errors.New("备份清单与实际权限、密钥或发布状态不一致")
	}
	isolated := filepath.Join(dir, isolatedFile)
	removed, err := quarantineSnapshot(ctx, incoming, isolated, key, source)
	if err != nil {
		return result, err
	}
	// 隔离目录只留下撤销会话并冻结调度的数据库。
	if err = os.Remove(incoming); err != nil {
		return result, err
	}
	expected, err := inspectSnapshot(ctx, isolated, key)
	if err != nil {
		return result, err
	}
	held := source.Releases.Pending + source.Releases.Sending + source.Releases.Uncertain
	if expected.Schema < source.Schema || expected.Permissions != source.Permissions || expected.Initialized != source.Initialized ||
		expected.Sessions != 0 || expected.Credentials != source.Credentials || expected.CredentialSHA256 != source.CredentialSHA256 ||
		expected.Manifests != source.Manifests-removed ||
		expected.Releases != (releaseInventory{Uncertain: held, Batches: source.Releases.Batches}) {
		return result, errors.New("恢复后授权、实例、会话、凭据或待核实项验收失败")
	}
	digest, err = copyWithDigest(isolated, io.Discard)
	if err != nil {
		return result, err
	}
	record := recoveryRecord{Format: 1, Kind: "isolated", Created: time.Now().UTC(), SHA256: digest, SourceSHA256: backup.SHA256, Source: source, Verified: expected}
	if err = writeReceipt(filepath.Join(dir, reviewReceipt), record, key); err != nil {
		return result, err
	}
	return recoveryResult{dir, "isolated_review_required", record}, nil
}

func quarantineSnapshot(ctx context.Context, incoming, isolated string, key []byte, source recoveryInventory) (int, error) {
	db, err := maintenanceDB(incoming, "rw", false)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	// 在私有副本上运行与服务相同的迁移，但完全不创建网络客户端或启动后台任务。
	if err = initialize(ctx, db); err != nil {
		return 0, fmt.Errorf("候选程序无法迁移此备份: %w", err)
	}
	// 同号开发快照也可能缺列。用候选 worker 实际需要的身份字段和队列条件检查迁移结果。
	queue, err := db.QueryContext(ctx, `SELECT i.prior_uid,i.marker,b.actor_id FROM release_items i
		JOIN release_batches b ON b.id=i.batch_id WHERE `+readyReleaseItem+` LIMIT 0`, time.Now().UnixNano())
	if err != nil {
		return 0, fmt.Errorf("候选发布队列与备份模式不兼容: %w", err)
	}
	if err = queue.Close(); err != nil {
		return 0, err
	}
	migrated, err := inspectRecoveryDB(ctx, db, key)
	if err != nil {
		return 0, err
	}
	schema := migrated.Schema
	migrated.Schema = source.Schema
	if migrated != source {
		return 0, errors.New("模式迁移改变了受保护记录、身份、授权或发布统计")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if schema == 6 {
		// 备份点之后的派发结果未知；保留原清单、历史和操作标记以便批准后只读核对。
		if _, err = tx.ExecContext(ctx, `UPDATE release_items SET status='uncertain',next_check_ns=NULL,
			reason='备份恢复后结果待核实，保留原操作标记'
			WHERE status IN ('pending','sending','uncertain');
			UPDATE release_items SET next_check_ns=NULL WHERE next_check_ns IS NOT NULL`); err != nil {
			return 0, err
		}
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM auth_sessions`); err != nil {
		return 0, err
	}
	removed, err := expireRecoveryManifests(ctx, tx, time.Now())
	if err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	// VACUUM INTO 只保留可达数据，最终副本不包含已删除记录的空闲页或旧 WAL。
	if _, err = db.ExecContext(ctx, "VACUUM INTO ?", isolated); err != nil {
		return 0, err
	}
	return removed, os.Chmod(isolated, 0600)
}

func expireRecoveryManifests(ctx context.Context, tx securityExecer, cutoff time.Time) (int, error) {
	result, err := tx.ExecContext(ctx, `DELETE FROM vault_records WHERE purpose='temporary_manifest' AND expires_at_ns<=?`, cutoff.UnixNano())
	if err != nil {
		return 0, err
	}
	n, err := result.RowsAffected()
	return int(n), err
}

func approveRestore(ctx context.Context, dir, digest string, key []byte) (result recoveryResult, err error) {
	if dir == "" || len(digest) != sha256.Size*2 {
		return result, errors.New("请提供隔离目录和复核过的隔离数据库 SHA-256")
	}
	release, err := lockDataDirectory(dir, false)
	if err != nil {
		return result, err
	}
	defer release()
	record, err := readReceipt(dir, reviewReceipt, "isolated", key)
	if err != nil {
		return result, err
	}
	if digest != record.SHA256 {
		return result, errors.New("指定的 SHA-256 不属于此隔离副本")
	}
	// 不允许外部 WAL、回滚日志或已有的运行数据库在切换时混入已核验副本。
	for _, name := range []string{incomingFile, databaseFile, databaseFile + "-wal", databaseFile + "-shm", databaseFile + "-journal",
		isolatedFile + "-wal", isolatedFile + "-shm", isolatedFile + "-journal"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			return result, fmt.Errorf("隔离目录含非预期文件 %s，保留原目录", name)
		}
	}
	path := filepath.Join(dir, isolatedFile)
	actual, err := copyWithDigest(path, io.Discard)
	if err != nil {
		return result, err
	}
	if actual != digest {
		return result, errors.New("隔离数据库已变动，请从备份重新恢复和复核")
	}
	state, err := inspectSnapshot(ctx, path, key)
	if err != nil {
		return result, err
	}
	if state != record.Verified || state.Sessions+state.Releases.Pending+state.Releases.Sending+state.Releases.Scheduled != 0 {
		return result, errors.New("复核数据不符或含有可派发内容")
	}
	approved := filepath.Join(dir, "approved")
	if _, err = os.Lstat(approved); !errors.Is(err, os.ErrNotExist) {
		return result, errors.New("切换目标已存在或不可访问，请核对已有批准结果")
	}
	stage, err := os.MkdirTemp(dir, ".approve-")
	if err != nil {
		return result, err
	}
	defer os.RemoveAll(stage) // 成功时已改名，失败仅丢弃本次构造的副本。
	active, err := prepareApprovedDB(ctx, path, stage, record, key)
	if err != nil {
		return result, err
	}
	if err = writeReceipt(filepath.Join(stage, "approved.json"), active, key); err != nil {
		return result, err
	}
	if err = os.Rename(stage, approved); err != nil {
		return result, err
	}
	return recoveryResult{approved, "approved_offline", active}, nil
}

func prepareApprovedDB(ctx context.Context, path, dir string, review recoveryRecord, key []byte) (result recoveryRecord, err error) {
	temp := filepath.Join(dir, incomingFile)
	f, err := os.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return result, err
	}
	digest, copyErr := copyWithDigest(path, f)
	if err = errors.Join(copyErr, f.Close()); err != nil {
		return result, err
	}
	if digest != review.SHA256 {
		return result, errors.New("复核副本在读取期间发生变化")
	}
	db, err := maintenanceDB(temp, "rw", false)
	if err != nil {
		return result, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	now := time.Now()
	removed, err := expireRecoveryManifests(ctx, tx, now)
	if err != nil {
		return result, err
	}
	expected := review.Verified
	expected.Manifests -= removed
	if expected.Schema == 6 {
		// worker 仅对 uncertain 调用 reconcileRelease。无有效清单的项保留供人工核对。
		update, err := tx.ExecContext(ctx, `UPDATE release_items SET next_check_ns=?
			WHERE status='uncertain' AND EXISTS (SELECT 1 FROM vault_records v
			WHERE v.purpose='temporary_manifest' AND v.record_id=release_items.id AND v.expires_at_ns>?)`, now.UnixNano(), now.UnixNano())
		if err != nil {
			return result, err
		}
		count, err := update.RowsAffected()
		if err != nil {
			return result, err
		}
		expected.Releases.Scheduled = int(count)
	}
	if err = tx.Commit(); err != nil {
		return result, err
	}
	target := filepath.Join(dir, databaseFile)
	if _, err = db.ExecContext(ctx, "VACUUM INTO ?", target); err != nil {
		return result, err
	}
	if err = db.Close(); err != nil {
		return result, err
	}
	if err = os.Remove(temp); err != nil {
		return result, err
	}
	if err = os.Chmod(target, 0600); err != nil {
		return result, err
	}
	state, err := inspectSnapshot(ctx, target, key)
	if err != nil {
		return result, err
	}
	if state != expected {
		return result, errors.New("批准副本的授权、凭据、历史调度或会话校验失败")
	}
	digest, err = copyWithDigest(target, io.Discard)
	if err != nil {
		return result, err
	}
	return recoveryRecord{Format: 1, Kind: "approved", Created: now.UTC(), SHA256: digest, SourceSHA256: review.SourceSHA256, Source: review.Source, Verified: state}, nil
}
