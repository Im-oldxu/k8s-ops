package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"sort"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

const (
	sensitiveRoute       = "/api/inspection/clusters/{id}/namespaces/{namespace}/"
	sensitiveObjectLimit = 4 << 20 // 容纳 1 MiB Secret 的 Base64 及对象元数据。
	sensitiveWriteTime   = time.Second
)

var (
	sensitiveUnavailable = &authProblem{503, "集群连接或身份核验暂不可用"}
	sensitiveInvalid     = &authProblem{502, "集群返回的资源无效或超过读取上限"}
	sensitiveAbsent      = &authProblem{404, "当前范围内未找到指定资源"}
	sensitiveRBAC        = &authProblem{403, "集群接入凭据无权读取此资源"}
)

func (s *inspection) registerSensitive(mux *http.ServeMux) {
	mux.HandleFunc("GET "+sensitiveRoute+"pods/{name}/logs", s.podLogs)
	mux.HandleFunc("GET "+sensitiveRoute+"secrets/{name}", s.secretKeys)
	mux.HandleFunc("POST "+sensitiveRoute+"secrets/{name}/reveal", s.auth.mutation("secret_reveal", s.revealSecret))
}

func sensitiveHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Accel-Buffering", "no")
}

// 每个请求独占一次授权和客户端代次。订阅早于首次鉴权；等待上游时也能响应退出、撤权和轮换。
type sensitiveRead struct {
	service   *inspection
	clusterID int64
	namespace string
	name      string
	token     []byte
	client    *clusterClient
	identity  string
	ctx       context.Context
	cancel    context.CancelCauseFunc
	done      chan struct{}
}

func (s *inspection) startSensitive(ctx context.Context, r *http.Request, token []byte) (*sensitiveRead, error) {
	id, err := pathID(r, "id")
	namespace, name := r.PathValue("namespace"), r.PathValue("name")
	if err != nil || len(validation.IsDNS1123Label(namespace)) != 0 || len(validation.IsDNS1123Subdomain(name)) != 0 {
		return nil, badBody
	}
	changes := s.auth.scopeChanges()
	client, uid, err := s.authorizedTarget(ctx, token, id, namespace)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	read := &sensitiveRead{
		service: s, clusterID: id, namespace: namespace, name: name, token: token,
		client: client, identity: uid, ctx: ctx, cancel: cancel, done: make(chan struct{}),
	}
	go read.watchAccess(changes)
	return read, nil
}

func (r *sensitiveRead) close() {
	r.cancel(context.Canceled)
	<-r.done
}

func (r *sensitiveRead) watchAccess(changes <-chan struct{}) {
	defer close(r.done)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.ctx.Done():
			return
		case <-r.service.ctx.Done():
			r.cancel(sensitiveUnavailable)
			return
		case <-r.client.lifetime.Done():
			r.cancel(sensitiveUnavailable)
			return
		case <-changes:
			changes = r.service.auth.scopeChanges()
		case <-ticker.C: // 自然过期不会触发写入通知。
		}
		if err := r.checkAccess(); err != nil {
			r.cancel(err)
			return
		}
	}
}

func (r *sensitiveRead) checkAccess() error {
	if err := context.Cause(r.ctx); err != nil {
		return err
	}
	client, uid, err := r.service.authorizedTarget(r.ctx, r.token, r.clusterID, r.namespace)
	if err != nil {
		return err
	}
	if client != r.client || uid == "" || uid != r.identity || r.client.lifetime.Err() != nil {
		return sensitiveUnavailable
	}
	return nil
}

func (r *sensitiveRead) verifyIdentity() error {
	if err := r.checkAccess(); err != nil {
		return err
	}
	if err := inspectionIdentity(r.ctx, r.client, r.identity); err != nil {
		return r.problem(sensitiveUnavailable)
	}
	return r.checkAccess()
}

func (r *sensitiveRead) problem(fallback error) error {
	if err := context.Cause(r.ctx); err != nil {
		var problem *authProblem
		if errors.As(err, &problem) {
			return problem
		}
		return sensitiveUnavailable
	}
	return fallback
}

