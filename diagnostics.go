package main

import (
	"cmp"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/util/validation"
)

var diagnosticWorkloads = []string{"Deployment", "StatefulSet", "DaemonSet", "Job", "CronJob"}
var diagnosticInvisible = &authProblem{http.StatusNotFound, "此资源不存在或不在当前授权范围内"}

type diagnosticTarget struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	UID       string `json:"uid"`
}

type diagnosticHit struct {
	diagnosticTarget
	ClusterID   int64  `json:"clusterId"`
	ClusterName string `json:"clusterName"`
}

type diagnosticSource struct {
	ClusterID   int64      `json:"clusterId"`
	ClusterName string     `json:"clusterName"`
	Kind        string     `json:"kind"`
	State       string     `json:"state"`
	DataAt      *time.Time `json:"dataAt,omitempty"`
}

type diagnosticSearchResult struct {
	Items    []diagnosticHit    `json:"items"`
	Total    int                `json:"total"`
	Page     int                `json:"page"`
	PageSize int                `json:"pageSize"`
	Issues   []diagnosticSource `json:"issues"`
}

type diagnosticPod struct {
	Name     string           `json:"name"`
	UID      string           `json:"uid"`
	Status   diagnosticStatus `json:"status"`
	Restarts *int64           `json:"restarts"`
}

type diagnosticDetail struct {
	diagnosticHit
	Instance   string                `json:"instance"`
	Status     *diagnosticStatus     `json:"status,omitempty"`
	Containers []diagnosticContainer `json:"containers,omitempty"`
	Pods       []diagnosticPod       `json:"pods"`
	Events     []overviewEvent       `json:"events"`
	Sources    []diagnosticSource    `json:"sources"`
}

type diagnosticFeeds map[string]*inspectionFeed

