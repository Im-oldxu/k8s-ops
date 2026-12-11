package main

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"slices"
	"time"
)

// OBS-08 试运行前待确认的本地候选。重启按同一 Pod 实例各容器计数的
// 实测增量判断。已进入 Failed 终态的 Job 和独立核验失败的集群立即提醒。
type healthPolicy struct {
	persistence, restartWindow time.Duration
	restartThreshold           int64
}

func trialHealthPolicy() healthPolicy {
	return healthPolicy{persistence: 5 * time.Minute, restartWindow: 5 * time.Minute, restartThreshold: 3}
}

const (
	healthPollPeriod   = 5 * time.Second
	healthEvidenceMax  = 5
	healthClusterRule  = "cluster-disconnected"
	healthNodeRule     = "node-not-ready"
	healthPullRule     = "image-pull-failed"
	healthRestartsRule = "pod-restarts"
	healthReplicasRule = "insufficient-replicas"
	healthJobRule      = "job-failed"
)

var healthObjectRules = map[string]string{
	"Node": healthNodeRule, "Pod": healthPullRule, "Deployment": healthReplicasRule,
	"StatefulSet": healthReplicasRule, "DaemonSet": healthReplicasRule, "Job": healthJobRule,
}

type healthObject struct {
	kind, namespace, name, uid string
}

type healthCheck struct {
	healthObject
	rule string
}

type healthFrame struct {
	identity, connection string
	probeAt              time.Time
	epochs               map[string]uint64 // 仅包含完整且可信的资源类型
	objects              map[healthObject]healthProjection
	evidence             map[healthObject][]overviewEvent
}

func (cache *inspectionCluster) healthFrame(id int64) healthFrame {
	cache.mu.RLock()
	defer cache.mu.RUnlock()
	frame := healthFrame{
		identity: cache.identity, connection: cache.connection, probeAt: cache.healthProbeAt,
		epochs: make(map[string]uint64), objects: make(map[healthObject]healthProjection),
		evidence: make(map[healthObject][]overviewEvent),
	}
	if frame.connection != "connected" || frame.probeAt.IsZero() {
		return frame
	}
	for kind, feed := range cache.feeds {
		if feed == nil || kind != "Event" && healthObjectRules[kind] == "" {
			continue
		}
		feed.mu.RLock()
		if feed.state == "current" && feed.objects != nil && !feed.checkpoint.IsZero() {
			if kind == "Event" {
				for _, obj := range feed.objects {
					frame.addEvidence(id, obj)
				}
			} else {
				frame.epochs[kind] = feed.healthEpoch
				for _, obj := range feed.objects {
					key := healthObject{kind, obj.namespace, obj.name, obj.uid}
					frame.objects[key] = obj.health
				}
			}
		}
		feed.mu.RUnlock()
	}
	return frame
}

func (frame *healthFrame) addEvidence(id int64, obj inspectedObject) {
	e := obj.event
	if e == nil || !obj.health.eventValid || e.objectUID == "" || e.UID == "" || e.Name == "" ||
		e.Time.IsZero() || obj.namespace != e.Namespace || healthObjectRules[e.Kind] == "" {
		return
	}
	key := healthObject{e.Kind, e.Namespace, e.Name, e.objectUID}
	item := *e // 摘要只有事件 UID、关联对象、类型、规范化 reason 和时间。
	item.ClusterID = id
	events := frame.evidence[key]
	pos, _ := slices.BinarySearchFunc(events, item, func(a, b overviewEvent) int {
		if order := b.Time.Compare(a.Time); order != 0 {
			return order
		}
		return cmp.Compare(a.UID, b.UID)
	})
	if pos < healthEvidenceMax {
		events = slices.Insert(events, pos, item)
		frame.evidence[key] = events[:min(len(events), healthEvidenceMax)]
	}
}

type restartPoint struct {
	at    time.Time
	total int64
}

type podRestartWindow struct {
	run    uint64
	counts map[string]int64
	points []restartPoint
}

