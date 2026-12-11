package main

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation"
	kubejson "sigs.k8s.io/json"
)

const (
	resourcePageSize  = 50
	resourceItemLimit = 5000
	resourcePageBytes = 8 << 20
	resourceReadBytes = 64 << 20
)

var (
	resourceTooLarge = &authProblem{413, "资源列表超过读取上限，无法返回完整结果。命名空间资源可按单个空间查询"}
	resourceChanged  = &authProblem{409, "查询期间授权范围已变更，请刷新列表"}
	resourceExpired  = &authProblem{410, "集群分页快照已过期，请刷新列表"}
	resourceDenied   = &authProblem{403, "集群接入凭据缺少该资源的 Kubernetes list 权限"}
	resourceAuth     = &authProblem{403, "Kubernetes API 未接受集群接入凭据"}
	resourcePageFull = errors.New("单页资源超过读取上限")
)

type resourceListResult struct {
	Items      []resourceRow `json:"items"`
	Columns    []string      `json:"columns"`
	Namespaces []string      `json:"namespaces"`
}

// 发布与列表共用 Kubernetes 版本、复数及作用域。可列举类型由展示列白名单独立决定。
func listResource(kind string) (releaseResource, bool) {
	if _, ok := resourceColumns[kind]; !ok {
		return releaseResource{}, false
	}
	switch kind {
	case "Pod":
		return releaseResource{version: "v1", plural: "pods", namespaced: true}, true
	case "Node":
		return releaseResource{version: "v1", plural: "nodes"}, true
	case "Namespace":
		return releaseResource{version: "v1", plural: "namespaces"}, true
	default:
		r, ok := releaseResources[kind]
		return r, ok
	}
}

type resourceListRead struct {
	service           *inspection
	cluster           int64
	token             []byte
	kind              string
	namespace         string
	resource          releaseResource
	target            *inspectionCluster
	credentialVersion int64
	scope             []string // 规范化的授权并集。单个空字符串表示整集群。
	readBytes         int
}

func parseResourceList(s *inspection, r *http.Request) (*resourceListRead, error) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q["kind"]) != 1 || len(q["clusterId"]) != 1 || len(q["namespace"]) > 1 {
		return nil, badBody
	}
	for key := range q {
		if key != "kind" && key != "clusterId" && key != "namespace" {
			return nil, badBody
		}
	}
	cluster, ok := diagnosticNumberParam(q, "clusterId", 0, 0)
	if !ok || cluster == 0 {
		return nil, &authProblem{400, "clusterId 必须是正整数"}
	}
	kind, ns := q.Get("kind"), q.Get("namespace")
	resource, ok := listResource(kind)
	if !ok {
		return nil, &authProblem{400, "不支持列举该资源类型"}
	}
	if ns != "" && (!resource.namespaced || len(validation.IsDNS1123Label(ns)) != 0) {
		return nil, &authProblem{400, "命名空间无效或该资源属于集群级别"}
	}
	return &resourceListRead{service: s, cluster: cluster, token: cookieToken(r, sessionCookie),
		kind: kind, namespace: ns, resource: resource}, nil
}

// 在同一 SQLite 快照中核对会话、有效组授权和登记身份。最终写入复用此检查，
// 按巡检锁 → 唯一数据库连接的顺序，与撤权和客户端替换确定先后。
func (r *resourceListRead) check(ctx context.Context, deliver func()) error {
	r.service.mu.RLock()
	defer r.service.mu.RUnlock()
	tx, err := r.service.auth.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	user, err := sessionAccount(ctx, tx, r.token)
	if err != nil {
		return err
	}
	if user == nil {
		return notSignedIn
	}
	grants, err := delegationNames(ctx, tx, `SELECT DISTINCT g.namespace FROM group_members m
		JOIN group_scopes g ON g.group_id=m.group_id AND g.active=1
		JOIN clusters c ON c.id=g.cluster_id AND c.status='connected'
		WHERE m.account_id=? AND c.id=? ORDER BY g.namespace LIMIT ?`, user.ID, r.cluster, resourceItemLimit+1)
	if err != nil {
		return err
	}
	if len(grants) == 0 {
		return diagnosticInvisible
	}
	if grants[0] == "" {
		grants = grants[:1]
	} else if !r.resource.namespaced {
		return diagnosticInvisible
	} else if len(grants) > resourceItemLimit {
		return resourceTooLarge
	} else if r.namespace != "" && !slices.Contains(grants, r.namespace) {
		return diagnosticInvisible
	}
	if r.target != nil && !slices.Equal(grants, r.scope) {
		return resourceChanged
	}
	target := r.service.clusters[r.cluster]
	if target == nil || target.client == nil || target.client.lifetime.Err() != nil ||
		target.identity == "" || r.target != nil && r.target != target {
		return sensitiveUnavailable
	}
	var uid string
	var credentialVersion int64
	if err := tx.QueryRowContext(ctx, `SELECT cluster_uid,credential_version FROM clusters WHERE id=?`, r.cluster).Scan(&uid, &credentialVersion); err != nil {
		return err
	}
	if uid != target.identity || target.client.lifetime.Err() != nil || r.target != nil && r.credentialVersion != credentialVersion {
		return sensitiveUnavailable
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.target == nil {
		r.target, r.scope, r.credentialVersion = target, grants, credentialVersion
	}
	if deliver != nil {
		deliver()
	}
	return nil
}

func (r *resourceListRead) verify(ctx context.Context) error {
	if err := r.check(ctx, nil); err != nil {
		return err
	}
	switch err := inspectionIdentity(ctx, r.target.client, r.target.identity); {
	case err == nil:
		return nil
	case errors.Is(err, errClusterAuth), errors.Is(err, errClusterDenied):
		return &authProblem{403, "集群接入凭据无法读取 kube-system 命名空间以核实集群身份"}
	default:
		return sensitiveUnavailable
	}
}

func (s *inspection) registerResources(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/resources", s.serveResources)
}

func (s *inspection) serveResources(w http.ResponseWriter, req *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if req.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		authError(w, &authProblem{405, "请使用 GET 读取资源列表"})
		return
	}
	r, err := parseResourceList(s, req)
	if err == nil {
		err = r.serve(req.Context(), w)
	}
	if err != nil {
		authError(w, err)
	}
}