// 在固定顺序下取得本次查询涉及的读锁。同一个响应内的父对象、控制链和事件来自同一份缓存视图。
func (c *inspectionCluster) readDiagnosticFeeds(kinds []string, read func(diagnosticFeeds)) {
	if c == nil {
		read(nil)
		return
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	feeds := make(diagnosticFeeds, len(kinds))
	for _, resource := range inspectionResources {
		f := c.feeds[resource.kind]
		if f != nil && slices.Contains(kinds, resource.kind) {
			f.mu.RLock()
			defer f.mu.RUnlock()
			feeds[resource.kind] = f
		}
	}
	read(feeds)
}

func (feeds diagnosticFeeds) objects(kind string) map[string]inspectedObject {
	if f := feeds[kind]; f != nil && (f.state == "current" || f.state == "stale") {
		return f.objects
	}
	return nil
}

func (feeds diagnosticFeeds) source(kind string, scope scopeSummary) diagnosticSource {
	row := diagnosticSource{ClusterID: scope.ClusterID, ClusterName: scope.ClusterName, Kind: kind, State: "syncing"}
	f := feeds[kind]
	if f == nil {
		return row
	}
	if f.state == "unavailable" {
		row.State = "unavailable"
	}
	if feeds.objects(kind) == nil {
		return row
	}
	row.State = f.state
	at := f.checkpoint
	if scope.Whole && f.lastChange.After(at) {
		at = f.lastChange
	}
	for _, ns := range scope.Namespaces {
		if changed := f.namespaceChanges[ns]; changed.After(at) {
			at = changed
		}
	}
	if !at.IsZero() {
		row.DataAt = &at
	}
	return row
}

func diagnosticVisible(scope scopeSummary, namespace string) bool {
	return scope.Whole || (namespace != "" && slices.Contains(scope.Namespaces, namespace))
}

func diagnosticNumberParam(q url.Values, key string, fallback, limit int64) (int64, bool) {
	if !q.Has(key) {
		return fallback, true
	}
	n, err := strconv.ParseInt(q.Get(key), 10, 64)
	return n, len(q[key]) == 1 && err == nil && n > 0 && (limit == 0 || n <= limit)
}

func (s *inspection) registerDiagnostics(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/diagnostics/search", s.searchDiagnostics)
	mux.HandleFunc("GET /api/diagnostics/resource", s.resourceDiagnostics)
}

func (s *inspection) searchDiagnostics(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	cluster, validCluster := diagnosticNumberParam(q, "clusterId", 0, 0)
	page, validPage := diagnosticNumberParam(q, "page", 1, 1<<31-1)
	size, validSize := diagnosticNumberParam(q, "pageSize", 20, 100)
	needle, namespace, kind := strings.ToLower(strings.TrimSpace(q.Get("q"))), q.Get("namespace"), q.Get("kind")
	kinds := diagnosticWorkloads
	if kind != "" {
		kinds = []string{kind}
	}
	if !validCluster || !validPage || !validSize || len(needle) > 253 ||
		(kind != "" && !slices.Contains(diagnosticWorkloads, kind)) ||
		(namespace != "" && len(validation.IsDNS1123Label(namespace)) != 0) {
		authError(w, badBody)
		return
	}
	scopes, err := s.auth.visibleScopes(r.Context(), cookieToken(r, sessionCookie), cluster)
	if err != nil {
		authError(w, err)
		return
	}
	if cluster != 0 && len(scopes) == 0 {
		authError(w, diagnosticInvisible)
		return
	}
	result := diagnosticSearchResult{Items: []diagnosticHit{}, Page: int(page), PageSize: int(size), Issues: []diagnosticSource{}}
	for _, scope := range scopes {
		if namespace != "" {
			if !diagnosticVisible(scope, namespace) {
				continue
			}
			scope.Whole, scope.Namespaces = false, []string{namespace}
		}
		s.cache(scope.ClusterID).readDiagnosticFeeds(kinds, func(feeds diagnosticFeeds) {
			for _, k := range kinds {
				if source := feeds.source(k, scope); source.State != "current" {
					result.Issues = append(result.Issues, source)
				}
				for _, o := range feeds.objects(k) {
					if diagnosticVisible(scope, o.namespace) && strings.Contains(strings.ToLower(o.name), needle) {
						result.Items = append(result.Items, diagnosticHit{
							diagnosticTarget{k, o.namespace, o.name, o.uid}, scope.ClusterID, scope.ClusterName,
						})
					}
				}
			}
		})
	}
	slices.SortFunc(result.Items, func(a, b diagnosticHit) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ClusterID, b.ClusterID),
			cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.UID, b.UID))
	})
	result.Total = len(result.Items)
	start := min((page-1)*size, int64(result.Total))
	result.Items = result.Items[start:min(start+size, int64(result.Total))]
	authJSON(w, http.StatusOK, result)
}

// 供告警和详情复用。调用方先选定已授权的集群和对象。Event 的 UID 标识事件记录，objectUID 标识关联对象。
func diagnosticEventMatches(o inspectedObject, namespace, kind, name, uid string) bool {
	e := o.event
	return uid != "" && e != nil && o.health.eventValid && e.objectUID == uid && e.Namespace == namespace &&
		o.namespace == namespace && e.Kind == kind && e.Name == name
}

func (feeds diagnosticFeeds) events(scope scopeSummary, target diagnosticTarget) []overviewEvent {
	events := []overviewEvent{}
	for _, o := range feeds.objects("Event") {
		if diagnosticEventMatches(o, target.Namespace, target.Kind, target.Name, target.UID) {
			e := *o.event
			e.ClusterID = scope.ClusterID
			events = append(events, e)
		}
	}
	return events
}

func diagnosticRestarts(containers []diagnosticContainer) *int64 {
	if len(containers) == 0 {
		return nil
	}
	var total int64
	for _, c := range containers {
		if c.Restarts == nil || *c.Restarts > math.MaxInt64-total {
			return nil
		}
		total += *c.Restarts
	}
	return &total
}

