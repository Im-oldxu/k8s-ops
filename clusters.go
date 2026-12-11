package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const clusterSchema = `
CREATE TABLE clusters (
	id INTEGER PRIMARY KEY,
	name TEXT NOT NULL,
	endpoint TEXT NOT NULL,
	status TEXT NOT NULL CHECK (status IN ('connected','pending')),
	version TEXT NOT NULL,
	metrics_version TEXT NOT NULL,
	message TEXT NOT NULL,
	checked_at TEXT NOT NULL,
	revision INTEGER NOT NULL CHECK (revision > 0),
	cluster_uid TEXT NOT NULL,
	credential_version INTEGER NOT NULL,
	import_key TEXT UNIQUE,
	CHECK (status='pending' OR endpoint<>''),
	CHECK ((status='connected' AND cluster_uid<>'' AND credential_version>0)
	    OR (status='pending' AND cluster_uid='' AND credential_version=0))
) STRICT;
CREATE UNIQUE INDEX clusters_endpoint ON clusters(endpoint) WHERE endpoint<>'';
`

type clusterRecord struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	Endpoint      string `json:"endpoint"`
	Status        string `json:"status"`
	Version       string `json:"version"`
	Metrics       string `json:"metricsVersion"`
	Message       string `json:"message"`
	CheckedAt     string `json:"checkedAt"`
	Revision      int64  `json:"revision"`
	identity      string
	secretVersion int64
	importKey     string
}

const clusterColumns = `id,name,endpoint,status,version,metrics_version,message,checked_at,revision,cluster_uid,credential_version`

func (c *clusterRecord) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&c.ID, &c.Name, &c.Endpoint, &c.Status, &c.Version, &c.Metrics, &c.Message,
		&c.CheckedAt, &c.Revision, &c.identity, &c.secretVersion)
}

type connectionSecret struct {
	Token      string `json:"token,omitempty"`
	CA         string `json:"ca"`
	ClientCert string `json:"clientCert,omitempty"`
	ClientKey  string `json:"clientKey,omitempty"`
}

func (c connectionSecret) validate() error {
	if c.ClientCert != "" || c.ClientKey != "" {
		if c.Token != "" || c.ClientCert == "" || c.ClientKey == "" || len(c.ClientCert) > 64<<10 || len(c.ClientKey) > 64<<10 {
			return &authProblem{400, "请提供成对的客户端证书和私钥，各最多 64 KiB，并只选一种认证方式"}
		}
	} else if c.Token == "" || len(c.Token) > 16<<10 || strings.IndexFunc(c.Token, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) >= 0 {
		return &authProblem{400, "请提供有效的访问令牌"}
	}
	if strings.TrimSpace(c.CA) == "" || len(c.CA) > 64<<10 {
		return &authProblem{400, "请提供 TLS 验证所需的 PEM 格式 CA 证书，最大 64 KiB"}
	}
	return nil
}

type clusterSlot struct {
	sync.Mutex
	revision int64
	client   *clusterClient
}

type clusterRegistry struct {
	auth    *authService
	vault   *vault
	connect func(context.Context, string, connectionSecret) (*clusterClient, clusterCheck)
	observe func(int64, string, string, *clusterClient)
	mu      sync.Mutex
	slots   map[int64]*clusterSlot
}

func newClusterRegistry(auth *authService, vault *vault, network clusterNetwork) *clusterRegistry {
	return &clusterRegistry{auth: auth, vault: vault, connect: network.connect, slots: make(map[int64]*clusterSlot)}
}

// 只为已有编号创建槽位。同一集群的重验与轮换串行，对其他集群的探测可同时进行。
func (s *clusterRegistry) slot(id int64) *clusterSlot {
	s.mu.Lock()
	defer s.mu.Unlock()
	slot := s.slots[id]
	if slot == nil {
		slot = &clusterSlot{}
		s.slots[id] = slot
	}
	return slot
}

func (s *clusterRegistry) close() {
	s.mu.Lock()
	slots := s.slots
	s.slots = make(map[int64]*clusterSlot)
	s.mu.Unlock()
	for _, slot := range slots {
		slot.Lock()
		if slot.client != nil {
			slot.client.close()
		}
		slot.Unlock()
	}
}

func (s *clusterRegistry) register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/clusters/import/preview", s.auth.adminMutation("import_preview", s.previewImport))
	mux.HandleFunc("POST /api/clusters/import/context", s.auth.adminMutation("cluster_import", s.importContext))
	mux.HandleFunc("GET /api/clusters", s.auth.adminRead(s.list))
	mux.HandleFunc("POST /api/clusters", s.auth.adminMutation("cluster_add", s.create))
	mux.HandleFunc("PUT /api/clusters/{id}/credentials", s.auth.adminMutation("cluster_rotate", s.update(false)))
	mux.HandleFunc("POST /api/clusters/{id}/check", s.auth.adminMutation("cluster_check", s.update(true)))
}