func (r *resourceListRead) serve(parent context.Context, w http.ResponseWriter) (err error) {
	deadline, stop := context.WithTimeout(parent, 30*time.Second)
	defer stop()
	ctx, cancel := context.WithCancelCause(deadline)
	changes := r.service.auth.scopeChanges()
	if err := r.check(ctx, nil); err != nil {
		cancel(err)
		return err
	}
	// 订阅早于首次鉴权。即使上游停在某一页，撤权和轮换也能中止该请求。
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-ctx.Done():
				return
			case <-r.target.client.lifetime.Done():
				cancel(sensitiveUnavailable)
				return
			case <-r.service.ctx.Done():
				cancel(sensitiveUnavailable)
				return
			case <-changes:
				changes = r.service.auth.scopeChanges()
				if err := r.check(ctx, nil); err != nil {
					cancel(err)
					return
				}
			}
		}
	}()
	defer func() {
		if cause := context.Cause(ctx); err != nil && cause != nil {
			var p *authProblem
			if errors.As(cause, &p) {
				err = p
			} else {
				err = &authProblem{503, "资源列表读取超时或连接已中断，请重试"}
			}
		}
		cancel(nil)
		<-done
	}()
	if err := r.verify(ctx); err != nil {
		return err
	}
	result, err := r.collect(ctx)
	if err != nil {
		return err
	}
	if err := r.verify(ctx); err != nil {
		return err
	}
	body, err := json.Marshal(result)
	if err != nil {
		return err
	}
	if len(body) > resourcePageBytes {
		return resourceTooLarge
	}
	return r.check(ctx, func() {
		controller := http.NewResponseController(w)
		_ = controller.SetWriteDeadline(time.Now().Add(sensitiveWriteTime))
		defer controller.SetWriteDeadline(time.Time{})
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = w.Write(body)
		_ = controller.Flush()
	})
}

func (r *resourceListRead) collect(ctx context.Context) (resourceListResult, error) {
	result := resourceListResult{Items: []resourceRow{}, Columns: resourceColumns[r.kind], Namespaces: []string{}}
	spaces := r.scope
	if r.namespace != "" {
		spaces = []string{r.namespace}
	}
	for _, ns := range spaces {
		err := r.list(ctx, r.kind, r.resource, ns, resourceItemLimit-len(result.Items), func(u *unstructured.Unstructured) {
			result.Items = append(result.Items, projectResourceRow(r.kind, u))
		})
		if err != nil {
			return result, err
		}
	}
	slices.SortFunc(result.Items, func(a, b resourceRow) int {
		return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Name, b.Name))
	})
	switch {
	case r.scope[0] != "":
		result.Namespaces = r.scope
	case r.kind == "Namespace":
		for _, row := range result.Items {
			result.Namespaces = append(result.Namespaces, row.Name)
		}
	default:
		nsResource, _ := listResource("Namespace")
		err := r.list(ctx, "Namespace", nsResource, "", resourceItemLimit, func(u *unstructured.Unstructured) {
			result.Namespaces = append(result.Namespaces, u.GetName())
		})
		if errors.Is(err, resourceDenied) {
			// 可选的选择器不能披露半份命名空间清单，也不能遮住成功读取的业务资源。
			result.Namespaces = []string{}
		} else if err != nil {
			return result, err
		}
		slices.Sort(result.Namespaces)
	}
	return result, nil
}

type resourcePage struct {
	Kind       string `json:"kind"`
	APIVersion string `json:"apiVersion"`
	Metadata   struct {
		ResourceVersion    string `json:"resourceVersion"`
		Continue           string `json:"continue"`
		RemainingItemCount *int64 `json:"remainingItemCount"`
	} `json:"metadata"`
	Items []map[string]any `json:"items"`
}

