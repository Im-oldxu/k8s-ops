package main

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/util/validation"
)

const visibleReleaseItem = releaseAuthorization + `i.cluster_id AND (g.namespace='' OR g.namespace=i.namespace))`

type releaseSummary struct {
	ID        int64     `json:"id"`
	CreatedAt time.Time `json:"createdAt"`
	Total     int       `json:"total"`
	Submitted int       `json:"submitted"`
	Failed    int       `json:"failed"`
	Pending   int       `json:"pending"`
}

type releaseRow struct {
	ID          int64  `json:"id"`
	ClusterID   int64  `json:"clusterId"`
	ClusterName string `json:"clusterName"`
	Ordinal     int    `json:"ordinal"`
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Namespace   string `json:"namespace"`
	Mode        string `json:"mode"`
	Status      string `json:"status"`
	Reason      string `json:"reason"`
	UID         string `json:"uid"`
	Manifest    string `json:"manifest"`
	Progress    string `json:"progress"`
	apiVersion  string
	receipt     releaseReceipt
}

type releaseDetail struct {
	releaseSummary
	Items []releaseRow `json:"items"`
}

func (s *releaseService) viewTx(r *http.Request) (*sql.Tx, *localAccount, error) {
	tx, err := s.auth.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, nil, err
	}
	user, err := sessionAccount(r.Context(), tx, cookieToken(r, sessionCookie))
	if err == nil && user == nil {
		err = notSignedIn
	}
	if err != nil {
		tx.Rollback()
		return nil, nil, err
	}
	return tx, user, nil
}

