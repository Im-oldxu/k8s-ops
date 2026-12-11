package main

import (
	"context"
	"database/sql"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type alertItem struct {
	ID                     int64           `json:"id"`
	ClusterID              int64           `json:"clusterId"`
	ClusterName            string          `json:"clusterName"`
	Kind                   string          `json:"kind"`
	Namespace              string          `json:"namespace"`
	Name                   string          `json:"name"`
	UID                    string          `json:"uid"`
	Container              string          `json:"container,omitempty"`
	Source                 string          `json:"source"`
	Rule                   string          `json:"rule"`
	Summary                string          `json:"summary"`
	Status                 string          `json:"status"`
	StartedAt              time.Time       `json:"startedAt"`
	TriggeredAt            time.Time       `json:"triggeredAt"`
	LastObservedAt         time.Time       `json:"lastObservedAt"`
	RecoveredAt            *time.Time      `json:"recoveredAt,omitempty"`
	AcknowledgedAt         *time.Time      `json:"acknowledgedAt,omitempty"`
	ObservationInterrupted bool            `json:"observationInterrupted"`
	Evidence               []overviewEvent `json:"evidence"`
}

type alertCounts struct {
	Active         int `json:"active"`
	Unacknowledged int `json:"unacknowledged"`
	Recovered      int `json:"recovered"`
}

type alertList struct {
	Items   []alertItem      `json:"items"`
	Counts  alertCounts      `json:"counts"`
	Total   int              `json:"total"`
	Choices []overviewChoice `json:"choices"`
}

type alertFilter struct {
	clusterID int64
	status    string
	limit     int
	offset    int
}

func parseAlertFilter(q url.Values) (alertFilter, error) {
	f := alertFilter{status: "all", limit: 20}
	for name, values := range q {
		if len(values) != 1 {
			return f, badBody
		}
		value := values[0]
		switch name {
		case "clusterId":
			id, err := strconv.ParseInt(value, 10, 64)
			if err != nil || id < 1 {
				return f, badBody
			}
			f.clusterID = id
		case "status":
			switch value {
			case "all", "active", "unacknowledged", "recovered":
				f.status = value
			default:
				return f, badBody
			}
		case "limit", "offset":
			n, err := strconv.Atoi(value)
			if err != nil || n < 0 {
				return f, badBody
			}
			if name == "limit" {
				if n < 1 || n > 100 {
					return f, badBody
				}
				f.limit = n
			} else {
				f.offset = n
			}
		default:
			return f, badBody
		}
	}
	return f, nil
}

// 列表、统计和按实例确认共用这个权限谓词。多组的重叠授权只匹配一次。
const alertGrants = `WITH grants AS (
	SELECT DISTINCT c.id AS cluster_id,c.name AS cluster_name,g.namespace FROM group_members m
	JOIN group_scopes g ON g.group_id=m.group_id AND g.active=1
	JOIN clusters c ON c.id=g.cluster_id AND c.status='connected' WHERE m.account_id=?1
) `

const visibleAlerts = ` FROM alert_instances a JOIN alert_series s ON s.id=a.series_id
	JOIN clusters c ON c.id=s.cluster_id
	LEFT JOIN alert_acknowledgements k ON k.alert_id=a.id AND k.account_id=?1
	WHERE a.fired_at_ns IS NOT NULL AND (?2=0 OR s.cluster_id=?2) AND EXISTS (
		SELECT 1 FROM grants g WHERE g.cluster_id=s.cluster_id AND (g.namespace='' OR g.namespace=s.namespace)
	) `

func (s *inspection) registerAlerts(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/alerts", s.serveAlerts)
	mux.HandleFunc("POST /api/alerts/{id}/ack", s.auth.mutation("alert_ack", s.acknowledgeAlert))
}

func (s *inspection) serveAlerts(w http.ResponseWriter, r *http.Request) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		authError(w, badBody)
		return
	}
	filter, err := parseAlertFilter(q)
	if err != nil {
		authError(w, err)
		return
	}
	ctx := r.Context()
	tx, err := s.auth.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		authError(w, err)
		return
	}
	defer tx.Rollback()
	actor, err := sessionAccount(ctx, tx, cookieToken(r, sessionCookie))
	if err != nil {
		authError(w, err)
		return
	}
	if actor == nil {
		authError(w, notSignedIn)
		return
	}
	result, err := readAlertList(ctx, tx, actor.ID, filter, time.Now())
	if err != nil {
		authError(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		authError(w, err)
		return
	}
	authJSON(w, http.StatusOK, result)
}