func (w *podRestartWindow) observe(at time.Time, counts map[string]int64, policy healthPolicy) (healthVerdict, int64) {
	if len(counts) == 0 {
		*w = podRestartWindow{}
		return healthUnknown, 0
	}
	var total int64
	for _, count := range counts {
		total += count
	}
	if !continuousRestartCounts(w.counts, counts) {
		w.points = nil
	}
	w.counts = counts // 发布后的投影只读。
	w.points = append(w.points, restartPoint{at, total})
	cutoff := at.Add(-policy.restartWindow)
	// 保留窗口左边的最后一次观测。横跨边界的增量无法确定落在哪一侧。
	for len(w.points) > 1 && !w.points[1].at.After(cutoff) {
		w.points = w.points[1:]
	}
	first := w.points[0]
	inside := first
	if first.at.Before(cutoff) {
		inside = w.points[1]
	}
	if minimum := total - inside.total; minimum >= policy.restartThreshold {
		return healthFailing, minimum
	}
	if !first.at.After(cutoff) && total-first.total < policy.restartThreshold {
		return healthOK, 0
	}
	return healthUnknown, 0
}

type healthObserver struct {
	policy     healthPolicy
	lastSample time.Time
	epochs     map[string]uint64
	restarts   map[healthObject]*podRestartWindow
	stateRuns  map[healthObject]uint64
}

type healthReading struct {
	verdict healthVerdict
	summary string
	delay   time.Duration
}

func (h *healthObserver) evaluate(frame healthFrame, at time.Time) (map[healthCheck]healthReading, map[healthCheck]bool) {
	readings := make(map[healthCheck]healthReading)
	interrupted := make(map[healthCheck]bool)
	nextRestarts := make(map[healthObject]*podRestartWindow)
	nextStateRuns := make(map[healthObject]uint64)
	for obj, projection := range frame.objects {
		rule := healthObjectRules[obj.kind]
		check := healthCheck{obj, rule}
		delay := h.policy.persistence
		if obj.kind == "Job" {
			delay = 0
		}
		readings[check] = healthReading{projection.verdict, projection.summary, delay}
		if last, known := h.stateRuns[obj]; known && last != projection.stateRun {
			interrupted[check] = true
		}
		nextStateRuns[obj] = projection.stateRun
		if obj.kind != "Pod" || len(projection.restarts) == 0 {
			continue
		}
		window := h.restarts[obj]
		if window == nil || window.run != projection.restartRun || h.newStream(frame, "Pod", at) {
			window = &podRestartWindow{run: projection.restartRun}
		}
		verdict, count := window.observe(at, projection.restarts, h.policy)
		nextRestarts[obj] = window
		summary := ""
		if verdict == healthFailing {
			summary = fmt.Sprintf("Pod 最近 %g 分钟内至少重启 %d 次", h.policy.restartWindow.Minutes(), count)
		}
		readings[healthCheck{obj, healthRestartsRule}] = healthReading{verdict: verdict, summary: summary}
	}
	h.restarts, h.stateRuns = nextRestarts, nextStateRuns
	return readings, interrupted
}

func (h *healthObserver) newStream(frame healthFrame, kind string, at time.Time) bool {
	old, known := h.epochs[kind]
	return !known || old != frame.epochs[kind] || at.Sub(h.lastSample) > alertMaxGap
}

type openHealthAlert struct {
	seriesID int64
	fired    bool
}

func openHealthAlerts(ctx context.Context, tx *sql.Tx, clusterID int64, at time.Time) (map[healthCheck]openHealthAlert, error) {
	rows, err := tx.QueryContext(ctx, `SELECT s.id,s.kind,s.namespace,s.name,s.uid,s.rule,a.fired_at_ns IS NOT NULL
		FROM alert_series s JOIN alert_instances a ON a.series_id=s.id
		WHERE s.cluster_id=? AND s.source='condition' AND s.container='' AND a.recovered_at_ns IS NULL
		AND s.last_at_ns<?`, clusterID, at.UnixNano())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	open := make(map[healthCheck]openHealthAlert)
	for rows.Next() {
		var key healthCheck
		var alert openHealthAlert
		if err := rows.Scan(&alert.seriesID, &key.kind, &key.namespace, &key.name, &key.uid, &key.rule, &alert.fired); err != nil {
			return nil, err
		}
		if key.rule == healthObjectRules[key.kind] || key.kind == "Pod" && key.rule == healthRestartsRule ||
			key.kind == "Cluster" && key.rule == healthClusterRule {
			open[key] = alert
		}
	}
	return open, rows.Err()
}

