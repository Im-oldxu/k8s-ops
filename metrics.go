package main

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const (
	metricsInterval          = time.Minute
	metricsRetention         = 24 * time.Hour
	metricsGap               = alertMaxGap
	metricsDiscoveryInterval = 5 * time.Minute
)

// CPU 统一为核，内存统一为字节。NULL 表示该项没有读数或有效分母，实际零用量单独保留。
const metricsSchema = `
CREATE TABLE metric_samples (
	cluster_id INTEGER NOT NULL REFERENCES clusters(id) ON DELETE CASCADE,
	kind TEXT NOT NULL CHECK(kind IN ('Node','Pod')),
	namespace TEXT NOT NULL,
	name TEXT NOT NULL CHECK(name<>''),
	uid TEXT NOT NULL CHECK(uid<>''),
	container TEXT NOT NULL,
	at_ns INTEGER NOT NULL,
	window_ns INTEGER NOT NULL CHECK(window_ns>0),
	cpu_cores REAL CHECK(cpu_cores>=0),
	memory_bytes REAL CHECK(memory_bytes>=0),
	cpu_limit_cores REAL CHECK(cpu_limit_cores>0),
	memory_limit_bytes REAL CHECK(memory_limit_bytes>0),
	CHECK((kind='Node' AND namespace='' AND container='') OR (kind='Pod' AND namespace<>'' AND container<>'')),
	CHECK(cpu_cores IS NOT NULL OR memory_bytes IS NOT NULL),
	PRIMARY KEY(cluster_id,kind,namespace,uid,container,at_ns)
) STRICT;
CREATE INDEX metric_samples_scope ON metric_samples(cluster_id,kind,namespace,at_ns);
CREATE INDEX metric_samples_cluster ON metric_samples(cluster_id,kind,at_ns);
CREATE INDEX metric_samples_expiry ON metric_samples(at_ns);`

type metricAmounts struct{ cpu, memory *float64 }

type metricProjection struct {
	created     time.Time
	allocatable metricAmounts
	containers  map[string]metricAmounts
}

func metricQuantity(value any, capacity bool) *float64 {
	var text string
	switch v := value.(type) {
	case string:
		text = v
	case int64:
		text = strconv.FormatInt(v, 10)
	case float64:
		text = strconv.FormatFloat(v, 'g', -1, 64)
	default:
		return nil
	}
	q, err := resource.ParseQuantity(text)
	if err != nil || q.Sign() < 0 {
		return nil
	}
	n := q.AsApproximateFloat64()
	if n > math.MaxInt64 || math.IsNaN(n) || capacity && n <= 0 {
		return nil
	}
	return &n
}

func metricResources(values map[string]any, capacity bool) metricAmounts {
	return metricAmounts{metricQuantity(values["cpu"], capacity), metricQuantity(values["memory"], capacity)}
}

func projectMetrics(resource inspectionResource, u *unstructured.Unstructured) metricProjection {
	var p metricProjection
	switch resource.kind {
	case "Node":
		v, _, _ := unstructured.NestedFieldNoCopy(u.Object, "status", "allocatable")
		values, _ := v.(map[string]any)
		p.allocatable = metricResources(values, true)
	case "Pod":
		p.containers = make(map[string]metricAmounts)
		for _, field := range []string{"containers", "initContainers", "ephemeralContainers"} {
			v, _, _ := unstructured.NestedFieldNoCopy(u.Object, "spec", field)
			containers, _ := v.([]any)
			for _, raw := range containers {
				entry, _ := raw.(map[string]any)
				name, _ := entry["name"].(string)
				if name != "" {
					v, _, _ := unstructured.NestedFieldNoCopy(entry, "resources", "limits")
					limits, _ := v.(map[string]any)
					p.containers[name] = metricResources(limits, true)
				}
			}
		}
	default:
		return p
	}
	p.created = u.GetCreationTimestamp().Time
	return p
}

// 两版 Metrics API 的这组 JSON 字段一致。只读取绑定、用量和来源窗口所需字段。
type upstreamMetric struct {
	metav1.TypeMeta
	Metadata          struct{ Namespace, Name, UID string }
	Timestamp, Window string
	Usage             map[string]any
	Containers        []struct {
		Name  string
		Usage map[string]any
	}
}