// 只向登记客户端发固定的具名 GET。沿用 TLS、网段限制、认证和禁止重定向的策略。
func (r *sensitiveRead) get(ctx context.Context, path, accept string) (*http.Response, error) {
	if err := r.verifyIdentity(); err != nil {
		return nil, err
	}
	if err := r.client.limiter.Wait(ctx); err != nil {
		return nil, r.problem(sensitiveUnavailable)
	}
	if err := r.checkAccess(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.client.origin+path, nil)
	if err != nil {
		return nil, badBody
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("Cache-Control", "no-store")
	req.Header.Set("User-Agent", "KubeAtlas")
	// 客户端的默认 4 秒总超时适用于普通对象。日志使用外层独立的流时限。
	httpClient := &http.Client{Transport: r.client.http.Transport, CheckRedirect: r.client.http.CheckRedirect}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, r.problem(sensitiveUnavailable)
	}
	return resp, nil
}

func sensitiveStatus(status int) error {
	switch status {
	case http.StatusForbidden, http.StatusUnauthorized:
		return sensitiveRBAC
	case http.StatusNotFound, http.StatusGone:
		return sensitiveAbsent
	default:
		return sensitiveUnavailable
	}
}

type sensitiveObject struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Metadata   struct {
		Namespace string `json:"namespace"`
		Name      string `json:"name"`
		UID       string `json:"uid"`
	} `json:"metadata"`
}

func (r *sensitiveRead) matches(obj sensitiveObject, kind string) bool {
	return obj.APIVersion == "v1" && obj.Kind == kind && obj.Metadata.UID != "" &&
		obj.Metadata.Namespace == r.namespace && obj.Metadata.Name == r.name
}

func (r *sensitiveRead) objectPath(resource string) string {
	return "/api/v1/namespaces/" + r.namespace + "/" + resource + "/" + r.name
}

func (r *sensitiveRead) getObject(resource string, dst any) error {
	ctx, cancel := context.WithTimeout(r.ctx, clusterRequestTimeout)
	defer cancel()
	resp, err := r.get(ctx, r.objectPath(resource), clusterJSON)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return sensitiveStatus(resp.StatusCode)
	}
	typ, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if typ != clusterJSON {
		return sensitiveInvalid
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, sensitiveObjectLimit+1))
	defer clear(raw)
	if err != nil || len(raw) > sensitiveObjectLimit || json.Unmarshal(raw, dst) != nil {
		return r.problem(sensitiveInvalid)
	}
	return nil
}

// 最终鉴权与下发共用 openStore 的唯一 SQLite 连接。撤权事务只能在一个有界写块之前或之后提交。
// 集群访问和上游网络 I/O 均在此区间以外，慢浏览器的写入与 Flush 有单独时限。
func (r *sensitiveRead) deliver(w http.ResponseWriter, action string, write func() error) error {
	// 与指标持久化统一使用 inspection.mu → DB 的顺序，轮换等待写锁时也不会形成环。
	r.service.mu.RLock()
	defer r.service.mu.RUnlock()
	cache := r.service.clusters[r.clusterID]
	if cache == nil || cache.client != r.client || cache.identity != r.identity || r.client.lifetime.Err() != nil {
		return sensitiveUnavailable
	}
	conn, err := r.service.auth.db.Conn(r.ctx)
	if err != nil {
		return r.problem(err)
	}
	defer conn.Close()
	user, err := sessionAccount(r.ctx, conn, r.token)
	if err != nil {
		return err
	}
	if user == nil {
		return notSignedIn
	}
	var allowed bool
	err = conn.QueryRowContext(r.ctx, `SELECT EXISTS (
		SELECT 1 FROM group_members m JOIN group_scopes s ON s.group_id=m.group_id
		JOIN clusters c ON c.id=s.cluster_id WHERE m.account_id=? AND c.id=? AND c.status='connected'
		AND c.cluster_uid=? AND s.active=1 AND (s.namespace='' OR s.namespace=?))`,
		user.ID, r.clusterID, r.identity, r.namespace).Scan(&allowed)
	if err != nil {
		return err
	}
	if !allowed {
		return &authProblem{404, "此范围不可见"}
	}
	if r.client.lifetime.Err() != nil {
		return sensitiveUnavailable
	}
	if err := context.Cause(r.ctx); err != nil {
		return r.problem(err)
	}
	if action != "" {
		if err := recordAudit(r.ctx, conn, user.ID, action, r.clusterID, "success"); err != nil {
			return err
		}
	}
	controller := http.NewResponseController(w)
	_ = controller.SetWriteDeadline(time.Now().Add(sensitiveWriteTime))
	defer controller.SetWriteDeadline(time.Time{})
	if err := write(); err != nil {
		return err
	}
	return controller.Flush()
}