func readAlertList(ctx context.Context, tx *sql.Tx, actor int64, f alertFilter, now time.Time) (alertList, error) {
	result := alertList{Items: []alertItem{}, Choices: []overviewChoice{}}
	choices, err := tx.QueryContext(ctx, alertGrants+`SELECT DISTINCT cluster_id,cluster_name FROM grants ORDER BY cluster_id`, actor)
	if err != nil {
		return result, err
	}
	defer choices.Close()
	allowed := f.clusterID == 0
	for choices.Next() {
		var item overviewChoice
		if err := choices.Scan(&item.ID, &item.Name); err != nil {
			return result, err
		}
		result.Choices = append(result.Choices, item)
		allowed = allowed || item.ID == f.clusterID
	}
	if err := choices.Err(); err != nil {
		return result, err
	}
	if !allowed {
		return result, &authProblem{404, "此范围不可见"}
	}
	counts := &result.Counts
	err = tx.QueryRowContext(ctx, alertGrants+`SELECT count(*) FILTER (WHERE a.recovered_at_ns IS NULL),
		count(*) FILTER (WHERE a.recovered_at_ns IS NULL AND k.at_ns IS NULL),
		count(*) FILTER (WHERE a.recovered_at_ns IS NOT NULL)`+visibleAlerts, actor, f.clusterID).
		Scan(&counts.Active, &counts.Unacknowledged, &counts.Recovered)
	if err != nil {
		return result, err
	}
	result.Total = counts.Active + counts.Recovered
	filterSQL := ""
	switch f.status {
	case "active":
		filterSQL, result.Total = " AND a.recovered_at_ns IS NULL", counts.Active
	case "unacknowledged":
		filterSQL, result.Total = " AND a.recovered_at_ns IS NULL AND k.at_ns IS NULL", counts.Unacknowledged
	case "recovered":
		filterSQL, result.Total = " AND a.recovered_at_ns IS NOT NULL", counts.Recovered
	}
	if f.offset >= result.Total {
		return result, nil
	}
	rows, err := tx.QueryContext(ctx, alertGrants+`SELECT a.id,s.cluster_id,c.name,s.kind,s.namespace,s.name,s.uid,
		s.container,s.source,s.rule,a.summary,a.started_at_ns,a.fired_at_ns,
		COALESCE(a.recovered_at_ns,s.last_at_ns),a.recovered_at_ns,k.at_ns`+visibleAlerts+filterSQL+`
		ORDER BY (a.recovered_at_ns IS NULL) DESC,COALESCE(a.recovered_at_ns,a.fired_at_ns) DESC,a.id DESC
		LIMIT ?3 OFFSET ?4`, actor, f.clusterID, f.limit, f.offset)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		a := alertItem{Status: "active", Evidence: []overviewEvent{}}
		var start, fired, last int64
		var recovered, acknowledged sql.NullInt64
		if err := rows.Scan(&a.ID, &a.ClusterID, &a.ClusterName, &a.Kind, &a.Namespace, &a.Name, &a.UID,
			&a.Container, &a.Source, &a.Rule, &a.Summary, &start, &fired, &last, &recovered, &acknowledged); err != nil {
			return result, err
		}
		a.StartedAt, a.TriggeredAt, a.LastObservedAt = time.Unix(0, start).UTC(), time.Unix(0, fired).UTC(), time.Unix(0, last).UTC()
		if recovered.Valid {
			a.Status, a.RecoveredAt = "recovered", &a.LastObservedAt
		} else {
			a.ObservationInterrupted = now.Sub(a.LastObservedAt) > alertMaxGap
		}
		if acknowledged.Valid {
			at := time.Unix(0, acknowledged.Int64).UTC()
			a.AcknowledgedAt = &at
		}
		result.Items = append(result.Items, a)
	}
	if err := rows.Err(); err != nil {
		return result, err
	}
	return result, readAlertEvidence(ctx, tx, result.Items)
}

// 仅查询本次授权快照中已分页的实例，不再访问可能已删除或被同名重建的资源。
func readAlertEvidence(ctx context.Context, tx *sql.Tx, items []alertItem) error {
	if len(items) == 0 {
		return nil
	}
	ids := make([]any, 0, len(items))
	byID := make(map[int64]*alertItem, len(items))
	for i := range items {
		ids = append(ids, items[i].ID)
		byID[items[i].ID] = &items[i]
	}
	params := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	rows, err := tx.QueryContext(ctx, `SELECT alert_id,event_uid,event_type,reason,at_ns FROM alert_evidence
		WHERE alert_id IN (`+params+`) ORDER BY alert_id,at_ns DESC,event_uid`, ids...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, at int64
		var e overviewEvent
		if err := rows.Scan(&id, &e.UID, &e.Type, &e.Reason, &at); err != nil {
			return err
		}
		item := byID[id]
		e.objectUID = item.UID
		e.ClusterID, e.Kind, e.Name, e.Namespace = item.ClusterID, item.Kind, item.Name, item.Namespace
		e.Time = time.Unix(0, at).UTC()
		item.Evidence = append(item.Evidence, e)
	}
	return rows.Err()
}

func (s *inspection) acknowledgeAlert(w http.ResponseWriter, r *http.Request, user *localAccount, token []byte, id int64) error {
	if user == nil {
		return notSignedIn
	}
	if err := readAuthBody(w, r, &struct{}{}); err != nil {
		return err
	}
	ctx := r.Context()
	tx, err := s.auth.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	actor, err := sessionAccount(ctx, tx, token)
	if err != nil {
		return err
	}
	if actor == nil {
		return notSignedIn
	}
	var visible bool
	if err := tx.QueryRowContext(ctx, alertGrants+`SELECT EXISTS(SELECT 1`+visibleAlerts+`AND a.id=?3)`,
		actor.ID, 0, id).Scan(&visible); err != nil {
		return err
	}
	if !visible {
		return &authProblem{404, "此告警不可见"}
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO alert_acknowledgements(alert_id,account_id,at_ns)
		VALUES(?,?,?) ON CONFLICT(alert_id,account_id) DO NOTHING`, id, actor.ID, time.Now().UnixNano())
	if err != nil {
		return err
	}
	added, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if added != 0 {
		if err := recordAudit(ctx, tx, actor.ID, "alert_ack", id, "success"); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