func (r *resourceListRead) list(ctx context.Context, kind string, resource releaseResource, ns string, remaining int, visit func(*unstructured.Unstructured)) error {
	path := resource.apiPath() + "/" + resource.plural
	if ns != "" {
		if !resource.namespaced || len(validation.IsDNS1123Label(ns)) != 0 {
			return diagnosticInvisible
		}
		path = resource.collection(ns)
	}
	seenCursors := make(map[string]bool)
	seenObjects := make(map[string]bool)
	limit, cursor, version := resourcePageSize, "", ""
	for {
		query := url.Values{"limit": {strconv.Itoa(limit)}}
		if cursor != "" {
			query.Set("continue", cursor)
		}
		page, err := r.getPage(ctx, path+"?"+query.Encode())
		if errors.Is(err, resourcePageFull) {
			if limit == 1 {
				return resourceTooLarge
			}
			limit = max(1, limit/2)
			continue
		}
		if err != nil {
			return err
		}
		meta := page.Metadata
		if page.Kind != kind+"List" || page.APIVersion != resource.version || page.Items == nil {
			return releaseInvalidReply
		}
		if cursor != "" && version != meta.ResourceVersion {
			return releaseInvalidReply
		}
		if meta.Continue != "" && (meta.ResourceVersion == "" || len(meta.Continue) > 16<<10 || seenCursors[meta.Continue]) {
			return releaseInvalidReply
		}
		if n := meta.RemainingItemCount; n != nil && (*n < 0 || meta.Continue == "" && *n > 0) {
			return releaseInvalidReply
		}
		remaining -= len(page.Items)
		if remaining < 0 || meta.RemainingItemCount != nil && *meta.RemainingItemCount > int64(remaining) {
			return resourceTooLarge
		}
		for _, obj := range page.Items {
			u := &unstructured.Unstructured{Object: obj}
			if !validListObject(u, kind, resource, ns) {
				return releaseInvalidReply
			}
			key := u.GetNamespace() + "/" + u.GetName()
			if seenObjects[key] {
				return releaseInvalidReply
			}
			seenObjects[key] = true
			visit(u)
		}
		if meta.Continue == "" {
			return nil
		}
		seenCursors[meta.Continue] = true
		cursor, version = meta.Continue, meta.ResourceVersion
	}
}

func validListObject(u *unstructured.Unstructured, kind string, r releaseResource, ns string) bool {
	// Kubernetes 的类型化 List 可以省略条目的 TypeMeta。显式给出的类型必须匹配外层。
	if v, ok := u.Object["kind"]; ok && v != kind {
		return false
	}
	if v, ok := u.Object["apiVersion"]; ok && v != r.version {
		return false
	}
	if !validReleaseToken(string(u.GetUID())) || len(validation.IsDNS1123Subdomain(u.GetName())) != 0 {
		return false
	}
	actual, present, err := unstructured.NestedString(u.Object, "metadata", "namespace")
	if err != nil {
		return false
	}
	if r.namespaced {
		return present && len(validation.IsDNS1123Label(actual)) == 0 && (ns == "" || actual == ns)
	}
	return actual == "" && (kind != "Namespace" || len(validation.IsDNS1123Label(u.GetName())) == 0)
}

func (r *resourceListRead) getPage(ctx context.Context, path string) (*resourcePage, error) {
	client := r.target.client
	if err := client.limiter.Wait(ctx); err != nil {
		return nil, sensitiveUnavailable
	}
	if err := r.check(ctx, nil); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, client.origin+path, nil)
	if err != nil {
		return nil, releaseInvalidReply
	}
	req.Header.Set("Accept", clusterJSON)
	req.Header.Set("User-Agent", "KubeAtlas")
	resp, err := client.http.Do(req)
	if err != nil {
		return nil, sensitiveUnavailable
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusForbidden:
		return nil, resourceDenied
	case http.StatusUnauthorized:
		return nil, resourceAuth
	case http.StatusNotFound:
		return nil, &authProblem{404, "集群中未找到该资源集合或命名空间"}
	case http.StatusGone:
		return nil, resourceExpired
	case http.StatusTooManyRequests:
		return nil, &authProblem{429, "Kubernetes API 正在限流，请稍后重试"}
	default:
		return nil, sensitiveUnavailable
	}
	typ, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if typ != clusterJSON {
		return nil, releaseInvalidReply
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, resourcePageBytes+1))
	defer clear(data)
	r.readBytes += len(data)
	if r.readBytes > resourceReadBytes {
		return nil, resourceTooLarge
	}
	if len(data) > resourcePageBytes {
		return nil, resourcePageFull
	}
	var page resourcePage
	if err != nil || kubejson.UnmarshalCaseSensitivePreserveInts(data, &page) != nil {
		return nil, releaseInvalidReply
	}
	return &page, nil
}
