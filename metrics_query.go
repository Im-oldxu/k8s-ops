package main

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"
)

type metricFilter struct {
	cluster, target                 int64
	kind, namespace, uid, container string
}

func parseMetricFilter(values url.Values) (metricFilter, error) {
	q := metricFilter{kind: "Pod", namespace: values.Get("namespace"), uid: values.Get("uid"), container: values.Get("container")}
	for key, list := range values {
		if len(list) != 1 || list[0] == "" {
			return q, badBody
		}
		switch key {
		case "clusterId", "targetClusterId":
			id, err := strconv.ParseInt(list[0], 10, 64)
			if err != nil || id <= 0 {
				return q, badBody
			}
			if key == "clusterId" {
				q.cluster = id
			} else {
				q.target = id
			}
		case "kind":
			q.kind = list[0]
		case "namespace", "uid", "container":
			if len(list[0]) > 253 {
				return q, badBody
			}
		default:
			return q, badBody
		}
	}
	if q.kind != "Node" && q.kind != "Pod" || q.kind == "Node" && (q.namespace != "" || q.container != "") ||
		q.kind == "Pod" && (q.uid != "") != (q.container != "") || q.container != "" && q.namespace == "" ||
		(q.target != 0) != (q.namespace != "" || q.uid != "") || q.target != 0 && q.cluster != 0 && q.target != q.cluster {
		return q, badBody
	}
	return q, nil
}

func (q metricFilter) includes(o metricObject) bool {
	return (q.target == 0 || o.ClusterID == q.target) && (q.namespace == "" || o.Namespace == q.namespace) &&
		(q.uid == "" || o.UID == q.uid && o.Container == q.container)
}

type metricChoice struct {
	metricObject
	ClusterName string `json:"clusterName"`
	Live        bool   `json:"live"`
}

// 汇总时间为贡献样本的最早和最晚来源时间；对象点另外返回原始窗口和当时的分母。
type metricPoint struct {
	At            time.Time `json:"at"`
	FirstAt       time.Time `json:"firstAt"`
	Value         float64   `json:"value"`
	Sources       int       `json:"sources"`
	Capacity      *float64  `json:"capacity,omitempty"`
	WindowSeconds float64   `json:"windowSeconds,omitempty"`
	BreakBefore   bool      `json:"breakBefore,omitempty"`
}

type metricSeries struct {
	Current *metricPoint  `json:"current"`
	Points  []metricPoint `json:"points"`
}

type metricResult struct {
	AsOf         time.Time      `json:"asOf"`
	Kind         string         `json:"kind"`
	CanViewNodes bool           `json:"canViewNodes"`
	LiveSources  *int           `json:"liveSources"`
	Objects      []metricChoice `json:"objects"`
	CPU          metricSeries   `json:"cpu"`
	Memory       metricSeries   `json:"memory"`
}

func (s *inspection) serveMetrics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	params, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		authError(w, badBody)
		return
	}
	q, err := parseMetricFilter(params)
	if err != nil {
		authError(w, err)
		return
	}
	scopes, err := s.auth.visibleScopes(r.Context(), cookieToken(r, sessionCookie), q.cluster)
	if err != nil {
		authError(w, err)
		return
	}
	view, err := s.readMetrics(r.Context(), q, scopes, time.Now().UTC())
	if err != nil {
		authError(w, err)
		return
	}
	authJSON(w, http.StatusOK, view)
}

// visibleScopes 已合并重叠的组授权。两条互斥的索引范围扫描在任何计数、排序、汇总之前裁剪作用域。
const metricReadColumns = `SELECT m.cluster_id,m.namespace,m.name,m.uid,m.container,m.at_ns,m.window_ns,
	m.cpu_cores,m.memory_bytes,m.cpu_limit_cores,m.memory_limit_bytes FROM grants g CROSS JOIN metric_samples m
	WHERE m.cluster_id=g.cluster_id AND m.kind=?2 AND m.at_ns BETWEEN ?3 AND ?4 AND `

const metricReadSQL = `WITH grants AS MATERIALIZED (
	SELECT json_extract(value,'$[0]') AS cluster_id,json_extract(value,'$[1]') AS namespace FROM json_each(?1)
) ` + metricReadColumns + `g.namespace='' UNION ALL ` + metricReadColumns + `g.namespace<>'' AND m.namespace=g.namespace ORDER BY at_ns`

