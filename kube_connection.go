package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"time"

	"golang.org/x/time/rate"
	"k8s.io/client-go/transport"
)

const (
	clusterCheckTimeout   = 12 * time.Second
	clusterRequestTimeout = 4 * time.Second
	clusterMetricsTimeout = 3 * time.Second
	clusterResponseLimit  = 1 << 20
)

var (
	clusterBearer    = regexp.MustCompile(`^[A-Za-z0-9._~+/-]+=*$`)
	errClusterReply  = errors.New("Kubernetes API 返回了无效或超限的响应")
	errClusterAuth   = errors.New("Kubernetes API 未接受接入凭据")
	errClusterDenied = errors.New("接入凭据缺少所需的 Kubernetes 权限")
	errClusterAbsent = errors.New("Kubernetes API 未提供所请求的资源")
	errClusterTime   = errors.New("连接验证超时")
	errClusterClosed = errors.New("连接验证已取消")
)

type clusterCheck struct {
	Ready          bool
	Version        string
	MetricsVersion string
	Message        string
	Identity       string
}

type clusterClient struct {
	origin    string
	http      *http.Client
	transport *http.Transport
	lifetime  context.Context
	cancel    context.CancelFunc
	limiter   *rate.Limiter
}

func (c *clusterClient) close() {
	if c == nil {
		return
	}
	if c.cancel != nil {
		c.cancel()
	}
	if c.transport != nil {
		c.transport.CloseIdleConnections()
	}
}

func (n clusterNetwork) newClient(endpoint string, secret connectionSecret) (*clusterClient, error) {
	origin, err := normalizeClusterEndpoint(endpoint)
	if err != nil {
		return nil, err
	}
	if err := secret.validate(); err != nil {
		return nil, err
	}
	if secret.Token != "" && !clusterBearer.MatchString(secret.Token) {
		return nil, errors.New("请提供有效的单行 Bearer 令牌")
	}
	u, _ := url.Parse(origin)
	host, port := u.Hostname(), u.Port()
	if port == "" {
		port = "443"
	}
	tlsConfig, err := transport.TLSConfigFor(&transport.Config{
		TLS: transport.TLSConfig{ServerName: host, CAData: []byte(secret.CA)},
	})
	if err != nil {
		return nil, errors.New("无法解析 Kubernetes CA 证书")
	}
	if secret.ClientCert != "" {
		pair, err := tls.X509KeyPair([]byte(secret.ClientCert), []byte(secret.ClientKey))
		if err != nil {
			return nil, errors.New("客户端证书与私钥无法解析或不匹配")
		}
		tlsConfig.Certificates = []tls.Certificate{pair}
	}
	lifetime, cancel := context.WithCancel(context.Background())
	target := net.JoinHostPort(host, port)
	base := &http.Transport{
		TLSClientConfig: tlsConfig, TLSHandshakeTimeout: 3 * time.Second,
		MaxResponseHeaderBytes: 32 << 10, MaxConnsPerHost: len(inspectionResources) + 4,
		ResponseHeaderTimeout: clusterRequestTimeout,
		// 一次探测只发一次请求，也避免闲置 HTTP/1 连接上未经请求的数据进入标准库日志。
		DisableKeepAlives: true, DisableCompression: true,
		// Proxy 保持 nil，TLS 始终验证原始主机名。仅 TCP 拨号使用已核验的 IP。
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			if network != "tcp" || address != target {
				return nil, errClusterNetwork
			}
			dialCtx, stopDial := context.WithCancel(ctx)
			stop := context.AfterFunc(lifetime, stopDial)
			defer stop()
			defer stopDial()
			if lifetime.Err() != nil {
				return nil, errClusterClosed
			}
			return n.dial(dialCtx, host, port)
		},
	}
	var roundTripper http.RoundTripper = base
	if secret.Token != "" {
		roundTripper = transport.NewBearerAuthRoundTripper(secret.Token, base)
	}
	return &clusterClient{
		origin: origin, transport: base, lifetime: lifetime, cancel: cancel,
		limiter: rate.NewLimiter(5, 10),
		http: &http.Client{
			Transport: roundTripper,
			Timeout:   clusterRequestTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

func safeClusterError(err error) error {
	var cert *tls.CertificateVerificationError
	var record tls.RecordHeaderError
	var netErr net.Error
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, errClusterClosed):
		return errClusterClosed
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return errClusterTime
	case errors.Is(err, errClusterNetwork):
		return errClusterNetwork
	case errors.Is(err, errClusterResolve):
		return errClusterResolve
	case errors.As(err, &cert), errors.As(err, &record):
		return errors.New("TLS 验证失败，请检查 CA、证书有效期及 API 主机名")
	default:
		return errors.New("无法建立或完成 Kubernetes HTTPS 连接")
	}
}

// path、accept 和请求体只由下方固定协议调用构造。所有上游错误和响应头留在本层。
func (c *clusterClient) request(ctx context.Context, method, path, accept string, input, output any) error {
	reqCtx, cancel := context.WithTimeout(ctx, clusterRequestTimeout)
	stop := context.AfterFunc(c.lifetime, cancel)
	defer stop()
	defer cancel()
	if c.lifetime.Err() != nil {
		return errClusterClosed
	}
	if err := c.limiter.Wait(reqCtx); err != nil {
		if reqCtx.Err() != nil {
			return safeClusterError(reqCtx.Err())
		}
		return errClusterTime
	}
	var body io.Reader
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			return errClusterReply
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(reqCtx, method, c.origin+path, body)
	if err != nil {
		return errClusterOrigin
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "KubeAtlas")
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if c.lifetime.Err() != nil {
			return errClusterClosed
		}
		return safeClusterError(err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return errClusterAuth
	case resp.StatusCode == http.StatusForbidden:
		return errClusterDenied
	case resp.StatusCode == http.StatusNotFound:
		return errClusterAbsent
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return errors.New("Kubernetes API 返回重定向，请使用最终 HTTPS 地址")
	case resp.StatusCode < 200 || resp.StatusCode >= 300:
		return errors.New("Kubernetes API 请求失败，请检查服务状态")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, clusterResponseLimit+1))
	// 轮换取消客户端时，上游可能同时结束响应。即使传输层读到了 EOF，也应报告取消。
	if c.lifetime.Err() != nil {
		return errClusterClosed
	}
	if reqCtx.Err() != nil {
		return safeClusterError(reqCtx.Err())
	}
	if err != nil {
		return safeClusterError(err)
	}
	if len(data) > clusterResponseLimit || json.Unmarshal(data, output) != nil {
		return errClusterReply
	}
	return nil
}