func (s *releaseService) list(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q := r.URL.Query()
	before, valid := diagnosticNumberParam(q, "before", 0, 1<<62)
	limit, validLimit := diagnosticNumberParam(q, "limit", 30, 100)
	if !valid || !validLimit || limit < 1 {
		authError(w, badBody)
		return
	}
	tx, user, err := s.viewTx(r)
	if err != nil {
		authError(w, err)
		return
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(r.Context(), `SELECT b.id,b.created_at_ns,COUNT(*),
		sum(i.status='submitted'),sum(i.status IN ('denied','failed')),sum(i.status IN ('pending','sending','uncertain'))
		FROM release_items i JOIN release_batches b ON b.id=i.batch_id
		WHERE `+visibleReleaseItem+` AND (?=0 OR b.id<?) GROUP BY b.id ORDER BY b.id DESC LIMIT ?`, user.ID, before, before, limit+1)
	if err != nil {
		authError(w, err)
		return
	}
	defer rows.Close()
	batches := []releaseSummary{}
	var nextBefore int64
	for rows.Next() {
		if int64(len(batches)) == limit {
			nextBefore = batches[len(batches)-1].ID
			break
		}
		var item releaseSummary
		var ns int64
		if err = rows.Scan(&item.ID, &ns, &item.Total, &item.Submitted, &item.Failed, &item.Pending); err != nil {
			authError(w, err)
			return
		}
		item.CreatedAt = time.Unix(0, ns).UTC()
		batches = append(batches, item)
	}
	if err = rows.Err(); err != nil {
		authError(w, err)
		return
	}
	authJSON(w, 200, map[string]any{"batches": batches, "nextBefore": nextBefore})
}

func (s *releaseService) detail(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id, err := pathID(r, "id")
	if err != nil {
		authError(w, err)
		return
	}
	items, created, err := s.readHistory(r, id)
	if err != nil {
		authError(w, err)
		return
	}
	s.observeResult(r.Context(), items)
	// 集群进度可能需要多次远端调用。发送结果前重新读取会话和授权，只返回仍可见的项。
	scopes, err := s.auth.visibleScopes(r.Context(), cookieToken(r, sessionCookie), 0)
	if err != nil {
		authError(w, err)
		return
	}
	byCluster := make(map[int64]scopeSummary, len(scopes))
	for _, scope := range scopes {
		byCluster[scope.ClusterID] = scope
	}
	result := releaseDetail{releaseSummary: releaseSummary{ID: id, CreatedAt: created}, Items: []releaseRow{}}
	for _, item := range items {
		scope, ok := byCluster[item.ClusterID]
		if !ok || !diagnosticVisible(scope, item.Namespace) {
			continue
		}
		result.Items = append(result.Items, item)
		result.Total++
		switch item.Status {
		case "submitted":
			result.Submitted++
		case "denied", "failed":
			result.Failed++
		default:
			result.Pending++
		}
	}
	if result.Total == 0 {
		authError(w, &authProblem{404, "此发布批次不可见"})
		return
	}
	authJSON(w, 200, result)
}

func (s *releaseService) readHistory(r *http.Request, id int64) ([]releaseRow, time.Time, error) {
	tx, user, err := s.viewTx(r)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(r.Context(), `SELECT i.id,c.id,c.name,i.ordinal,i.api_version,i.kind,i.name,i.namespace,i.mode,i.status,i.reason,
		i.uid,i.resource_version,i.generation,i.template_hash,i.history,b.created_at_ns FROM release_items i
		JOIN release_batches b ON b.id=i.batch_id JOIN clusters c ON c.id=i.cluster_id
		WHERE i.batch_id=? AND `+visibleReleaseItem+` ORDER BY c.id,i.ordinal`, id, user.ID)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer rows.Close()
	items := []releaseRow{}
	var created int64
	for rows.Next() {
		var row releaseRow
		var blob []byte
		err = rows.Scan(&row.ID, &row.ClusterID, &row.ClusterName, &row.Ordinal, &row.apiVersion, &row.Kind, &row.Name, &row.Namespace, &row.Mode, &row.Status, &row.Reason,
			&row.UID, &row.receipt.ResourceVersion, &row.receipt.Generation, &row.receipt.TemplateHash, &blob, &created)
		if err != nil {
			return nil, time.Time{}, err
		}
		if blob != nil {
			data, err := s.vault.aead.Open(nil, nil, blob, fmt.Appendf(nil, "kubeatlas/release-history/v1/%d", row.ID))
			if err != nil {
				return nil, time.Time{}, err
			}
			row.Manifest = string(data)
			clear(data)
		}
		row.receipt.UID = row.UID
		items = append(items, row)
	}
	if err = rows.Err(); err != nil {
		return nil, time.Time{}, err
	}
	if len(items) == 0 {
		return nil, time.Time{}, &authProblem{404, "此发布批次不可见"}
	}
	return items, time.Unix(0, created).UTC(), nil
}

func (s *releaseService) observeResult(ctx context.Context, items []releaseRow) {
	ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	// 只向需要当前状态的资源发起请求。一批内每个目标集群只核验一次身份。
	byCluster := map[int64][]int{}
	for i := range items {
		row := &items[i]
		if row.Status != "submitted" {
			continue
		}
		switch row.Kind {
		case "Deployment", "StatefulSet", "DaemonSet", "Job", "CronJob", "PersistentVolumeClaim":
			byCluster[row.ClusterID] = append(byCluster[row.ClusterID], i)
		case "NetworkPolicy":
			row.Progress = "API 已接纳网络策略，流量规则由目标集群网络插件执行"
		}
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for id, indexes := range byCluster {
		wg.Go(func() {
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-ctx.Done():
			}
			client, err := s.target(ctx, id)
			for _, index := range indexes {
				row := &items[index]
				if err != nil || ctx.Err() != nil {
					row.Progress = "暂无法读取当前状态"
					continue
				}
				item := releaseItem{ClusterID: id, Kind: row.Kind, APIVersion: row.apiVersion, Name: row.Name, Namespace: row.Namespace}
				row.Progress = releaseProgress(ctx, client, item, row.receipt)
			}
		})
	}
	wg.Wait()
}

func (s *releaseService) revisions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q := r.URL.Query()
	cluster, err := strconv.ParseInt(q.Get("clusterId"), 10, 64)
	namespace, name, uid := q.Get("namespace"), q.Get("name"), q.Get("uid")
	if err != nil || cluster < 1 || len(validation.IsDNS1123Label(namespace)) != 0 || len(validation.IsDNS1123Subdomain(name)) != 0 || len(uid) == 0 || len(uid) > 128 {
		authError(w, badBody)
		return
	}
	token := cookieToken(r, sessionCookie)
	client, identity, err := s.inspection.authorizedTarget(r.Context(), token, cluster, namespace)
	if err != nil {
		authError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	if err = inspectionIdentity(ctx, client, identity); err != nil {
		authError(w, &authProblem{503, "暂时无法核实集群身份"})
		return
	}
	revisions, err := releaseRevisions(ctx, client, namespace, name, uid)
	if err != nil {
		authError(w, err)
		return
	}
	if _, _, err = s.inspection.authorizedTarget(r.Context(), token, cluster, namespace); err != nil {
		authError(w, err)
		return
	}
	authJSON(w, 200, revisions)
}