func (s *clusterRegistry) list(w http.ResponseWriter, r *http.Request, _ *localAccount) error {
	rows, err := s.auth.db.QueryContext(r.Context(), `SELECT `+clusterColumns+` FROM clusters ORDER BY id DESC`)
	if err != nil {
		return err
	}
	defer rows.Close()
	clusters := []clusterRecord{}
	for rows.Next() {
		var c clusterRecord
		if err := c.scan(rows); err != nil {
			return err
		}
		clusters = append(clusters, c)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	authJSON(w, 200, map[string]any{"clusters": clusters})
	return nil
}

func (s *clusterRegistry) create(w http.ResponseWriter, r *http.Request, _ *localAccount, token []byte, _ int64) error {
	var input struct {
		Name     string `json:"name"`
		Endpoint string `json:"endpoint"`
		connectionSecret
	}
	if err := readJSONBody(w, r, &input, 256<<10); err != nil {
		return err
	}
	name := strings.TrimSpace(input.Name)
	if name == "" || utf8.RuneCountInString(name) > 64 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return &authProblem{400, "集群名称须为 1～64 个可显示字符"}
	}
	endpoint, err := normalizeClusterEndpoint(input.Endpoint)
	if err != nil {
		return &authProblem{400, "请填写有效的 Kubernetes HTTPS API 地址"}
	}
	if err := input.validate(); err != nil {
		return err
	}
	if err := checkClusterAddress(r.Context(), s.auth.db, endpoint, 0); err != nil {
		return err
	}
	record := clusterRecord{Name: name, Endpoint: endpoint}
	return s.verifyAndSave(w, r, token, &record, input.connectionSecret, "cluster_add", nil)
}

var staleCluster = &authProblem{409, "集群登记已更新，请刷新列表后重试"}

func (s *clusterRegistry) update(recheck bool) authMutation {
	return func(w http.ResponseWriter, r *http.Request, _ *localAccount, token []byte, target int64) error {
		ctx := r.Context()
		var revision int64
		var endpoint string
		var secret connectionSecret
		if recheck {
			var body struct {
				Revision int64 `json:"revision"`
			}
			if err := readAuthBody(w, r, &body); err != nil {
				return err
			}
			revision = body.Revision
		} else {
			var body struct {
				Revision int64  `json:"revision"`
				Endpoint string `json:"endpoint"`
				connectionSecret
			}
			if err := readJSONBody(w, r, &body, 256<<10); err != nil {
				return err
			}
			if err := body.validate(); err != nil {
				return err
			}
			revision, endpoint, secret = body.Revision, body.Endpoint, body.connectionSecret
		}
		if revision < 1 {
			return badBody
		}
		var record clusterRecord
		err := record.scan(s.auth.db.QueryRowContext(ctx, `SELECT `+clusterColumns+` FROM clusters WHERE id=?`, target))
		if errors.Is(err, sql.ErrNoRows) {
			return &authProblem{404, "集群登记不存在"}
		}
		if err != nil {
			return err
		}
		slot := s.slot(target)
		slot.Lock()
		defer slot.Unlock()
		if revision != record.Revision || slot.revision > revision {
			return staleCluster
		}
		if endpoint != "" {
			value, err := normalizeClusterEndpoint(endpoint)
			if err != nil {
				return &authProblem{400, "请填写有效的 Kubernetes HTTPS API 地址"}
			}
			if record.identity != "" && value != record.Endpoint {
				return &authProblem{409, "已接入的集群不能更换 API 地址"}
			}
			record.Endpoint = value
		}
		if record.Endpoint == "" {
			return &authProblem{400, "请为待接入项补充 Kubernetes HTTPS API 地址"}
		}
		action := "cluster_rotate"
		if recheck {
			if record.Status != "connected" {
				return &authProblem{409, "请先补充有效的接入凭据"}
			}
			plaintext, err := s.vault.get(ctx, s.auth.db, clusterCredential, target)
			if err != nil {
				return err
			}
			defer clear(plaintext)
			if err := json.Unmarshal(plaintext, &secret); err != nil {
				return err
			}
			action = "cluster_check"
		}
		return s.verifyAndSave(w, r, token, &record, secret, action, slot)
	}
}

