package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

const (
	alertMaxGap        = 90 * time.Second
	metricDelay        = 5 * time.Minute
	alertEvidenceLimit = 12
)

const alertsSchema = `
CREATE TABLE alert_series (
	id INTEGER PRIMARY KEY,
	cluster_id INTEGER NOT NULL REFERENCES clusters(id) ON DELETE CASCADE,
	kind TEXT NOT NULL,
	namespace TEXT NOT NULL,
	name TEXT NOT NULL,
	uid TEXT NOT NULL CHECK(uid<>''),
	container TEXT NOT NULL,
	source TEXT NOT NULL CHECK(source IN ('metric','condition')),
	rule TEXT NOT NULL,
	last_at_ns INTEGER NOT NULL,
	since_ns INTEGER,
	CHECK ((kind IN ('Node','Cluster')) = (namespace='')),
	UNIQUE(cluster_id,kind,namespace,uid,container,source,rule)
) STRICT;
CREATE TABLE alert_instances (
	id INTEGER PRIMARY KEY,
	series_id INTEGER NOT NULL REFERENCES alert_series(id) ON DELETE CASCADE,
	started_at_ns INTEGER NOT NULL,
	fired_at_ns INTEGER,
	recovered_at_ns INTEGER,
	summary TEXT NOT NULL,
	CHECK(fired_at_ns IS NULL OR fired_at_ns>=started_at_ns),
	CHECK(recovered_at_ns IS NULL OR (fired_at_ns IS NOT NULL AND recovered_at_ns>=fired_at_ns))
) STRICT;
CREATE UNIQUE INDEX alert_one_open ON alert_instances(series_id) WHERE recovered_at_ns IS NULL;
CREATE INDEX alert_history ON alert_instances(series_id,fired_at_ns);
CREATE TABLE alert_evidence (
	alert_id INTEGER NOT NULL REFERENCES alert_instances(id) ON DELETE CASCADE,
	event_uid TEXT NOT NULL,
	event_type TEXT NOT NULL,
	reason TEXT NOT NULL,
	at_ns INTEGER NOT NULL,
	PRIMARY KEY(alert_id,event_uid)
) STRICT;
CREATE TABLE alert_acknowledgements (
	alert_id INTEGER NOT NULL REFERENCES alert_instances(id) ON DELETE CASCADE,
	account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
	at_ns INTEGER NOT NULL,
	PRIMARY KEY(alert_id,account_id)
) STRICT;`

type alertObservation struct {
	clusterID                             int64
	kind, namespace, name, uid, container string
	source, rule, summary                 string
	at                                    time.Time
	failing                               bool
	delay                                 time.Duration
	evidence                              []overviewEvent
}

func recordMetricAlert(ctx context.Context, tx *sql.Tx, sample metricAlertInput) error {
	metric := strings.ToLower(sample.Metric)
	var label string
	switch metric {
	case "cpu":
		label = "CPU"
	case "memory":
		label = "内存"
	default:
		return nil
	}
	kind := sample.Kind
	if kind == "Container" {
		kind = "Pod"
	}
	if (kind != "Pod" && kind != "Node") || (kind == "Pod") != (sample.Container != "") {
		return nil
	}
	if sample.Usage < 0 || sample.Capacity <= 0 || math.IsNaN(sample.Usage) || math.IsNaN(sample.Capacity) ||
		math.IsInf(sample.Usage, 0) || math.IsInf(sample.Capacity, 0) {
		return nil
	}
	ratio := sample.Usage / sample.Capacity
	return recordAlertObservation(ctx, tx, alertObservation{
		clusterID: sample.ClusterID, kind: kind, namespace: sample.Namespace, name: sample.Name,
		uid: sample.UID, container: sample.Container, source: "metric", rule: metric,
		at: sample.At, failing: ratio >= 0.85, delay: metricDelay,
		summary: fmt.Sprintf("%s 使用率 %.1f%%", label, ratio*100),
	})
}

func recordConditionAlert(ctx context.Context, tx *sql.Tx, observation conditionAlertInput) error {
	return recordAlertObservation(ctx, tx, alertObservation{
		clusterID: observation.ClusterID, kind: observation.Kind, namespace: observation.Namespace,
		name: observation.Name, uid: observation.UID, source: "condition", rule: observation.Rule,
		summary: observation.Summary, at: observation.At, failing: observation.Failing,
		delay: observation.Delay, evidence: observation.Evidence,
	})
}