// 丢弃中断前尚未触发的候选与当时的证据；已触发的告警只在明确恢复或
// 完整快照证明原 UID 消失时关闭。所有写入与本轮的新观测在同一事务内。
func interruptPendingHealth(ctx context.Context, tx *sql.Tx, seriesID int64) error {
	if _, err := tx.ExecContext(ctx, `UPDATE alert_series SET since_ns=NULL WHERE id=?`, seriesID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM alert_instances WHERE series_id=? AND fired_at_ns IS NULL`, seriesID)
	return err
}

func (h *healthObserver) reconcile(ctx context.Context, tx *sql.Tx, id int64, frame healthFrame, at time.Time) error {
	if !at.After(h.lastSample) {
		return nil
	}
	open, err := openHealthAlerts(ctx, tx, id, at)
	if err != nil {
		return err
	}
	readings, interrupted := h.evaluate(frame, at)
	for key, alert := range open {
		if key.kind == "Cluster" {
			continue
		}
		_, current := frame.epochs[key.kind]
		projection, present := frame.objects[key.healthObject]
		if current && !present {
			readings[key] = healthReading{verdict: healthOK}
			continue
		}
		newStream := h.newStream(frame, key.kind, at)
		if key.rule == healthObjectRules[key.kind] && !newStream && projection.lastHealthy.After(h.lastSample) && projection.lastHealthy.Before(at) {
			evidence := frame.evidence[key.healthObject]
			if readings[key].verdict == healthFailing {
				// 同一轮看到恢复后再次失败时，后来的事件只属于新一轮。
				for len(evidence) > 0 && evidence[0].Time.After(projection.lastHealthy) {
					evidence = evidence[1:]
				}
			}
			if err := recordConditionAlert(ctx, tx, conditionAlertInput{
				ClusterID: id, Kind: key.kind, Namespace: key.namespace, Name: key.name,
				UID: key.uid, Rule: key.rule, At: projection.lastHealthy, Evidence: evidence,
			}); err != nil {
				return err
			}
			continue
		}
		if !alert.fired && (readings[key].verdict == healthUnknown || interrupted[key] || newStream) {
			if err := interruptPendingHealth(ctx, tx, alert.seriesID); err != nil {
				return err
			}
		}
	}
	for key, reading := range readings {
		_, exists := open[key]
		if reading.verdict == healthUnknown || reading.verdict == healthOK && !exists {
			continue
		}
		if err := recordConditionAlert(ctx, tx, conditionAlertInput{
			ClusterID: id, Kind: key.kind, Namespace: key.namespace, Name: key.name, UID: key.uid, Rule: key.rule,
			Summary: reading.summary, At: at, Failing: reading.verdict == healthFailing, Delay: reading.delay,
			Evidence: frame.evidence[key.healthObject],
		}); err != nil {
			return err
		}
	}
	// 连接结果只取独立身份核验的实际时间。启动检查中、无客户端、缺少
	// Metrics 或单类资源的列表/监听被拒绝，均不能独自产生断连或恢复。
	if !frame.probeAt.IsZero() && frame.identity != "" && (frame.connection == "connected" || frame.connection == "unavailable") {
		failing := frame.connection == "unavailable"
		var name string
		for key := range open {
			if key.kind == "Cluster" && key.uid == frame.identity {
				name = key.name
				break
			}
		}
		if failing && name == "" {
			if err := tx.QueryRowContext(ctx, `SELECT name FROM clusters WHERE id=? AND cluster_uid=?`, id, frame.identity).Scan(&name); err != nil {
				return err
			}
		}
		if name != "" {
			if err := recordConditionAlert(ctx, tx, conditionAlertInput{
				ClusterID: id, Kind: "Cluster", Name: name, UID: frame.identity, Rule: healthClusterRule,
				Summary: "集群独立身份核验失败，连接不可用", At: frame.probeAt, Failing: failing,
			}); err != nil {
				return err
			}
		}
	}
	h.epochs, h.lastSample = frame.epochs, at
	return nil
}

func (s *inspection) healthCycle(ctx context.Context, id int64, cache *inspectionCluster, h *healthObserver, at time.Time) error {
	// 登记代际锁先于 SQLite 写入。资源快照的读锁仅用于复制投影。
	s.mu.RLock()
	defer s.mu.RUnlock()
	if ctx.Err() != nil || s.clusters[id] != cache {
		return context.Canceled
	}
	frame := cache.healthFrame(id)
	tx, err := s.auth.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := h.reconcile(ctx, tx, id, frame, at); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *inspection) observeHealth(ctx context.Context, id int64, cache *inspectionCluster) {
	h := healthObserver{policy: trialHealthPolicy()}
	for ctx.Err() == nil {
		err := s.healthCycle(ctx, id, cache, &h, time.Now().UTC())
		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			return
		}
		if err != nil {
			h = healthObserver{policy: h.policy}
			log.Printf("集群 %d 的状态告警事务失败，将重试：%v", id, err)
		}
		if !waitInspection(ctx, healthPollPeriod) {
			return
		}
	}
}
