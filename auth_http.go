package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const sessionCookie = "__Host-kubeatlas-session"
const guestCookie = "__Host-kubeatlas-guest"

type authService struct {
	db            *sql.DB
	bootstrapHash [32]byte
	dummyHash     string
	hashSlots     chan struct{}
	scopeMu       sync.Mutex
	scopeChange   chan struct{}
	// 撤权事务与后台最后一次授权检查及发送互斥。集群写入使用有时限的上下文。
	releaseDispatch sync.RWMutex
}

func (a *authService) lockRevocation(action string) func() {
	switch action {
	case "disable", "scope_revoke", "member_remove":
		a.releaseDispatch.Lock()
		return a.releaseDispatch.Unlock
	default:
		return func() {}
	}
}

// 流先订阅，再核实当前授权，避免漏掉订阅与首次校验之间的撤权。
func (a *authService) scopeChanges() <-chan struct{} {
	a.scopeMu.Lock()
	defer a.scopeMu.Unlock()
	if a.scopeChange == nil {
		a.scopeChange = make(chan struct{})
	}
	return a.scopeChange
}

func (a *authService) notifyScopeChange() {
	a.scopeMu.Lock()
	defer a.scopeMu.Unlock()
	if a.scopeChange != nil {
		close(a.scopeChange)
		a.scopeChange = nil
	}
}

type sessionState struct {
	SetupRequired bool          `json:"setupRequired"`
	User          *localAccount `json:"user"`
	CSRFToken     string        `json:"csrfToken"`
}

type authProblem struct {
	status  int
	message string
}

func (p *authProblem) Error() string { return p.message }

var (
	badBody      = &authProblem{400, "请求格式无效"}
	notSignedIn  = &authProblem{401, "请重新登录"}
	badLogin     = &authProblem{401, "账号或密码错误"}
	badOrigin    = &authProblem{403, "请求来源或安全令牌无效，请刷新后重试"}
	forbidden    = &authProblem{403, "当前账号无权执行此操作"}
	alreadySetup = &authProblem{409, "管理员已初始化，请使用账号登录"}
	hashBusy     = &authProblem{429, "当前登录请求较多，请稍后重试"}
)

func newAuthService(db *sql.DB, bootstrapToken string) *authService {
	return &authService{
		db: db, bootstrapHash: sha256.Sum256([]byte(bootstrapToken)),
		dummyHash: newPasswordHash(base64.RawURLEncoding.EncodeToString(randomToken())),
		hashSlots: make(chan struct{}, 2),
	}
}

func cookieToken(r *http.Request, name string) []byte {
	cookie, err := r.Cookie(name)
	if err != nil || len(cookie.Value) != 43 {
		return nil
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(cookie.Value)
	if err != nil || len(raw) != 32 {
		return nil
	}
	return raw
}

func setTokenCookie(w http.ResponseWriter, name string, token []byte, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: base64.RawURLEncoding.EncodeToString(token),
		Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: maxAge})
}

