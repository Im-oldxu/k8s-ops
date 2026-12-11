package main

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type securityOptions struct {
	masterFile       string
	bootstrapFile    string
	retention        time.Duration
	releaseRetention time.Duration
}

const masterFilename = "master.key"
const bootstrapFilename = "bootstrap.token"

func createSecretFile(path, reader string) error {
	if info, err := os.Stat(path); err == nil {
		if !info.Mode().IsRegular() {
			return errors.New("秘密文件路径未指向普通文件")
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dir := filepath.Dir(path)
	if err := prepareSecretDir(dir, reader); err != nil {
		return err
	}
	if filepath.Base(path) != bootstrapFilename {
		reader = ""
	}
	f, err := privateTemp(dir, reader)
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(base64.StdEncoding.EncodeToString(randomToken()) + "\n")
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	// 发布已写完的私密文件。并发首次启动时保留先生成的密钥。
	if err := os.Link(f.Name(), path); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}

func readSecretFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(data) > 4096 {
		return "", errors.New("秘密文件读取失败或长度超限")
	}
	return strings.TrimSpace(string(data)), nil
}

func decodeMasterKey(text string) ([]byte, error) {
	key, err := base64.StdEncoding.Strict().DecodeString(text)
	if err != nil || len(key) != 32 {
		return nil, errors.New("主密钥须为标准 Base64 编码的 32 字节随机数据")
	}
	return key, nil
}

func checkBootstrapToken(token, master string) error {
	if len(token) < 32 || len(token) > 512 || strings.ContainsAny(token, "\r\n") || token == master {
		return errors.New("初始化令牌须独立于主密钥，长度为 32 至 512 字节且仅占一行")
	}
	return nil
}

func provisionSecrets(dir string) error {
	masterPath := filepath.Join(dir, masterFilename)
	bootstrapPath := filepath.Join(dir, bootstrapFilename)
	reader := bootstrapReader(dir)
	for _, path := range []string{masterPath, bootstrapPath} {
		if err := createSecretFile(path, reader); err != nil {
			return errors.New("无法准备秘密文件，请检查目标目录及权限")
		}
	}
	master, err := readSecretFile(masterPath)
	if err != nil {
		return errors.New("无法读取主密钥文件")
	}
	key, err := decodeMasterKey(master)
	if err != nil {
		return err
	}
	clear(key)
	token, err := readSecretFile(bootstrapPath)
	if err != nil {
		return errors.New("无法读取初始化令牌文件")
	}
	return checkBootstrapToken(token, master)
}

func securityFile(path, name string, dev, allowCreate bool) (string, error) {
	if path == "" {
		if !dev {
			return "", fmt.Errorf("请提供独立的 %s 文件", name)
		}
		path = filepath.Join(".local", name)
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) && allowCreate {
			if err := createSecretFile(path, bootstrapReader(".")); err != nil {
				return "", fmt.Errorf("创建开发用 %s 失败", name)
			}
		}
	}
	value, err := readSecretFile(path)
	if err != nil {
		return "", fmt.Errorf("无法读取 %s，请检查挂载或恢复原文件", name)
	}
	return value, nil
}

func prepareSecurity(ctx context.Context, db *sql.DB, options securityOptions, dev bool) (*authService, *vault, error) {
	bound, err := vaultBound(ctx, db)
	if err != nil {
		return nil, nil, err
	}
	text, err := securityFile(options.masterFile, masterFilename, dev, !bound)
	if err != nil {
		return nil, nil, err
	}
	key, err := decodeMasterKey(text)
	if err != nil {
		return nil, nil, err
	}
	defer clear(key)
	needed, err := needsBootstrap(ctx, db)
	if err != nil {
		return nil, nil, err
	}
	var bootstrap string
	if needed {
		bootstrap, err = securityFile(options.bootstrapFile, bootstrapFilename, dev, true)
		if err != nil {
			return nil, nil, err
		}
		if err := checkBootstrapToken(bootstrap, text); err != nil {
			return nil, nil, err
		}
	}
	store, err := newVault(ctx, db, key)
	if err != nil {
		return nil, nil, err
	}
	return newAuthService(db, bootstrap), store, nil
}

func cleanSecurity(ctx context.Context, db *sql.DB, retention time.Duration) error {
	now := time.Now()
	if err := pruneSecurityData(ctx, db, now, retention); err != nil {
		return err
	}
	_, err := db.ExecContext(ctx, "DELETE FROM auth_sessions WHERE expires_at<=?", now.Unix())
	return err
}

func maintainSecurity(ctx context.Context, db *sql.DB, retention time.Duration) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := cleanSecurity(ctx, db, retention); err != nil && ctx.Err() == nil {
				log.Print("访问记录清理失败，将在下一轮重试")
			}
		}
	}
}
