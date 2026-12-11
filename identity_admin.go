package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const identityAdminSchema = `
CREATE TABLE user_groups (
	id INTEGER PRIMARY KEY,
	name TEXT NOT NULL UNIQUE CHECK(length(name) BETWEEN 1 AND 64)
) STRICT;
CREATE TABLE group_members (
	group_id INTEGER NOT NULL REFERENCES user_groups(id) ON DELETE CASCADE,
	account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
	PRIMARY KEY (group_id, account_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX group_members_account ON group_members(account_id, group_id);
` + memberAuditSchema

const memberAuditSchema = `
CREATE TABLE member_audit_accounts (
	event_id INTEGER PRIMARY KEY REFERENCES audit_events(id) ON DELETE CASCADE,
	account_id INTEGER NOT NULL CHECK(account_id > 0)
) STRICT;
`

type identityAccount struct {
	localAccount
	Enabled bool `json:"enabled"`
}

type identityGroup struct {
	ID        int64   `json:"id"`
	Name      string  `json:"name"`
	MemberIDs []int64 `json:"memberIds"`
}

func (a *authService) registerIdentityAdmin(mux *http.ServeMux) {
	a.registerScopes(mux)
	a.registerDelegation(mux)
	mux.HandleFunc("GET /api/accounts", a.adminRead(a.listIdentityAccounts))
	mux.HandleFunc("POST /api/accounts", a.adminMutation("account_create", a.createIdentityAccount))
	mux.HandleFunc("GET /api/groups", a.adminRead(a.listIdentityGroups))
	mux.HandleFunc("POST /api/groups", a.adminMutation("group_create", a.createIdentityGroup))
	mux.HandleFunc("PUT /api/groups/{groupID}/members/{accountID}", a.identityMemberMutation("member_add"))
	mux.HandleFunc("DELETE /api/groups/{groupID}/members/{accountID}", a.identityMemberMutation("member_remove"))
}