func csrfToken(token []byte) string {
	mac := hmac.New(sha256.New, token)
	mac.Write([]byte("kubeatlas/csrf/v1"))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func sameOrigin(r *http.Request) bool {
	values := r.Header.Values("Origin")
	if r.TLS == nil || len(values) != 1 {
		return false
	}
	origin, err := url.Parse(values[0])
	if err != nil || origin.Scheme != "https" || origin.User != nil || origin.Path != "" ||
		origin.RawQuery != "" || origin.ForceQuery || origin.Fragment != "" || origin.Host == "" {
		return false
	}
	return strings.EqualFold(strings.TrimSuffix(origin.Host, ":443"), strings.TrimSuffix(r.Host, ":443"))
}

func authJSON(w http.ResponseWriter, code int, value any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(value)
}

func authError(w http.ResponseWriter, err error) {
	client := &authProblem{503, "身份服务暂不可用"}
	var specific *authProblem
	if errors.As(err, &specific) {
		client = specific
	}
	authJSON(w, client.status, map[string]string{"error": client.message})
}

func readAuthBody[T any](w http.ResponseWriter, r *http.Request, dst *T) error {
	return readJSONBody(w, r, dst, 16<<10)
}

func readJSONBody[T any](w http.ResponseWriter, r *http.Request, dst *T, limit int64) error {
	typ, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || typ != "application/json" {
		return &authProblem{415, "请使用 JSON 提交请求"}
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	var value *T
	if err := dec.Decode(&value); err != nil || value == nil || dec.Decode(&struct{}{}) != io.EOF {
		return badBody
	}
	*dst = *value
	return nil
}

func (a *authService) session(w http.ResponseWriter, r *http.Request) {
	raw := cookieToken(r, sessionCookie)
	user, err := sessionAccount(r.Context(), a.db, raw)
	if err != nil {
		authError(w, err)
		return
	}
	needed, err := needsBootstrap(r.Context(), a.db)
	if err != nil {
		authError(w, err)
		return
	}
	if user == nil {
		raw = cookieToken(r, guestCookie)
		if raw == nil {
			raw = randomToken()
			setTokenCookie(w, guestCookie, raw, 1800)
		}
	}
	authJSON(w, 200, sessionState{needed, user, csrfToken(raw)})
}

type authMutation func(http.ResponseWriter, *http.Request, *localAccount, []byte, int64) error

func requireAdmin(ctx context.Context, q rowReader, token []byte) (*localAccount, error) {
	user, err := sessionAccount(ctx, q, token)
	if err != nil {
		return nil, err
	}
	if user == nil {
		return nil, notSignedIn
	}
	if !user.IsAdmin {
		return nil, forbidden
	}
	return user, nil
}

func (a *authService) adminRead(read func(http.ResponseWriter, *http.Request, *localAccount) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		user, err := requireAdmin(r.Context(), a.db, cookieToken(r, sessionCookie))
		if err == nil {
			err = read(w, r, user)
		}
		if err != nil {
			authError(w, err)
		}
	}
}

func (a *authService) adminMutation(action string, change authMutation) http.HandlerFunc {
	return a.mutation(action, func(w http.ResponseWriter, r *http.Request, user *localAccount, token []byte, target int64) error {
		if user == nil {
			return notSignedIn
		}
		if !user.IsAdmin {
			return forbidden
		}
		return change(w, r, user, token, target)
	})
}

func (a *authService) mutation(action string, change authMutation) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !sameOrigin(r) {
			authError(w, badOrigin)
			return
		}
		token := cookieToken(r, sessionCookie)
		user, err := sessionAccount(r.Context(), a.db, token)
		if err != nil {
			authError(w, err)
			return
		}
		var actor, target int64
		if user == nil {
			token = cookieToken(r, guestCookie)
		} else {
			actor, target = user.ID, user.ID
		}
		if token == nil || !hmac.Equal([]byte(csrfToken(token)), []byte(r.Header.Get("X-CSRF-Token"))) {
			authError(w, badOrigin)
			return
		}
		targetValue := r.PathValue("id")
		if targetValue == "" {
			targetValue = r.PathValue("groupID")
		}
		if targetValue != "" {
			target, err = strconv.ParseInt(targetValue, 10, 64)
			if err != nil || target <= 0 {
				authError(w, badBody)
				return
			}
		}
		if err = change(w, r, user, token, target); err != nil {
			var p *authProblem
			if errors.As(err, &p) && p.status != 429 {
				if auditErr := recordAudit(r.Context(), a.db, actor, action, target, "denied"); auditErr != nil {
					authError(w, auditErr)
					return
				}
			}
			authError(w, err)
			return
		}
		switch action {
		case "logout", "disable", "member_remove", "scope_revoke":
			a.notifyScopeChange()
		}
	}
}

func (a *authService) acquireHashSlot() bool {
	select {
	case a.hashSlots <- struct{}{}:
		return true
	default:
		return false
	}
}

func (a *authService) bootstrap(w http.ResponseWriter, r *http.Request, _ *localAccount, _ []byte, _ int64) error {
	ctx := r.Context()
	needed, err := needsBootstrap(ctx, a.db)
	if err != nil {
		return err
	}
	if !needed {
		return alreadySetup
	}
	var data struct{ Username, Password, BootstrapToken string }
	if err := readAuthBody(w, r, &data); err != nil {
		return err
	}
	hash := sha256.Sum256([]byte(data.BootstrapToken))
	if data.BootstrapToken == "" || subtle.ConstantTimeCompare(a.bootstrapHash[:], hash[:]) != 1 {
		return &authProblem{403, "初始化令牌无效"}
	}
	length := utf8.RuneCountInString(data.Password)
	if !validUsername(data.Username) || length < 12 || length > 128 {
		return &authProblem{400, "账号须为 1～64 个非空白字符，密码须为 12～128 个字符"}
	}
	if !a.acquireHashSlot() {
		return hashBusy
	}
	defer func() { <-a.hashSlots }()
	passwordHash := newPasswordHash(data.Password)
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// 一次性领取初始化权、创建账号、发会话和成功审计同事务提交。
	res, err := tx.ExecContext(ctx, "UPDATE auth_bootstrap SET completed_at=? WHERE id=1 AND completed_at IS NULL", time.Now().Unix())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return alreadySetup
	}
	res, err = tx.ExecContext(ctx, "INSERT INTO accounts(username,password_hash,is_admin) VALUES(?,?,1)", data.Username, passwordHash)
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	return finishLogin(ctx, tx, w, localAccount{id, data.Username, true}, "bootstrap")
}

