package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"time"

	"sigs.k8s.io/yaml"
)

const releaseSchema = `
CREATE TABLE release_batches (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 actor_id INTEGER NOT NULL REFERENCES accounts(id),
 request_id TEXT NOT NULL,
 digest BLOB NOT NULL CHECK(length(digest)=32),
 created_at_ns INTEGER NOT NULL,
 UNIQUE(actor_id,request_id)
) STRICT;
CREATE TABLE release_targets (
 batch_id INTEGER NOT NULL REFERENCES release_batches(id) ON DELETE CASCADE,
 cluster_id INTEGER NOT NULL,
 default_namespace TEXT NOT NULL,
 PRIMARY KEY(batch_id,cluster_id)
) STRICT;
CREATE TABLE release_items (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 batch_id INTEGER NOT NULL,
 cluster_id INTEGER NOT NULL,
 ordinal INTEGER NOT NULL,
 api_version TEXT NOT NULL,
 kind TEXT NOT NULL,
 name TEXT NOT NULL,
 namespace TEXT NOT NULL,
 mode TEXT NOT NULL,
 status TEXT NOT NULL CHECK(status IN ('pending','sending','submitted','failed','denied','uncertain')),
 reason TEXT NOT NULL DEFAULT '',
 marker TEXT NOT NULL UNIQUE,
 prior_uid TEXT NOT NULL DEFAULT '',
 history BLOB,
 uid TEXT NOT NULL DEFAULT '',
 resource_version TEXT NOT NULL DEFAULT '',
 generation INTEGER NOT NULL DEFAULT 0,
 template_hash TEXT NOT NULL DEFAULT '',
 next_check_ns INTEGER,
 FOREIGN KEY(batch_id,cluster_id) REFERENCES release_targets(batch_id,cluster_id) ON DELETE CASCADE,
 UNIQUE(batch_id,cluster_id,ordinal)
) STRICT;
CREATE INDEX release_items_queue ON release_items(next_check_ns,cluster_id) WHERE next_check_ns IS NOT NULL;
CREATE INDEX release_items_scope ON release_items(cluster_id,namespace,batch_id);
CREATE TABLE release_dependencies (
 item_id INTEGER NOT NULL REFERENCES release_items(id) ON DELETE CASCADE,
 prerequisite_id INTEGER NOT NULL REFERENCES release_items(id) ON DELETE CASCADE,
 PRIMARY KEY(item_id,prerequisite_id)
) STRICT;`

type releaseRequest struct {
	RequestID string            `json:"requestId"`
	Targets   []releaseTarget   `json:"targets"`
	Documents []releaseDocument `json:"documents"`
	Choices   []releaseChoice   `json:"choices"`
	Rollbacks []releaseRollback `json:"rollbacks"`
}

type releaseTarget struct {
	ClusterID int64  `json:"clusterId"`
	Namespace string `json:"namespace"`
}

type releaseDocument struct {
	YAML       string  `json:"yaml"`
	Form       bool    `json:"form"`
	CreateOnly bool    `json:"createOnly,omitempty"`
	ClusterIDs []int64 `json:"clusterIds,omitempty"`
}

type releaseChoice struct {
	ClusterID int64  `json:"clusterId"`
	Ordinal   int    `json:"ordinal"`
	Namespace string `json:"namespace"`
}

type releaseRollback struct {
	ClusterID       int64  `json:"clusterId"`
	Namespace       string `json:"namespace"`
	Name            string `json:"name"`
	UID             string `json:"uid"`
	ResourceVersion string `json:"resourceVersion"`
	Revision        string `json:"revision"`
}

// 计划只从服务端的白名单解析器产生。Manifest 与 Rollback 随项加密，执行结束后删除。
type releaseItem struct {
	ClusterID         int64
	Ordinal           int
	Namespace         string
	DefaultNamespace  string
	ExplicitNamespace string
	APIVersion        string
	Kind              string
	Name              string
	PriorUID          string
	Mode              string
	Issue             string
	Conflict          bool
	Manifest          map[string]any
	Depends           []int
	Rollback          *releaseRollback
}

type releaseReceipt struct {
	UID, ResourceVersion, TemplateHash string
	Generation                         int64
}

type releaseService struct {
	inspection *inspection
	auth       *authService
	vault      *vault
	wake       chan struct{}
	retention  time.Duration
}