func (a *authService) listIdentityAccounts(w http.ResponseWriter, r *http.Request, _ *localAccount) error {
	rows, err := a.db.QueryContext(r.Context(), `SELECT id, username, is_admin, enabled FROM accounts ORDER BY id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	accounts := []identityAccount{}
	for rows.Next() {
		var account identityAccount
		if err := rows.Scan(&account.ID, &account.Username, &account.IsAdmin, &account.Enabled); err != nil {
			return err
		}
		accounts = append(accounts, account)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	authJSON(w, http.StatusOK, map[string][]identityAccount{"accounts": accounts})
	return nil
}

func (a *authService) listIdentityGroups(w http.ResponseWriter, r *http.Request, _ *localAccount) error {
	rows, err := a.db.QueryContext(r.Context(), `SELECT g.id, g.name, m.account_id
		FROM user_groups g LEFT JOIN group_members m ON m.group_id = g.id
		ORDER BY g.id, m.account_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	groups := []identityGroup{}
	for rows.Next() {
		var id int64
		var name string
		var member sql.NullInt64
		if err := rows.Scan(&id, &name, &member); err != nil {
			return err
		}
		if len(groups) == 0 || groups[len(groups)-1].ID != id {
			groups = append(groups, identityGroup{ID: id, Name: name, MemberIDs: []int64{}})
		}
		if member.Valid {
			group := &groups[len(groups)-1]
			group.MemberIDs = append(group.MemberIDs, member.Int64)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	authJSON(w, http.StatusOK, map[string][]identityGroup{"groups": groups})
	return nil
}

// 事务内重新读取管理员会话，使注销、停用及角色变化与业务写入按提交顺序生效。
func (a *authService) writeIdentity(ctx context.Context, token []byte, action string, memberID int64,
	change func(*sql.Tx) (int64, error)) (int64, error) {
	defer a.lockRevocation(action)()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	actor, err := requireAdmin(ctx, tx, token)
	if err != nil {
		return 0, err
	}
	target, err := change(tx)
	if err != nil {
		return 0, err
	}
	if err := recordIdentityChange(ctx, tx, actor.ID, action, target, memberID); err != nil {
		return 0, err
	}
	return target, tx.Commit()
}

func recordIdentityChange(ctx context.Context, tx *sql.Tx, actor int64, action string, target, memberID int64) error {
	if err := recordAudit(ctx, tx, actor, action, target, "success"); err != nil {
		return err
	}
	if memberID != 0 {
		// 主审计的目标是组。用同一事务、同一连接刚插入的事件 ID 关联被变更的账号。
		_, err := tx.ExecContext(ctx, `INSERT INTO member_audit_accounts(event_id, account_id)
			VALUES(last_insert_rowid(), ?)`, memberID)
		return err
	}
	return nil
}

// SQL 仅在指定的唯一键重名时不返回行。其他存储错误仍按服务错误处理。
func insertedIdentityID(row *sql.Row, duplicate string) (int64, error) {
	var id int64
	err := row.Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, &authProblem{http.StatusConflict, duplicate}
	}
	return id, err
}

func (a *authService) createIdentityAccount(w http.ResponseWriter, r *http.Request, _ *localAccount, token []byte, _ int64) error {
	var input struct{ Username, Password string }
	if err := readAuthBody(w, r, &input); err != nil {
		return err
	}
	length := utf8.RuneCountInString(input.Password)
	if !validUsername(input.Username) || length < 12 || length > 128 {
		return &authProblem{http.StatusBadRequest, "账号须为 1～64 个非空白字符，密码须为 12～128 个字符"}
	}
	if !a.acquireHashSlot() {
		return hashBusy
	}
	hash := newPasswordHash(input.Password)
	<-a.hashSlots

	ctx := r.Context()
	id, err := a.writeIdentity(ctx, token, "account_create", 0, func(tx *sql.Tx) (int64, error) {
		return insertedIdentityID(tx.QueryRowContext(ctx, `INSERT INTO accounts(username, password_hash, is_admin)
			VALUES(?, ?, 0) ON CONFLICT(username) DO NOTHING RETURNING id`, input.Username, hash), "账号名已存在")
	})
	if err != nil {
		return err
	}
	authJSON(w, http.StatusCreated, identityAccount{localAccount: localAccount{ID: id, Username: input.Username}, Enabled: true})
	return nil
}

func (a *authService) createIdentityGroup(w http.ResponseWriter, r *http.Request, _ *localAccount, token []byte, _ int64) error {
	var input struct{ Name string }
	if err := readAuthBody(w, r, &input); err != nil {
		return err
	}
	name := strings.TrimSpace(input.Name)
	if name == "" || utf8.RuneCountInString(name) > 64 || strings.IndexFunc(input.Name, unicode.IsControl) >= 0 {
		return &authProblem{http.StatusBadRequest, "组名须为 1～64 个字符，不能含控制字符"}
	}
	ctx := r.Context()
	id, err := a.writeIdentity(ctx, token, "group_create", 0, func(tx *sql.Tx) (int64, error) {
		return insertedIdentityID(tx.QueryRowContext(ctx, `INSERT INTO user_groups(name)
			VALUES(?) ON CONFLICT(name) DO NOTHING RETURNING id`, name), "用户组名称已存在")
	})
	if err != nil {
		return err
	}
	authJSON(w, http.StatusCreated, identityGroup{ID: id, Name: name, MemberIDs: []int64{}})
	return nil
}

func (a *authService) identityMemberMutation(action string) http.HandlerFunc {
	return a.adminMutation(action, func(w http.ResponseWriter, r *http.Request, _ *localAccount, token []byte, _ int64) error {
		groupID, err := strconv.ParseInt(r.PathValue("groupID"), 10, 64)
		if err != nil || groupID <= 0 {
			return badBody
		}
		accountID, err := strconv.ParseInt(r.PathValue("accountID"), 10, 64)
		if err != nil || accountID <= 0 {
			return badBody
		}
		if err := readAuthBody(w, r, &struct{}{}); err != nil {
			return err
		}
		ctx := r.Context()
		_, err = a.writeIdentity(ctx, token, action, accountID, func(tx *sql.Tx) (int64, error) {
			return groupID, changeIdentityMember(ctx, tx, groupID, accountID, action)
		})
		if err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})
}

func changeIdentityMember(ctx context.Context, tx *sql.Tx, groupID, accountID int64, action string) error {
	var groupExists, accountExists bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM user_groups WHERE id = ?),
		EXISTS(SELECT 1 FROM accounts WHERE id = ?)`, groupID, accountID).Scan(&groupExists, &accountExists)
	if err != nil {
		return err
	}
	if !groupExists {
		return &authProblem{http.StatusNotFound, "用户组不存在"}
	}
	if !accountExists {
		return &authProblem{http.StatusNotFound, "账号不存在"}
	}
	var result sql.Result
	if action == "member_add" {
		result, err = tx.ExecContext(ctx, `INSERT INTO group_members(group_id, account_id)
			VALUES(?, ?) ON CONFLICT(group_id, account_id) DO NOTHING`, groupID, accountID)
	} else {
		result, err = tx.ExecContext(ctx, `DELETE FROM group_members WHERE group_id = ? AND account_id = ?`, groupID, accountID)
	}
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil || count == 1 {
		return err
	}
	if action == "member_add" {
		return &authProblem{http.StatusConflict, "账号已是该组成员"}
	}
	return &authProblem{http.StatusNotFound, "账号不在该组中"}
}