func recordAlertObservation(ctx context.Context, tx *sql.Tx, o alertObservation) error {
	if o.clusterID <= 0 || o.uid == "" || o.name == "" || o.rule == "" || o.at.IsZero() || o.delay < 0 ||
		(o.kind == "Node" || o.kind == "Cluster") != (o.namespace == "") || o.kind == "" {
		return nil
	}
	at := o.at.UnixNano()
	var seriesID int64
	var since sql.NullInt64
	// 健康样本也保留水位，恢复后回放的旧异常不能开启下一次告警。
	err := tx.QueryRowContext(ctx, `INSERT INTO alert_series
		(cluster_id,kind,namespace,name,uid,container,source,rule,last_at_ns,since_ns)
		VALUES(?,?,?,?,?,?,?,?,?,CASE WHEN ? THEN ? END)
		ON CONFLICT(cluster_id,kind,namespace,uid,container,source,rule) DO UPDATE SET
			last_at_ns=excluded.last_at_ns,
			since_ns=CASE WHEN excluded.since_ns IS NULL THEN NULL
				WHEN excluded.last_at_ns-alert_series.last_at_ns>? THEN excluded.since_ns
				ELSE COALESCE(alert_series.since_ns,excluded.since_ns) END
		WHERE excluded.last_at_ns>alert_series.last_at_ns
		RETURNING id,since_ns`, o.clusterID, o.kind, o.namespace, o.name, o.uid, o.container, o.source, o.rule,
		at, o.failing, at, alertMaxGap.Nanoseconds()).Scan(&seriesID, &since)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	// 连续观测被打断时丢弃尚未触发的候选及其证据。已触发的实例继续保留。
	if !since.Valid || since.Int64 == at {
		if _, err := tx.ExecContext(ctx, `DELETE FROM alert_instances WHERE series_id=? AND fired_at_ns IS NULL`, seriesID); err != nil {
			return err
		}
	}
	var id int64
	if !o.failing {
		err = tx.QueryRowContext(ctx, `UPDATE alert_instances SET recovered_at_ns=?
			WHERE series_id=? AND recovered_at_ns IS NULL RETURNING id`, at, seriesID).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
	} else {
		var firedAt sql.NullInt64
		if o.at.Sub(time.Unix(0, since.Int64)) >= o.delay {
			firedAt = sql.NullInt64{Int64: at, Valid: true}
		}
		err = tx.QueryRowContext(ctx, `INSERT INTO alert_instances(series_id,started_at_ns,fired_at_ns,summary)
			VALUES(?,?,?,?) ON CONFLICT(series_id) WHERE recovered_at_ns IS NULL DO UPDATE SET
				fired_at_ns=COALESCE(alert_instances.fired_at_ns,excluded.fired_at_ns),
				summary=excluded.summary RETURNING id`, seriesID, since.Int64, firedAt, o.summary).Scan(&id)
	}
	if err != nil {
		return err
	}
	if len(o.evidence) == 0 {
		return nil
	}
	for _, event := range o.evidence {
		// 再验一次关联对象 UID，拒绝同名重建前的事件及缺少对象身份的事件。
		if (event.ClusterID != 0 && event.ClusterID != o.clusterID) || event.Kind != o.kind ||
			event.Namespace != o.namespace || event.Name != o.name || event.objectUID != o.uid ||
			event.UID == "" || event.Time.IsZero() {
			continue
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO alert_evidence(alert_id,event_uid,event_type,reason,at_ns)
			VALUES(?,?,?,?,?) ON CONFLICT(alert_id,event_uid) DO UPDATE SET
				event_type=excluded.event_type,reason=excluded.reason,at_ns=excluded.at_ns
			WHERE excluded.at_ns>alert_evidence.at_ns`, id, event.UID, event.Type, event.Reason, event.Time.UnixNano())
		if err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM alert_evidence WHERE alert_id=?1 AND event_uid NOT IN (
		SELECT event_uid FROM alert_evidence WHERE alert_id=?1 ORDER BY at_ns DESC,event_uid LIMIT ?2
	)`, id, alertEvidenceLimit)
	return err
}