func (feeds diagnosticFeeds) pods(target diagnosticTarget, bridge string) []diagnosticPod {
	root := diagnosticOwner{target.Kind, target.Name, target.UID}
	owners := map[diagnosticOwner]bool{root: true}
	for _, o := range feeds.objects(bridge) {
		if o.namespace == target.Namespace && o.uid != "" && o.diag.controller == root {
			owners[diagnosticOwner{bridge, o.name, o.uid}] = true
		}
	}
	pods := []diagnosticPod{}
	for _, o := range feeds.objects("Pod") {
		if o.namespace == target.Namespace && owners[o.diag.controller] {
			pods = append(pods, diagnosticPod{o.name, o.uid, o.diag.status, diagnosticRestarts(o.diag.containers)})
		}
	}
	return pods
}

func (s *inspection) resourceDiagnostics(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	cluster, validCluster := diagnosticNumberParam(q, "clusterId", 0, 0)
	t := diagnosticTarget{q.Get("kind"), q.Get("namespace"), q.Get("name"), q.Get("uid")}
	if !validCluster || cluster == 0 || len(q["kind"]) != 1 || len(q["name"]) != 1 || len(q["uid"]) != 1 || len(q["namespace"]) > 1 ||
		t.UID == "" || len(t.UID) > 256 || strings.TrimSpace(t.UID) != t.UID || len(validation.IsDNS1123Subdomain(t.Name)) != 0 ||
		(t.Kind != "Node" && t.Kind != "Pod" && !slices.Contains(diagnosticWorkloads, t.Kind)) ||
		(t.Kind == "Node" && t.Namespace != "") || (t.Kind != "Node" && len(validation.IsDNS1123Label(t.Namespace)) != 0) {
		authError(w, badBody)
		return
	}
	scopes, err := s.auth.visibleScopes(r.Context(), cookieToken(r, sessionCookie), cluster)
	if err != nil {
		authError(w, err)
		return
	}
	if len(scopes) != 1 || !diagnosticVisible(scopes[0], t.Namespace) {
		authError(w, diagnosticInvisible)
		return
	}
	detail := s.cache(cluster).diagnosticDetail(scopes[0], t)
	if detail.Instance == "missing" && len(detail.Events) == 0 && detail.Sources[1].State == "current" {
		authError(w, diagnosticInvisible)
		return
	}
	authJSON(w, http.StatusOK, detail)
}

func (c *inspectionCluster) diagnosticDetail(scope scopeSummary, target diagnosticTarget) diagnosticDetail {
	d := diagnosticDetail{diagnosticHit: diagnosticHit{target, scope.ClusterID, scope.ClusterName}, Pods: []diagnosticPod{}}
	kinds := []string{target.Kind, "Event"}
	workload := slices.Contains(diagnosticWorkloads, target.Kind)
	bridge := ""
	if workload {
		kinds = append(kinds, "Pod")
		switch target.Kind {
		case "Deployment":
			bridge = "ReplicaSet"
		case "CronJob":
			bridge = "Job"
		}
		if bridge != "" {
			kinds = append(kinds, bridge)
		}
	}
	if target.Namespace != "" {
		scope.Whole, scope.Namespaces = false, []string{target.Namespace}
	}
	c.readDiagnosticFeeds(kinds, func(feeds diagnosticFeeds) {
		root := feeds.source(target.Kind, scope)
		d.Sources = []diagnosticSource{root, feeds.source("Event", scope)}
		d.Events = feeds.events(scope, target)
		o, exists := feeds.objects(target.Kind)[target.Namespace+"/"+target.Name]
		if !exists || o.uid != target.UID {
			switch {
			case root.State != "current":
				d.Instance = "unconfirmed"
			case exists:
				d.Instance = "replaced"
			default:
				d.Instance = "missing"
			}
			return
		}
		d.Instance, d.Status, d.Containers = "observed", &o.diag.status, o.diag.containers
		if workload {
			for _, kind := range kinds[2:] {
				d.Sources = append(d.Sources, feeds.source(kind, scope))
			}
			d.Pods = feeds.pods(target, bridge)
		}
	})
	slices.SortFunc(d.Pods, func(a, b diagnosticPod) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.UID, b.UID))
	})
	slices.SortFunc(d.Events, func(a, b overviewEvent) int {
		return cmp.Or(b.Time.Compare(a.Time), cmp.Compare(a.UID, b.UID))
	})
	return d
}