func (s *clusterRegistry) verifyAndSave(w http.ResponseWriter, r *http.Request, token []byte, record *clusterRecord, secret connectionSecret, action string, slot *clusterSlot) error {
	ctx := r.Context()
	if _, err := requireAdmin(ctx, s.auth.db, token); err != nil {
		return err
	}
	var candidate *clusterClient
	var check clusterCheck
	// 导入时已发现缺失地址、外部文件等问题的项直接保存原因，等待管理员修正。
	if action == "cluster_import" && record.Message != "" {
		check.Message = record.Message
	} else {
		candidate, check = s.connect(ctx, record.Endpoint, secret)
	}
	defer func() {
		if candidate != nil {
			candidate.close()
		}
	}()
	if err := ctx.Err(); err != nil {
		return err
	}
	if check.Ready && (candidate == nil || check.Identity == "") {
		return errors.New("集群检查结果不完整")
	}
	if record.identity != "" {
		if !check.Ready {
			return &authProblem{422, check.Message}
		}
		if check.Identity != record.identity {
			return &authProblem{409, "目标集群身份已变化，请核对 API 地址和证书"}
		}
	}
	record.Status = "pending"
	if check.Ready {
		record.Status = "connected"
		record.identity = check.Identity
		if action != "cluster_check" {
			record.secretVersion++
		}
	}
	record.Version, record.Metrics, record.Message = check.Version, check.MetricsVersion, check.Message
	record.CheckedAt = time.Now().UTC().Format(time.RFC3339Nano)

	// 远端检查已结束。登记、密文与审计共享本地事务，提交前再次确认会话有效。
	tx, err := s.auth.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	active, err := requireAdmin(ctx, tx, token)
	if err != nil {
		return err
	}
	code := http.StatusOK
	if err := saveCluster(ctx, tx, record); err != nil {
		return err
	}
	if check.Ready && action != "cluster_check" {
		payload, err := json.Marshal(secret)
		if err != nil {
			return err
		}
		defer clear(payload)
		if err := s.vault.put(ctx, tx, clusterCredential, record.ID, payload, time.Time{}); err != nil {
			return err
		}
	}
	outcome := "success"
	if !check.Ready {
		outcome = "denied"
	}
	if err := recordAudit(ctx, tx, active.ID, action, record.ID, outcome); err != nil {
		return err
	}
	if slot == nil {
		code = http.StatusCreated
		slot = s.slot(record.ID)
		slot.Lock()
		defer slot.Unlock()
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if slot.client != nil {
		slot.client.close()
	}
	slot.client, slot.revision = candidate, record.Revision
	if candidate != nil && s.observe != nil {
		s.observe(record.ID, record.identity, record.Metrics, candidate)
	}
	candidate = nil // 已转交给登记项，后续由轮换或服务退出关闭。
	authJSON(w, code, record)
	return nil
}

func checkClusterAddress(ctx context.Context, q rowReader, endpoint string, id int64) error {
	if endpoint == "" {
		return nil
	}
	var duplicate bool
	if err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM clusters WHERE endpoint=? AND id<>?)`,
		endpoint, id).Scan(&duplicate); err != nil {
		return err
	}
	if duplicate {
		return &authProblem{409, "此 API 地址已有登记，请从列表中打开"}
	}
	return nil
}

func saveCluster(ctx context.Context, tx *sql.Tx, c *clusterRecord) error {
	if err := checkClusterAddress(ctx, tx, c.Endpoint, c.ID); err != nil {
		return err
	}
	if c.ID == 0 {
		c.Revision = 1
		err := tx.QueryRowContext(ctx, `INSERT INTO clusters
			(name,endpoint,status,version,metrics_version,message,checked_at,revision,cluster_uid,credential_version,import_key)
			VALUES(?,?,?,?,?,?,?,?,?,?,NULLIF(?,'')) ON CONFLICT(import_key) DO NOTHING RETURNING id`, c.Name, c.Endpoint, c.Status, c.Version, c.Metrics,
			c.Message, c.CheckedAt, c.Revision, c.identity, c.secretVersion, c.importKey).Scan(&c.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return &authProblem{409, "此导入项已登记，请核对最新列表"}
		}
		return err
	}
	err := tx.QueryRowContext(ctx, `UPDATE clusters SET endpoint=?,status=?,version=?,metrics_version=?,
		message=?,checked_at=?,revision=revision+1,cluster_uid=?,credential_version=?
		WHERE id=? AND revision=? RETURNING revision`, c.Endpoint, c.Status, c.Version, c.Metrics,
		c.Message, c.CheckedAt, c.identity, c.secretVersion, c.ID, c.Revision).Scan(&c.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return staleCluster
	}
	return err
}