func newReleaseService(s *inspection, v *vault, retention time.Duration) *releaseService {
	return &releaseService{inspection: s, auth: s.auth, vault: v, wake: make(chan struct{}, 1), retention: retention}
}

const releaseAuthorization = `EXISTS (SELECT 1 FROM accounts a
JOIN group_members m ON m.account_id=a.id JOIN group_scopes g ON g.group_id=m.group_id AND g.active=1
JOIN clusters c ON c.id=g.cluster_id AND c.status='connected'
WHERE a.id=? AND a.enabled=1 AND g.cluster_id=`

func releaseAllowed(ctx context.Context, db rowReader, actor, cluster int64, namespace string) (bool, error) {
	var allowed bool
	err := db.QueryRowContext(ctx, `SELECT `+releaseAuthorization+`? AND (g.namespace='' OR g.namespace=?))`, actor, cluster, namespace).Scan(&allowed)
	return allowed, err
}

func (s *releaseService) target(ctx context.Context, clusterID int64) (*clusterClient, error) {
	target := s.inspection.cache(clusterID)
	if target == nil || target.client == nil || target.client.lifetime.Err() != nil {
		return nil, &authProblem{503, "集群连接暂不可用"}
	}
	if err := inspectionIdentity(ctx, target.client, target.identity); err != nil {
		return nil, &authProblem{503, "无法核实目标集群身份或连接"}
	}
	return target.client, nil
}

func (s *releaseService) register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/releases/preview", s.auth.mutation("release_preview", s.preview))
	mux.HandleFunc("POST /api/releases", s.auth.mutation("release_submit", s.submit))
	mux.HandleFunc("GET /api/releases", s.list)
	mux.HandleFunc("GET /api/releases/{id}", s.detail)
	mux.HandleFunc("GET /api/releases/revisions", s.revisions)
}

var releaseRequestID = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,128}$`)

func readReleaseRequest(w http.ResponseWriter, r *http.Request) (releaseRequest, error) {
	var req releaseRequest
	if err := readJSONBody(w, r, &req, 2<<20); err != nil {
		return req, err
	}
	if !releaseRequestID.MatchString(req.RequestID) {
		return req, &authProblem{400, "请提供有效的提交标识"}
	}
	return req, nil
}

type releasePreviewItem struct {
	ClusterID         int64  `json:"clusterId"`
	Ordinal           int    `json:"ordinal"`
	Kind              string `json:"kind"`
	Name              string `json:"name"`
	Namespace         string `json:"namespace"`
	DefaultNamespace  string `json:"defaultNamespace"`
	ExplicitNamespace string `json:"explicitNamespace"`
	Conflict          bool   `json:"conflict"`
	Issue             string `json:"issue"`
	Allowed           bool   `json:"allowed"`
	Action            string `json:"action"`
}

func releaseObjectIdentity(ctx context.Context, client *clusterClient, item releaseItem) (string, error) {
	path := releaseResources[item.Kind].collection(item.Namespace) + "/" + item.Name
	var obj struct{ Metadata struct{ Name, Namespace, UID string } }
	err := client.request(ctx, http.MethodGet, path, "application/json;as=PartialObjectMetadata;g=meta.k8s.io;v=v1", nil, &obj)
	if err != nil {
		return "", err
	}
	if obj.Metadata.Name != item.Name || obj.Metadata.Namespace != item.Namespace || !validReleaseToken(obj.Metadata.UID) {
		return "", errClusterReply
	}
	return obj.Metadata.UID, nil
}

func releasePlannedAction(ctx context.Context, client *clusterClient, item releaseItem) string {
	if item.Mode == "rollback" {
		return "rollback"
	}
	if item.Mode == "create" {
		return "create"
	}
	// 具名预览只要求元数据，尤其避免为了判断 Secret 是否存在而读取其值。
	_, err := releaseObjectIdentity(ctx, client, item)
	if errors.Is(err, errClusterAbsent) {
		return "create"
	}
	if err == nil {
		return "update"
	}
	return "unknown"
}

func (s *releaseService) preview(w http.ResponseWriter, r *http.Request, user *localAccount, token []byte, _ int64) error {
	if user == nil {
		return notSignedIn
	}
	req, err := readReleaseRequest(w, r)
	if err != nil {
		return err
	}
	items, err := planRelease(req)
	if err != nil {
		return &authProblem{400, err.Error()}
	}
	ctx := r.Context()
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	clients := make(map[int64]*clusterClient)
	result := make([]releasePreviewItem, 0, len(items))
	for _, item := range items {
		view := releasePreviewItem{ClusterID: item.ClusterID, Ordinal: item.Ordinal, Kind: item.Kind, Name: item.Name, Namespace: item.Namespace,
			DefaultNamespace: item.DefaultNamespace, ExplicitNamespace: item.ExplicitNamespace, Conflict: item.Conflict, Issue: item.Issue}
		if !item.Conflict {
			view.Allowed, err = releaseAllowed(ctx, s.auth.db, user.ID, item.ClusterID, item.Namespace)
			if err != nil {
				return err
			}
			if !view.Allowed {
				view.Issue = "无权发布"
			} else if view.Issue == "" {
				client, seen := clients[item.ClusterID]
				if !seen {
					client, _ = s.target(probeCtx, item.ClusterID)
					clients[item.ClusterID] = client
				}
				view.Action = "unknown"
				if client != nil && probeCtx.Err() == nil {
					view.Action = releasePlannedAction(probeCtx, client, item)
					if item.Kind == "Ingress" {
						if e := validateReleaseBackends(probeCtx, client, item, items); e != nil {
							view.Issue = e.Error()
						}
					}
				}
			}
		}
		result = append(result, view)
	}
	scopes, err := s.auth.visibleScopes(ctx, token, 0)
	if err != nil {
		return err
	}
	visible := make(map[int64]scopeSummary, len(scopes))
	for _, scope := range scopes {
		visible[scope.ClusterID] = scope
	}
	for i := range result {
		item := &result[i]
		if item.Allowed && !diagnosticVisible(visible[item.ClusterID], item.Namespace) {
			item.Allowed = false
			item.Action = ""
			item.Issue = "无权发布"
		}
	}
	authJSON(w, 200, map[string]any{"items": result})
	return nil
}

type releaseSkipped struct {
	ClusterID int64  `json:"clusterId"`
	Ordinal   int    `json:"ordinal"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	Reason    string `json:"reason"`
}