type currentSecret struct {
	sensitiveObject
	Data map[string]json.RawMessage `json:"data"`
}

func (s *currentSecret) discard() {
	for _, raw := range s.Data {
		clear(raw)
	}
	clear(s.Data)
}

func (r *sensitiveRead) readSecret(secret *currentSecret) error {
	if err := r.getObject("secrets", secret); err != nil {
		return err
	}
	if !r.matches(secret.sensitiveObject, "Secret") {
		return sensitiveInvalid
	}
	return r.verifyIdentity()
}

func (s *inspection) secretKeys(w http.ResponseWriter, req *http.Request) {
	sensitiveHeaders(w)
	if req.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		authError(w, &authProblem{405, "请使用 GET 读取键名"})
		return
	}
	if req.URL.RawQuery != "" {
		authError(w, badBody)
		return
	}
	r, err := s.startSensitive(req.Context(), req, cookieToken(req, sessionCookie))
	if err != nil {
		authError(w, err)
		return
	}
	defer r.close()
	var secret currentSecret
	defer secret.discard()
	if err := r.readSecret(&secret); err != nil {
		authError(w, r.problem(err))
		return
	}
	keys := make([]string, 0, len(secret.Data))
	for key := range secret.Data {
		if len(validation.IsConfigMapKey(key)) != 0 {
			authError(w, sensitiveInvalid)
			return
		}
		keys = append(keys, key)
	}
	secret.discard()
	sort.Strings(keys)
	started := false
	err = r.deliver(w, "", func() error {
		started = true
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		return json.NewEncoder(w).Encode(struct {
			Keys []string `json:"keys"`
		}{keys})
	})
	if err != nil && !started {
		authError(w, r.problem(err))
	}
}

func (s *inspection) revealSecret(w http.ResponseWriter, req *http.Request, user *localAccount, token []byte, _ int64) error {
	sensitiveHeaders(w)
	if user == nil {
		return notSignedIn
	}
	var body struct {
		Key     string `json:"key"`
		Confirm bool   `json:"confirm"`
	}
	if err := readAuthBody(w, req, &body); err != nil {
		return err
	}
	if !body.Confirm || len(validation.IsConfigMapKey(body.Key)) != 0 || req.URL.RawQuery != "" {
		return badBody
	}
	r, err := s.startSensitive(req.Context(), req, token)
	if err != nil {
		return err
	}
	defer r.close()
	var secret currentSecret
	defer secret.discard()
	if err := r.readSecret(&secret); err != nil {
		return r.problem(err)
	}
	raw, ok := secret.Data[body.Key]
	if !ok {
		return &authProblem{404, "此 Secret 当前没有这个键，请重新读取键名"}
	}
	// 其余键一直保持为未解码的 JSON，只在本次请求的内存中短暂存在。
	var value []byte
	if len(raw) < 2 || raw[0] != '"' || json.Unmarshal(raw, &value) != nil {
		return sensitiveInvalid
	}
	defer clear(value)
	if len(value) > corev1.MaxSecretSize {
		return sensitiveInvalid
	}
	secret.discard()
	started := false
	err = r.deliver(w, "secret_reveal", func() error {
		started = true
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(http.StatusOK)
		_, err := w.Write(value)
		return err
	})
	if started {
		return nil // 已开始的二进制响应不能再追加 JSON 错误。
	}
	return r.problem(err)
}