func (a *authService) login(w http.ResponseWriter, r *http.Request, signedIn *localAccount, _ []byte, _ int64) error {
	if signedIn != nil {
		return &authProblem{409, "当前浏览器已登录"}
	}
	var data struct{ Username, Password string }
	if err := readAuthBody(w, r, &data); err != nil {
		return err
	}
	if !validUsername(data.Username) || data.Password == "" || utf8.RuneCountInString(data.Password) > 128 {
		return badLogin
	}
	if !a.acquireHashSlot() {
		return hashBusy
	}
	defer func() { <-a.hashSlots }()
	ctx := r.Context()
	var user localAccount
	var encoded string
	err := a.db.QueryRowContext(ctx, "SELECT id, username, is_admin, password_hash FROM accounts WHERE username=? AND enabled=1", data.Username).
		Scan(&user.ID, &user.Username, &user.IsAdmin, &encoded)
	if errors.Is(err, sql.ErrNoRows) {
		encoded = a.dummyHash
	} else if err != nil {
		return err
	}
	if !verifyPassword(data.Password, encoded) || user.ID == 0 {
		return badLogin
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// 慢速密码校验在事务外完成，派发会话前按最新的启用状态和密码再次核对。
	err = tx.QueryRowContext(ctx, "SELECT username,is_admin FROM accounts WHERE id=? AND enabled=1 AND password_hash=?", user.ID, encoded).
		Scan(&user.Username, &user.IsAdmin)
	if errors.Is(err, sql.ErrNoRows) {
		return badLogin
	}
	if err != nil {
		return err
	}
	return finishLogin(ctx, tx, w, user, "login")
}

func finishLogin(ctx context.Context, tx *sql.Tx, w http.ResponseWriter, user localAccount, action string) error {
	token, err := issueSession(ctx, tx, user.ID)
	if err != nil {
		return err
	}
	if err := recordAudit(ctx, tx, user.ID, action, user.ID, "success"); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	setTokenCookie(w, sessionCookie, token, int(sessionTTL.Seconds()))
	setTokenCookie(w, guestCookie, nil, -1)
	authJSON(w, 200, sessionState{false, &user, csrfToken(token)})
	return nil
}

func (a *authService) endAccess(action string) authMutation {
	return func(w http.ResponseWriter, r *http.Request, user *localAccount, token []byte, target int64) error {
		if user == nil {
			return notSignedIn
		}
		if err := readAuthBody(w, r, &struct{}{}); err != nil {
			return err
		}
		defer a.lockRevocation(action)()
		ctx := r.Context()
		tx, err := a.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		active, err := sessionAccount(ctx, tx, token)
		if err != nil {
			return err
		}
		if active == nil {
			return notSignedIn
		}
		if action == "disable" {
			if !active.IsAdmin {
				return forbidden
			}
			if err := disableAccount(ctx, tx, target); err != nil {
				return err
			}
		} else {
			hash := sha256.Sum256(token)
			if _, err := tx.ExecContext(ctx, "DELETE FROM auth_sessions WHERE token_hash=?", hash[:]); err != nil {
				return err
			}
		}
		if err := recordAudit(ctx, tx, active.ID, action, target, "success"); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		if target == active.ID {
			setTokenCookie(w, sessionCookie, nil, -1)
			setTokenCookie(w, guestCookie, nil, -1)
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
}

func disableAccount(ctx context.Context, tx *sql.Tx, target int64) error {
	var isAdmin, enabled bool
	err := tx.QueryRowContext(ctx, "SELECT is_admin,enabled FROM accounts WHERE id=?", target).Scan(&isAdmin, &enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return &authProblem{404, "账号不存在"}
	}
	if err != nil {
		return err
	}
	if enabled && isAdmin {
		var other bool
		err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM accounts WHERE is_admin=1 AND enabled=1 AND id<>?)", target).Scan(&other)
		if err != nil {
			return err
		}
		if !other {
			return &authProblem{409, "至少需要保留一个启用的管理员"}
		}
	}
	_, err = tx.ExecContext(ctx, "UPDATE accounts SET enabled=0 WHERE id=?", target)
	return err
}

func (a *authService) register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/auth/session", a.session)
	mux.HandleFunc("POST /api/auth/bootstrap", a.mutation("bootstrap", a.bootstrap))
	mux.HandleFunc("POST /api/auth/login", a.mutation("login", a.login))
	mux.HandleFunc("POST /api/auth/logout", a.mutation("logout", a.endAccess("logout")))
	mux.HandleFunc("POST /api/accounts/{id}/disable", a.mutation("disable", a.endAccess("disable")))
}