type releaseAccepted struct {
	ID      int64            `json:"id"`
	Skipped []releaseSkipped `json:"skipped"`
}

func (s *releaseService) submit(w http.ResponseWriter, r *http.Request, user *localAccount, token []byte, _ int64) error {
	if user == nil {
		return notSignedIn
	}
	req, err := readReleaseRequest(w, r)
	if err != nil {
		return err
	}
	reply, err := s.accept(r.Context(), token, req)
	if err != nil {
		return err
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
	authJSON(w, http.StatusAccepted, reply)
	return nil
}

func (s *releaseService) accept(ctx context.Context, token []byte, req releaseRequest) (releaseAccepted, error) {
	result := releaseAccepted{Skipped: []releaseSkipped{}}
	items, err := planRelease(req)
	if err != nil {
		return result, &authProblem{400, err.Error()}
	}
	if len(items) == 0 || len(items) > 512 {
		return result, &authProblem{400, "单个批次须包含 1～512 个目标资源项"}
	}
	content, err := json.Marshal(req)
	if err != nil {
		return result, err
	}
	mac := hmac.New(sha256.New, s.vault.requestKey)
	mac.Write(content)
	clear(content)
	digest := mac.Sum(nil)
	tx, err := s.auth.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	user, err := sessionAccount(ctx, tx, token)
	if err != nil {
		return result, err
	}
	if user == nil {
		return result, notSignedIn
	}
	var saved []byte
	err = tx.QueryRowContext(ctx, `SELECT id,digest FROM release_batches WHERE actor_id=? AND request_id=?`, user.ID, req.RequestID).Scan(&result.ID, &saved)
	if err == nil {
		if !hmac.Equal(digest, saved) {
			return result, &authProblem{409, "该提交标识已用于另一份发布内容"}
		}
		var hasHistory bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM release_targets WHERE batch_id=?)`, result.ID).Scan(&hasHistory); err != nil {
			return result, err
		}
		if !hasHistory {
			return result, nil
		}
		// 幂等重试仅回显发起人本次再次提供的输入，避免返回撤权前的集群资料。
		for _, item := range items {
			var denied bool
			err = tx.QueryRowContext(ctx, `SELECT status='denied' FROM release_items WHERE batch_id=? AND cluster_id=? AND ordinal=?`, result.ID, item.ClusterID, item.Ordinal).Scan(&denied)
			if err != nil {
				return result, err
			}
			if denied {
				result.Skipped = append(result.Skipped, skippedRelease(item))
			}
		}
		return result, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return result, err
	}
	now := time.Now()
	err = tx.QueryRowContext(ctx, `INSERT INTO release_batches(actor_id,request_id,digest,created_at_ns) VALUES(?,?,?,?) RETURNING id`, user.ID, req.RequestID, digest, now.UnixNano()).Scan(&result.ID)
	if err != nil {
		return result, err
	}
	type itemKey struct {
		cluster int64
		ordinal int
	}
	ids := make(map[itemKey]int64, len(items))
	for _, item := range items {
		if item.Conflict {
			return result, &authProblem{409, "请先逐项确认有冲突的命名空间"}
		}
		allowed, err := releaseAllowed(ctx, tx, user.ID, item.ClusterID, item.Namespace)
		if err != nil {
			return result, err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO release_targets(batch_id,cluster_id,default_namespace) VALUES(?,?,?) ON CONFLICT DO NOTHING`, result.ID, item.ClusterID, item.DefaultNamespace)
		if err != nil {
			return result, err
		}
		status, reason := "pending", ""
		var due any = now.UnixNano()
		if !allowed {
			status, reason, due = "denied", "无权发布", nil
			result.Skipped = append(result.Skipped, skippedRelease(item))
		} else if item.Issue != "" {
			status, reason, due = "failed", item.Issue, nil
		}
		var id int64
		err = tx.QueryRowContext(ctx, `INSERT INTO release_items(batch_id,cluster_id,ordinal,api_version,kind,name,namespace,mode,status,reason,marker,next_check_ns)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?) RETURNING id`, result.ID, item.ClusterID, item.Ordinal, item.APIVersion, item.Kind, item.Name, item.Namespace, item.Mode, status, reason, base64.RawURLEncoding.EncodeToString(randomToken()), due).Scan(&id)
		if err != nil {
			return result, err
		}
		ids[itemKey{item.ClusterID, item.Ordinal}] = id
		if allowed {
			history, err := s.historyBlob(id, item)
			if err != nil {
				return result, err
			}
			if _, err = tx.ExecContext(ctx, `UPDATE release_items SET history=? WHERE id=?`, history, id); err != nil {
				return result, err
			}
		}
		if status == "pending" {
			plain, err := json.Marshal(item)
			if err != nil {
				return result, err
			}
			err = s.vault.put(ctx, tx, temporaryManifest, id, plain, now.Add(24*time.Hour))
			clear(plain)
			if err != nil {
				return result, err
			}
		}
	}
	for _, item := range items {
		id := ids[itemKey{item.ClusterID, item.Ordinal}]
		for _, ordinal := range item.Depends {
			parent, ok := ids[itemKey{item.ClusterID, ordinal}]
			if !ok || parent == id {
				return result, errors.New("发布依赖无效")
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO release_dependencies VALUES(?,?) ON CONFLICT DO NOTHING`, id, parent); err != nil {
				return result, err
			}
		}
	}
	if err = recordAudit(ctx, tx, user.ID, "release_submit", result.ID, "success"); err != nil {
		return result, err
	}
	return result, tx.Commit()
}

func skippedRelease(item releaseItem) releaseSkipped {
	return releaseSkipped{item.ClusterID, item.Ordinal, item.Kind, item.Name, item.Namespace, "无权发布"}
}

func (s *releaseService) historyBlob(id int64, item releaseItem) ([]byte, error) {
	obj := item.Manifest
	switch {
	case item.Kind == "Secret":
		data := map[string]string{}
		for _, section := range []string{"data", "stringData"} {
			if values, ok := obj[section].(map[string]any); ok {
				for key := range values {
					data[key] = "••••••"
				}
			}
		}
		obj = map[string]any{"apiVersion": "v1", "kind": "Secret", "metadata": map[string]string{"name": item.Name, "namespace": item.Namespace}, "data": data}
	case item.Rollback != nil:
		obj = map[string]any{"kind": item.Kind, "name": item.Name, "namespace": item.Namespace, "revision": item.Rollback.Revision,
			"uid": item.Rollback.UID, "resourceVersion": item.Rollback.ResourceVersion}
	}
	plain, err := yaml.Marshal(obj)
	if err != nil {
		return nil, err
	}
	defer clear(plain)
	return s.vault.aead.Seal(nil, nil, plain, fmt.Appendf(nil, "kubeatlas/release-history/v1/%d", id)), nil
}
