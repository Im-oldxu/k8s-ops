package main

import (
	"context"
	"crypto/tls"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

//go:embed web/dist
var webBuild embed.FS

func main() {
	if handled, err := handleMaintenance(os.Args[1:]); handled {
		if err != nil {
			log.Fatal(err)
		}
		return
	}
	address := flag.String("listen", "127.0.0.1:8443", "HTTPS 监听地址")
	dataDir := flag.String("data-dir", "data", "SQLite 本机数据目录")
	certPath := flag.String("tls-cert", "", "PEM 格式的 HTTPS 证书链")
	keyPath := flag.String("tls-key", "", "PEM 格式的 HTTPS 私钥")
	devTLS := flag.Bool("dev-tls", false, "在回环地址上使用临时自签证书")
	clusterCIDRs := flag.String("cluster-cidrs", "", "允许 API Server 使用的管理网段，多个 CIDR 用逗号分隔，默认 IPv4 私网及 IPv6 ULA")
	var security securityOptions
	flag.StringVar(&security.masterFile, "master-key-file", "", "独立挂载的 Base64 主密钥文件")
	flag.StringVar(&security.bootstrapFile, "bootstrap-token-file", "", "首次管理员初始化令牌文件")
	flag.DurationVar(&security.retention, "audit-retention", 0, "审计保留时长，0 表示持续保留")
	flag.DurationVar(&security.releaseRetention, "release-retention", 0, "已结束发布批次的保留时长，0 表示持续保留")
	initDir := flag.String("init-secrets", "", "在指定目录生成独立的主密钥和初始化令牌后退出")
	flag.Parse()
	if *initDir != "" {
		if err := provisionSecrets(*initDir); err != nil {
			log.Fatal(err)
		}
		log.Print("主密钥和初始化令牌文件已就绪")
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *address, *dataDir, *certPath, *keyPath, *devTLS, security, *clusterCIDRs); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, address, dataDir, certPath, keyPath string, devTLS bool, security securityOptions, clusterCIDRs string) error {
	if security.retention < 0 || security.releaseRetention < 0 {
		return errors.New("审计与发布记录保留时长必须大于等于零")
	}
	network, err := parseClusterNetwork(clusterCIDRs)
	if err != nil {
		return err
	}
	cert, err := serverCertificate(certPath, keyPath, devTLS)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	defer listener.Close()
	if devTLS && !listener.Addr().(*net.TCPAddr).IP.IsLoopback() {
		return errors.New("开发证书仅支持本机回环地址，请指定 -listen 127.0.0.1:8443 或提供 TLS 证书和私钥")
	}

	releaseData, err := acquireRuntimeData(dataDir)
	if err != nil {
		return err
	}
	defer releaseData()
	store, err := openStore(ctx, dataDir)
	if err != nil {
		return fmt.Errorf("初始化 SQLite: %w", err)
	}
	defer store.Close()
	auth, vaultStore, err := prepareSecurity(ctx, store, security, devTLS)
	if err != nil {
		return fmt.Errorf("初始化身份与密钥保护: %w", err)
	}
	if err := cleanSecurity(ctx, store, security.retention); err != nil {
		return errors.New("初始化访问记录清理失败")
	}
	maintenanceCtx, cancelMaintenance := context.WithCancel(ctx)
	maintenanceDone := make(chan struct{})
	go func() {
		defer close(maintenanceDone)
		maintainSecurity(maintenanceCtx, store, security.retention)
	}()
	defer func() {
		cancelMaintenance()
		<-maintenanceDone
	}()
	frontend, err := fs.Sub(webBuild, "web/dist")
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	auth.register(mux)
	auth.registerIdentityAdmin(mux)
	clusters := newClusterRegistry(auth, vaultStore, network)
	defer clusters.close()
	clusters.register(mux)
	overview := newInspection(ctx, auth)
	defer overview.close()
	clusters.observe = overview.observe
	if err := clusters.restoreInspection(ctx, network); err != nil {
		return fmt.Errorf("恢复巡检集群登记: %w", err)
	}
	mux.HandleFunc("GET /api/overview", overview.serve)
	overview.registerResources(mux)
	overview.registerDiagnostics(mux)
	overview.registerSensitive(mux)
	overview.registerMetrics(mux)
	overview.registerAlerts(mux)
	releases := newReleaseService(overview, vaultStore, security.releaseRetention)
	releases.register(mux)
	releaseCtx, stopReleases := context.WithCancel(ctx)
	releasesDone := make(chan struct{})
	go func() { defer close(releasesDone); releases.run(releaseCtx) }()
	defer func() { stopReleases(); <-releasesDone }()
	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		readCtx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		initializedAt, err := readInitialization(readCtx, store)
		if err != nil {
			log.Print("读取平台状态失败")
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "平台状态暂不可用"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"initializedAt": initializedAt})
	})
	mux.Handle("GET /", http.FileServerFS(frontend))
	server := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Referrer-Policy", "same-origin")
			w.Header().Set("Content-Security-Policy", "default-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'; object-src 'none'")
			mux.ServeHTTP(w, r)
		}),
		TLSConfig:         &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12},
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	log.Printf("KubeAtlas 正在监听 https://%s", listener.Addr())
	stopped := make(chan error, 1)
	go func() { stopped <- server.ServeTLS(listener, "", "") }()
	select {
	case err := <-stopped:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			_ = server.Close()
			return err
		}
		return nil
	}
}
