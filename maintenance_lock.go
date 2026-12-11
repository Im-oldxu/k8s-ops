package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const ownerLockName = ".kubeatlas-owner.lock"

// 服务在 openStore 前取得锁，所有后台任务退出且数据库关闭后才释放。
// 锁文件长期保留，删除并重建会让两个进程锁住不同的文件。
func acquireRuntimeData(dataDir string) (func(), error) {
	if dataDir == "" {
		return nil, errors.New("数据目录不能为空")
	}
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return nil, err
	}
	release, err := lockDataDirectory(dataDir, true)
	if err != nil {
		return nil, err
	}
	for _, name := range []string{snapshotFile, backupReceipt, isolatedFile, incomingFile} {
		if _, err := os.Lstat(filepath.Join(dataDir, name)); !errors.Is(err, os.ErrNotExist) {
			release()
			return nil, fmt.Errorf("备份或待复核目录禁止启动服务，请核对数据目录和恢复审批 (%s)", name)
		}
	}
	if _, err := os.Lstat(filepath.Join(dataDir, reviewReceipt)); err == nil {
		if _, err := regularFile(filepath.Join(dataDir, databaseFile)); err != nil {
			release()
			return nil, errors.New("恢复目录尚未批准或缺少数据库")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		release()
		return nil, err
	}
	return release, nil
}

func lockDataDirectory(dir string, create bool) (func(), error) {
	path := filepath.Join(dir, ownerLockName)
	if _, err := regularFile(path); err != nil && !(create && errors.Is(err, os.ErrNotExist)) {
		return nil, err
	}
	flags := os.O_RDONLY
	if create {
		flags = os.O_CREATE | os.O_RDWR
	}
	f, err := os.OpenFile(path, flags, 0600)
	if err != nil {
		return nil, err
	}
	if err := tryOwnerLock(f); err != nil {
		f.Close()
		return nil, fmt.Errorf("数据目录正在使用或文件系统不支持本机排他锁: %w", err)
	}
	return func() { _ = f.Close() }, nil
}