type metricObject struct {
	ClusterID int64  `json:"clusterId"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
	UID       string `json:"uid"`
	Container string `json:"container,omitempty"`
}

type metricSample struct {
	metricObject
	kind     string
	at       time.Time
	window   time.Duration
	usage    metricAmounts
	capacity metricAmounts
}

func metricPath(version, kind string) string {
	if version != "v1" && version != "v1beta1" {
		return ""
	}
	switch kind {
	case "Node":
		return "/apis/metrics.k8s.io/" + version + "/nodes"
	case "Pod":
		return "/apis/metrics.k8s.io/" + version + "/pods"
	}
	return ""
}

func listMetrics(ctx context.Context, client *clusterClient, version, kind string) ([]upstreamMetric, error) {
	path := metricPath(version, kind)
	if path == "" {
		return nil, errClusterReply
	}
	var items []upstreamMetric
	params := url.Values{"limit": {"100"}}
	seen := make(map[string]bool)
	var rv string
	groupVersion := "metrics.k8s.io/" + version
	for {
		var page struct {
			metav1.TypeMeta
			Metadata metav1.ListMeta
			Items    []upstreamMetric
		}
		if err := client.request(ctx, http.MethodGet, path+"?"+params.Encode(), clusterJSON, nil, &page); err != nil {
			return nil, err
		}
		if page.APIVersion != groupVersion || page.Kind != kind+"MetricsList" ||
			(rv != "" && rv != page.Metadata.ResourceVersion) {
			return nil, errClusterReply
		}
		rv = page.Metadata.ResourceVersion
		for _, item := range page.Items {
			if (item.Kind == "" || item.Kind == kind+"Metrics") && (item.APIVersion == "" || item.APIVersion == groupVersion) {
				items = append(items, item)
			}
		}
		next := page.Metadata.Continue
		if next == "" {
			return items, nil
		}
		if len(next) > 8192 || seen[next] {
			return nil, errClusterReply
		}
		seen[next] = true
		params.Set("continue", next)
	}
}

func (item *upstreamMetric) bind(id int64, kind string, obj inspectedObject, now time.Time) []metricSample {
	at, err := time.Parse(time.RFC3339Nano, item.Timestamp)
	if err != nil || at.After(now) || at.Before(now.Add(-metricsRetention)) {
		return nil
	}
	window, err := time.ParseDuration(item.Window)
	if err != nil || window <= 0 || obj.uid == "" || obj.name != item.Metadata.Name || obj.namespace != item.Metadata.Namespace {
		return nil
	}
	// Metrics Server 可以省略底层对象的 UID。此时整个来源窗口必须落在当前实例生命周期内。
	created := obj.usage.created
	if item.Metadata.UID != "" && item.Metadata.UID != obj.uid || item.Metadata.UID == "" && created.IsZero() ||
		!created.IsZero() && at.Add(-window).Before(created) {
		return nil
	}
	base := metricSample{metricObject: metricObject{ClusterID: id, Namespace: obj.namespace, Name: obj.name, UID: obj.uid},
		kind: kind, at: at.UTC(), window: window}
	var samples []metricSample
	add := func(container string, usage map[string]any, capacity metricAmounts) {
		sample := base
		sample.Container, sample.usage, sample.capacity = container, metricResources(usage, false), capacity
		if sample.usage.cpu != nil || sample.usage.memory != nil {
			samples = append(samples, sample)
		}
	}
	if kind == "Node" {
		add("", item.Usage, obj.usage.allocatable)
	} else {
		for _, container := range item.Containers {
			if capacity, ok := obj.usage.containers[container.Name]; ok {
				add(container.Name, container.Usage, capacity)
			}
		}
	}
	return samples
}

// 缓存按代替换，只对连通且追平 watch 的对象绑定用量和分母。
func currentMetricObjects(cache *inspectionCluster, kind string, visit func(map[string]inspectedObject)) bool {
	if cache == nil {
		return false
	}
	cache.mu.RLock()
	defer cache.mu.RUnlock()
	feed := cache.feeds[kind]
	if cache.connection != "connected" || feed == nil {
		return false
	}
	feed.mu.RLock()
	defer feed.mu.RUnlock()
	if feed.state != "current" {
		return false
	}
	visit(feed.objects)
	return true
}

func (s *inspection) sampleMetrics(ctx context.Context, id int64, cache *inspectionCluster, client *clusterClient, uid, version string) {
	if client == nil || !waitInspection(ctx, time.Duration(id%60)*time.Second) {
		return
	}
	discovery := metricDiscovery{version: version}
	ticker := time.NewTicker(metricsInterval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		poll, cancel := context.WithTimeout(ctx, metricsInterval/2)
		err := discovery.poll(poll, s, id, cache, client, uid, time.Now())
		cancel()
		if err != nil && ctx.Err() == nil && !errors.Is(err, errClusterClosed) {
			log.Printf("集群 %d 指标采样未完整完成：%v", id, err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// 只在这代客户端内记住动态发现结果。一个列表仍可用时，重新发现期间继续采它。
type metricDiscovery struct {
	version string
	recheck bool
	next    time.Time
}

func (d *metricDiscovery) poll(ctx context.Context, s *inspection, id int64, cache *inspectionCluster, client *clusterClient, uid string, now time.Time) error {
	if cache == nil || s.cache(id) != cache || client.lifetime.Err() != nil {
		return errClusterClosed
	}
	if metricPath(d.version, "Node") == "" {
		d.version = ""
	}
	if (d.version == "" || d.recheck) && !now.Before(d.next) {
		d.next = now.Add(metricsDiscoveryInterval)
		if err := inspectionIdentity(ctx, client, uid); err != nil {
			return err
		}
		probe, cancel := context.WithTimeout(ctx, clusterMetricsTimeout)
		version, err := client.checkMetrics(probe)
		cancel()
		if err == nil {
			d.version, d.recheck = version, false
		} else if d.version == "" {
			return err
		}
	}
	if d.version == "" {
		return nil
	}
	failed, err := s.collectMetrics(ctx, id, cache, client, uid, d.version)
	d.recheck = failed > 0
	if failed == 2 {
		d.version = ""
	}
	return err
}

func (s *inspection) collectMetrics(ctx context.Context, id int64, cache *inspectionCluster, client *clusterClient, uid, version string) (int, error) {
	if err := inspectionIdentity(ctx, client, uid); err != nil {
		return 0, err
	}
	var samples []metricSample
	var listErr error
	failed := 0
	for _, kind := range []string{"Node", "Pod"} {
		items, err := listMetrics(ctx, client, version, kind)
		if err != nil {
			failed++
			listErr = errors.Join(listErr, err)
			continue
		}
		now := time.Now().UTC()
		currentMetricObjects(cache, kind, func(objects map[string]inspectedObject) {
			for i := range items {
				item := &items[i]
				if obj, ok := objects[item.Metadata.Namespace+"/"+item.Metadata.Name]; ok {
					samples = append(samples, item.bind(id, kind, obj, now)...)
				}
			}
		})
	}
	if len(samples) == 0 {
		return failed, listErr
	}
	if err := inspectionIdentity(ctx, client, uid); err != nil {
		return failed, err
	}
	for batch := range slices.Chunk(samples, 64) {
		// 与 observe 的替代操作串行确定这一小批样本属于哪一代。锁内不做远端调用。
		s.mu.RLock()
		if s.clusters[id] != cache || client.lifetime.Err() != nil {
			s.mu.RUnlock()
			return failed, errClusterClosed
		}
		err := storeMetricBatch(ctx, s.auth.db, batch)
		s.mu.RUnlock()
		if err != nil {
			return failed, err
		}
	}
	return failed, listErr
}

func storeMetricBatch(ctx context.Context, db *sql.DB, samples []metricSample) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO metric_samples
		(cluster_id,kind,namespace,name,uid,container,at_ns,window_ns,cpu_cores,memory_bytes,cpu_limit_cores,memory_limit_bytes)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(cluster_id,kind,namespace,uid,container,at_ns) DO NOTHING`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, sample := range samples {
		result, err := stmt.ExecContext(ctx, sample.ClusterID, sample.kind, sample.Namespace, sample.Name, sample.UID,
			sample.Container, sample.at.UnixNano(), sample.window.Nanoseconds(), sample.usage.cpu, sample.usage.memory,
			sample.capacity.cpu, sample.capacity.memory)
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if count == 0 {
			continue
		}
		for _, field := range []struct {
			name            string
			usage, capacity *float64
		}{{"cpu", sample.usage.cpu, sample.capacity.cpu}, {"memory", sample.usage.memory, sample.capacity.memory}} {
			if field.usage == nil {
				continue
			}
			input := metricAlertInput{ClusterID: sample.ClusterID, Kind: sample.kind, Namespace: sample.Namespace,
				Name: sample.Name, UID: sample.UID, Container: sample.Container, Metric: field.name, At: sample.at, Usage: *field.usage}
			if field.capacity != nil {
				input.Capacity = *field.capacity
			}
			if err := recordMetricAlert(ctx, tx, input); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func pruneMetrics(ctx context.Context, db *sql.DB, now time.Time) error {
	for {
		result, err := db.ExecContext(ctx, `DELETE FROM metric_samples WHERE rowid IN
			(SELECT rowid FROM metric_samples WHERE at_ns < ? ORDER BY at_ns LIMIT 2048)`, now.Add(-metricsRetention).UnixNano())
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil || count < 2048 {
			return err
		}
	}
}

func (s *inspection) registerMetrics(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/inspection/metrics", s.serveMetrics)
	// 即使所有 Metrics API 都离线，过期样本也会在启动时和之后每分钟淘汰。
	s.workers.Go(func() {
		for s.ctx.Err() == nil {
			if err := pruneMetrics(s.ctx, s.auth.db, time.Now()); err != nil && s.ctx.Err() == nil {
				log.Print("清理过期指标样本失败")
			}
			if !waitInspection(s.ctx, metricsInterval) {
				return
			}
		}
	})
}
