package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"

	"k8s.io/apimachinery/pkg/util/validation"
)

// 空命名空间表示整集群。撤回保留编号，审计中的授权目标始终可追溯。
const groupScopeSchema = `
CREATE TABLE group_scopes (
	id INTEGER PRIMARY KEY,
	group_id INTEGER NOT NULL REFERENCES user_groups(id) ON DELETE CASCADE,
	cluster_id INTEGER NOT NULL REFERENCES clusters(id) ON DELETE CASCADE,
	namespace TEXT NOT NULL CHECK(length(namespace)<=63),
	active INTEGER NOT NULL CHECK(active IN (0,1)),
	UNIQUE(group_id,cluster_id,namespace)
) STRICT;`

type scopeSummary struct {
	ClusterID   int64    `json:"clusterId"`
	ClusterName string   `json:"clusterName"`
	Whole       bool     `json:"wholeCluster"`
	Namespaces  []string `json:"namespaces"`
}

func (a *authService) registerScopes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/groups/{groupID}/scopes", a.adminRead(a.groupScopes))
	mux.HandleFunc("PUT /api/groups/{groupID}/scopes/{clusterID}", a.changeScope(true))
	mux.HandleFunc("DELETE /api/groups/{groupID}/scopes/{clusterID}", a.changeScope(false))
	mux.HandleFunc("GET /api/me/scopes", a.myScopes)
	mux.HandleFunc("GET /api/me/scopes/{clusterID}", a.myScopes)
}

func pathID(r *http.Request, key string) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue(key), 10, 64)
	if err != nil || id < 1 {
		return 0, badBody
	}
	return id, nil
}

func (a *authService) groupScopes(w http.ResponseWriter, r *http.Request, _ *localAccount) error {
	group, err := pathID(r, "groupID")
	if err != nil {
		return err
	}
	ctx := r.Context()
	var exists bool
	if err := a.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM user_groups WHERE id=?)`, group).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return &authProblem{404, "用户组不存在"}
	}
	rows, err := a.db.QueryContext(ctx, `SELECT c.id,c.name,s.namespace FROM clusters c
		LEFT JOIN group_scopes s ON s.cluster_id=c.id AND s.group_id=? AND s.active=1
		WHERE c.status='connected' ORDER BY c.id,s.namespace`, group)
	if err != nil {
		return err
	}
	items, err := collectScopes(rows, false)
	if err == nil {
		authJSON(w, 200, map[string]any{"clusters": items})
	}
	return err
}

func (a *authService) changeScope(grant bool) http.HandlerFunc {
	action := "scope_revoke"
	if grant {
		action = "scope_grant"
	}
	return a.adminMutation(action, func(w http.ResponseWriter, r *http.Request, _ *localAccount, token []byte, group int64) error {
		cluster, err := pathID(r, "clusterID")
		if err != nil {
			return err
		}
		var body struct{ Scope, Namespace string }
		if err := readAuthBody(w, r, &body); err != nil {
			return err
		}
		switch body.Scope {
		case "cluster":
			if body.Namespace != "" {
				return badBody
			}
		case "namespace":
			if len(validation.IsDNS1123Label(body.Namespace)) != 0 {
				return &authProblem{400, "请填写有效的 Kubernetes 命名空间名称"}
			}
		default:
			return &authProblem{400, "请明确选择整集群或指定命名空间"}
		}
		ctx := r.Context()
		_, err = a.writeIdentity(ctx, token, action, 0, func(tx *sql.Tx) (int64, error) {
			return updateGroupScope(ctx, tx, group, cluster, body.Namespace, grant)
		})
		if err == nil {
			w.WriteHeader(http.StatusNoContent)
		}
		return err
	})
}

func updateGroupScope(ctx context.Context, tx *sql.Tx, group, cluster int64, namespace string, grant bool) (int64, error) {
	var eligible bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM user_groups WHERE id=?)
		AND EXISTS(SELECT 1 FROM clusters WHERE id=? AND status='connected')`, group, cluster).Scan(&eligible)
	if err != nil {
		return 0, err
	}
	if !eligible {
		return 0, &authProblem{404, "用户组或已接入集群不存在"}
	}
	if grant {
		return insertedIdentityID(tx.QueryRowContext(ctx, `INSERT INTO group_scopes(group_id,cluster_id,namespace,active)
			VALUES(?,?,?,1) ON CONFLICT(group_id,cluster_id,namespace) DO UPDATE SET active=1
			WHERE group_scopes.active=0 RETURNING id`, group, cluster, namespace), "该组已有这项授权")
	}
	var id int64
	err = tx.QueryRowContext(ctx, `UPDATE group_scopes SET active=0
		WHERE group_id=? AND cluster_id=? AND namespace=? AND active=1 RETURNING id`, group, cluster, namespace).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, &authProblem{404, "这项授权已不存在"}
	}
	return id, err
}

// 身份与授权读取同一数据库快照。单集群直接访问也通过同一条作用域查询。
func (a *authService) myScopes(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var cluster int64
	if r.PathValue("clusterID") != "" {
		var err error
		cluster, err = pathID(r, "clusterID")
		if err != nil {
			authError(w, err)
			return
		}
	}
	items, err := a.visibleScopes(r.Context(), cookieToken(r, sessionCookie), cluster)
	if err != nil {
		authError(w, err)
		return
	}
	if cluster != 0 {
		if len(items) == 0 {
			authError(w, &authProblem{404, "此范围不可见"})
			return
		}
		authJSON(w, 200, items[0])
		return
	}
	authJSON(w, 200, map[string]any{"clusters": items})
}

func (a *authService) visibleScopes(ctx context.Context, token []byte, cluster int64) ([]scopeSummary, error) {
	tx, err := a.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	user, err := sessionAccount(ctx, tx, token)
	if err != nil {
		return nil, err
	}
	if user == nil {
		return nil, notSignedIn
	}
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT c.id,c.name,s.namespace FROM group_members m
		JOIN group_scopes s ON s.group_id=m.group_id AND s.active=1
		JOIN clusters c ON c.id=s.cluster_id AND c.status='connected'
		WHERE m.account_id=? AND (?=0 OR c.id=?) ORDER BY c.id,s.namespace`, user.ID, cluster, cluster)
	if err != nil {
		return nil, err
	}
	return collectScopes(rows, true)
}

func collectScopes(rows *sql.Rows, effective bool) ([]scopeSummary, error) {
	defer rows.Close()
	items := []scopeSummary{}
	for rows.Next() {
		var id int64
		var name string
		var namespace sql.NullString
		if err := rows.Scan(&id, &name, &namespace); err != nil {
			return nil, err
		}
		if len(items) == 0 || items[len(items)-1].ClusterID != id {
			items = append(items, scopeSummary{ClusterID: id, ClusterName: name, Namespaces: []string{}})
		}
		item := &items[len(items)-1]
		if namespace.Valid {
			if namespace.String == "" {
				item.Whole = true
			} else if !effective || !item.Whole {
				item.Namespaces = append(item.Namespaces, namespace.String)
			}
		}
	}
	return items, rows.Err()
}
