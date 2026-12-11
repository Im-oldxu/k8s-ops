package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"k8s.io/apimachinery/pkg/util/validation"
)

type groupReference struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type delegatedGroup struct {
	groupReference
	Namespaces       []string `json:"namespaces"`
	CanManageMembers bool     `json:"canManageMembers"`
	Members          []string `json:"members"`
}

func (a *authService) registerDelegation(mux *http.ServeMux) {
	const groups = "/api/delegations/{clusterID}/groups"
	mux.HandleFunc("GET "+groups, a.readDelegation)
	mux.HandleFunc("GET "+groups+"/{groupID}", a.readDelegation)
	mux.HandleFunc("PUT "+groups+"/{groupID}/namespaces", a.delegateNamespace("scope_grant"))
	mux.HandleFunc("DELETE "+groups+"/{groupID}/namespaces", a.delegateNamespace("scope_revoke"))
	mux.HandleFunc("PUT "+groups+"/{groupID}/members", a.delegateMember("member_add"))
	mux.HandleFunc("DELETE "+groups+"/{groupID}/members", a.delegateMember("member_remove"))
}

// 与具体读写共享同一快照，防止负责人退组或授权收回后依然按旧身份操作。
func (a *authService) withOwnedCluster(r *http.Request, token []byte, work func(tx *sql.Tx, actor, cluster int64) error) error {
	ctx := r.Context()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	user, err := sessionAccount(ctx, tx, token)
	if err != nil {
		return err
	}
	if user == nil {
		return notSignedIn
	}
	cluster, err := pathID(r, "clusterID")
	if err != nil {
		return err
	}
	var owned bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM group_members m JOIN group_scopes s ON s.group_id=m.group_id
		JOIN clusters c ON c.id=s.cluster_id
		WHERE m.account_id=? AND s.cluster_id=? AND s.namespace='' AND s.active=1 AND c.status='connected'
	)`, user.ID, cluster).Scan(&owned)
	if err != nil {
		return err
	}
	if !owned {
		return &authProblem{404, "此集群的授权管理范围不可见"}
	}
	if err := work(tx, user.ID, cluster); err != nil {
		return err
	}
	return tx.Commit()
}

// 至少有一项本集群命名空间授权，并且没有其他生效范围。历史撤权记录不参与判断。
func delegationGroupPolicy(ctx context.Context, tx *sql.Tx, cluster, group int64) (delegatedGroup, error) {
	var item delegatedGroup
	err := tx.QueryRowContext(ctx, `SELECT g.id,g.name,
		EXISTS(SELECT 1 FROM group_scopes s WHERE s.group_id=g.id AND s.active=1 AND s.cluster_id=? AND s.namespace<>'')
		AND NOT EXISTS(SELECT 1 FROM group_scopes s WHERE s.group_id=g.id AND s.active=1 AND (s.cluster_id<>? OR s.namespace=''))
		FROM user_groups g WHERE g.id=?`, cluster, cluster, group).Scan(&item.ID, &item.Name, &item.CanManageMembers)
	if errors.Is(err, sql.ErrNoRows) {
		return item, &authProblem{404, "用户组不存在"}
	}
	return item, err
}

func (a *authService) readDelegation(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var result any
	ctx := r.Context()
	err := a.withOwnedCluster(r, cookieToken(r, sessionCookie), func(tx *sql.Tx, _, cluster int64) error {
		if r.PathValue("groupID") == "" {
			rows, err := tx.QueryContext(ctx, `SELECT id,name FROM user_groups ORDER BY id`)
			if err != nil {
				return err
			}
			defer rows.Close()
			groups := []groupReference{}
			for rows.Next() {
				var g groupReference
				if err := rows.Scan(&g.ID, &g.Name); err != nil {
					return err
				}
				groups = append(groups, g)
			}
			result = map[string]any{"groups": groups}
			return rows.Err()
		}
		group, err := pathID(r, "groupID")
		if err != nil {
			return err
		}
		item, err := delegationGroupPolicy(ctx, tx, cluster, group)
		if err != nil {
			return err
		}
		item.Namespaces, err = delegationNames(ctx, tx, `SELECT namespace FROM group_scopes
			WHERE group_id=? AND cluster_id=? AND active=1 AND namespace<>'' ORDER BY namespace`, group, cluster)
		if err != nil {
			return err
		}
		// 其他组只开放本集群的命名空间操作。成员名册仅返回给有维护权的人。
		if item.CanManageMembers {
			item.Members, err = delegationNames(ctx, tx, `SELECT a.username FROM group_members m
				JOIN accounts a ON a.id=m.account_id WHERE m.group_id=? ORDER BY a.username`, group)
		}
		result = item
		return err
	})
	if err != nil {
		authError(w, err)
		return
	}
	authJSON(w, 200, result)
}

func delegationNames(ctx context.Context, tx *sql.Tx, query string, ids ...any) ([]string, error) {
	rows, err := tx.QueryContext(ctx, query, ids...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

func (a *authService) delegateNamespace(action string) http.HandlerFunc {
	return a.mutation(action, func(w http.ResponseWriter, r *http.Request, user *localAccount, token []byte, group int64) error {
		if user == nil {
			return notSignedIn
		}
		var body struct{ Namespace string }
		if err := readAuthBody(w, r, &body); err != nil {
			return err
		}
		if len(validation.IsDNS1123Label(body.Namespace)) != 0 {
			return &authProblem{400, "请填写有效的 Kubernetes 命名空间名称"}
		}
		defer a.lockRevocation(action)()
		ctx := r.Context()
		err := a.withOwnedCluster(r, token, func(tx *sql.Tx, actor, cluster int64) error {
			target, err := updateGroupScope(ctx, tx, group, cluster, body.Namespace, action == "scope_grant")
			if err != nil {
				return err
			}
			return recordAudit(ctx, tx, actor, action, target, "success")
		})
		if err == nil {
			w.WriteHeader(http.StatusNoContent)
		}
		return err
	})
}

func (a *authService) delegateMember(action string) http.HandlerFunc {
	return a.mutation(action, func(w http.ResponseWriter, r *http.Request, user *localAccount, token []byte, group int64) error {
		if user == nil {
			return notSignedIn
		}
		var body struct{ Username string }
		if err := readAuthBody(w, r, &body); err != nil {
			return err
		}
		if !validUsername(body.Username) {
			return &authProblem{400, "请输入完整的已有账号名"}
		}
		defer a.lockRevocation(action)()
		ctx := r.Context()
		err := a.withOwnedCluster(r, token, func(tx *sql.Tx, actor, cluster int64) error {
			item, err := delegationGroupPolicy(ctx, tx, cluster, group)
			if err != nil {
				return err
			}
			if !item.CanManageMembers {
				return &authProblem{403, "此组的成员由平台管理员维护"}
			}
			var account int64
			err = tx.QueryRowContext(ctx, `SELECT id FROM accounts WHERE username=?`, body.Username).Scan(&account)
			if errors.Is(err, sql.ErrNoRows) {
				return &authProblem{404, "账号不存在"}
			}
			if err != nil {
				return err
			}
			if err := changeIdentityMember(ctx, tx, group, account, action); err != nil {
				return err
			}
			return recordIdentityChange(ctx, tx, actor, action, group, account)
		})
		if err == nil {
			w.WriteHeader(http.StatusNoContent)
		}
		return err
	})
}