func (s *inspection) readMetrics(ctx context.Context, q metricFilter, scopes []scopeSummary, now time.Time) (metricResult, error) {
	result := metricResult{Kind: q.kind, AsOf: now, Objects: []metricChoice{},
		CPU: metricSeries{Points: []metricPoint{}}, Memory: metricSeries{Points: []metricPoint{}}}
	hidden := &authProblem{404, "此范围不可见"}
	if q.cluster != 0 && len(scopes) == 0 {
		return result, hidden
	}
	names := make(map[int64]string)
	objects := make(map[metricObject]bool) // true 表示该实例仍在已追平的资源缓存中。
	var grants [][2]any
	knownLive := true
	for _, scope := range scopes {
		result.CanViewNodes = result.CanViewNodes || scope.Whole
		if q.kind == "Node" && !scope.Whole {
			continue
		}
		names[scope.ClusterID] = scope.ClusterName
		if scope.Whole {
			grants = append(grants, [2]any{scope.ClusterID, ""})
		} else {
			for _, ns := range scope.Namespaces {
				grants = append(grants, [2]any{scope.ClusterID, ns})
			}
		}
		current := currentMetricObjects(s.cache(scope.ClusterID), q.kind, func(live map[string]inspectedObject) {
			for _, obj := range live {
				if !scope.Whole && !slices.Contains(scope.Namespaces, obj.namespace) {
					continue
				}
				key := metricObject{ClusterID: scope.ClusterID, Namespace: obj.namespace, Name: obj.name, UID: obj.uid}
				if q.kind == "Node" {
					objects[key] = true
				} else {
					for container := range obj.usage.containers {
						key.Container = container
						objects[key] = true
					}
				}
			}
		})
		if !current && (q.target == 0 || scope.ClusterID == q.target) {
			knownLive = false
		}
	}
	if q.kind == "Node" && !result.CanViewNodes {
		return result, hidden
	}
	if len(grants) > 0 {
		access, err := json.Marshal(grants)
		if err != nil {
			return result, err
		}
		rows, err := s.auth.db.QueryContext(ctx, metricReadSQL, string(access), q.kind, now.Add(-metricsRetention).UnixNano(), now.UnixNano())
		if err != nil {
			return result, err
		}
		defer rows.Close()
		if err := readMetricSeries(rows, q, objects, &result); err != nil {
			return result, err
		}
	}
	selected, live := false, 0
	for key, current := range objects {
		result.Objects = append(result.Objects, metricChoice{metricObject: key, ClusterName: names[key.ClusterID], Live: current})
		if q.includes(key) {
			selected = true
			if current {
				live++
			}
		}
	}
	if q.target != 0 && !selected {
		return result, hidden
	}
	if knownLive {
		result.LiveSources = &live
	}
	slices.SortFunc(result.Objects, func(a, b metricChoice) int {
		return cmp.Or(cmp.Compare(a.ClusterID, b.ClusterID), cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Name, b.Name),
			cmp.Compare(a.UID, b.UID), cmp.Compare(a.Container, b.Container))
	})
	return result, nil
}

// 按来源时刻顺序处理，只在内存中保留当前分钟与当前用量所需的对象读数。
func readMetricSeries(rows *sql.Rows, q metricFilter, objects map[metricObject]bool, view *metricResult) error {
	trend := metricTrend{object: q.uid != "", cpu: &view.CPU, memory: &view.Memory}
	bucket := make(map[metricObject]metricSample)
	current := make(map[metricObject]metricSample)
	var bucketNS int64
	for rows.Next() {
		var row metricSample
		var at, window int64
		if err := rows.Scan(&row.ClusterID, &row.Namespace, &row.Name, &row.UID, &row.Container, &at, &window,
			&row.usage.cpu, &row.usage.memory, &row.capacity.cpu, &row.capacity.memory); err != nil {
			return err
		}
		key := row.metricObject
		isLive, exists := objects[key]
		if !exists {
			objects[key] = false
		}
		if !q.includes(key) {
			continue
		}
		row.at, row.window = time.Unix(0, at).UTC(), time.Duration(window)
		if isLive && !row.at.Before(view.AsOf.Add(-metricsGap)) {
			current[key] = row
		}
		period := at
		if !trend.object {
			period = row.at.Truncate(metricsInterval).UnixNano()
			// 一分钟内同一位置重建，只取最新实例；单对象查询始终按 UID 分开。
			key.UID = ""
		}
		if len(bucket) > 0 && period != bucketNS {
			trend.append(bucket)
			clear(bucket)
		}
		bucketNS = period
		bucket[key] = row
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(bucket) > 0 {
		trend.append(bucket)
	}
	view.CPU.Current, _ = summarizeMetric(current, true, trend.object, nil)
	view.Memory.Current, _ = summarizeMetric(current, false, trend.object, nil)
	return nil
}

type metricTrend struct {
	object                   bool
	cpu, memory              *metricSeries
	previousCPU, previousMem map[metricObject]time.Time
}

func (t *metricTrend) append(bucket map[metricObject]metricSample) {
	cpu, contributors := summarizeMetric(bucket, true, t.object, t.previousCPU)
	if cpu != nil {
		t.cpu.Points = append(t.cpu.Points, *cpu)
	}
	t.previousCPU = contributors
	memory, contributors := summarizeMetric(bucket, false, t.object, t.previousMem)
	if memory != nil {
		t.memory.Points = append(t.memory.Points, *memory)
	}
	t.previousMem = contributors
}

func summarizeMetric(samples map[metricObject]metricSample, cpu, object bool, previous map[metricObject]time.Time) (*metricPoint, map[metricObject]time.Time) {
	point := metricPoint{}
	contributors := make(map[metricObject]time.Time, len(samples))
	for _, sample := range samples {
		usage, capacity := sample.usage.memory, sample.capacity.memory
		if cpu {
			usage, capacity = sample.usage.cpu, sample.capacity.cpu
		}
		if usage == nil {
			continue
		}
		point.Value += *usage
		point.Sources++
		if point.FirstAt.IsZero() || sample.at.Before(point.FirstAt) {
			point.FirstAt = sample.at
		}
		if sample.at.After(point.At) {
			point.At = sample.at
		}
		if object {
			point.Capacity = capacity
			point.WindowSeconds = sample.window.Seconds()
		}
		at, found := previous[sample.metricObject]
		if !found || sample.at.Sub(at) > metricsGap {
			point.BreakBefore = true
		}
		contributors[sample.metricObject] = sample.at
	}
	if point.Sources == 0 {
		return nil, contributors
	}
	point.BreakBefore = previous != nil && (point.BreakBefore || len(previous) != point.Sources)
	return &point, contributors
}
