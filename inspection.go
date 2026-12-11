package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
)

type inspectionResource struct {
	kind string
	gvr  schema.GroupVersionResource
}

var inspectionResources = [...]inspectionResource{
	{"Node", schema.GroupVersionResource{Version: "v1", Resource: "nodes"}},
	{"Pod", schema.GroupVersionResource{Version: "v1", Resource: "pods"}},
	{"Deployment", schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}},
	{"StatefulSet", schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "statefulsets"}},
	{"DaemonSet", schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "daemonsets"}},
	{"Job", schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "jobs"}},
	{"CronJob", schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "cronjobs"}},
	{"ReplicaSet", schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "replicasets"}},
	{"Event", schema.GroupVersionResource{Version: "v1", Resource: "events"}},
}

type inspection struct {
	auth     *authService
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.RWMutex
	clusters map[int64]*inspectionCluster
	workers  sync.WaitGroup
}

type inspectionCluster struct {
	mu            sync.RWMutex
	client        *clusterClient
	identity      string
	cancel        context.CancelFunc
	connection    string
	healthProbeAt time.Time
	feeds         map[string]*inspectionFeed
}

func newInspection(ctx context.Context, auth *authService) *inspection {
	ctx, cancel := context.WithCancel(ctx)
	return &inspection{ctx: ctx, cancel: cancel, auth: auth, clusters: make(map[int64]*inspectionCluster)}
}

func (s *inspection) close() {
	s.mu.Lock()
	s.cancel()
	s.mu.Unlock()
	s.workers.Wait()
}

func (s *inspection) cache(id int64) *inspectionCluster {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.clusters[id]
}

// 先按会话和组授权确定可见性，再为单次读取取得当前代客户端。集群级读要求整集群授权。
func (s *inspection) authorizedTarget(ctx context.Context, token []byte, clusterID int64, namespace string) (*clusterClient, string, error) {
	if clusterID <= 0 {
		return nil, "", badBody
	}
	scopes, err := s.auth.visibleScopes(ctx, token, clusterID)
	if err != nil {
		return nil, "", err
	}
	if len(scopes) == 0 || !scopes[0].Whole && (namespace == "" || !slices.Contains(scopes[0].Namespaces, namespace)) {
		return nil, "", &authProblem{404, "此范围不可见"}
	}
	cache := s.cache(clusterID)
	if cache == nil || cache.client == nil || cache.client.lifetime.Err() != nil {
		return nil, "", &authProblem{503, "集群连接暂不可用"}
	}
	return cache.client, cache.identity, nil
}

func (s *inspection) observe(id int64, uid, version string, client *clusterClient) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return
	}
	if old := s.clusters[id]; old != nil && old.cancel != nil {
		old.cancel()
	}
	ctx, cancel := context.WithCancel(s.ctx)
	c := &inspectionCluster{connection: "checking", client: client, identity: uid, cancel: cancel, feeds: make(map[string]*inspectionFeed)}
	for _, resource := range inspectionResources {
		c.feeds[resource.kind] = &inspectionFeed{state: "syncing"}
	}
	// 每一代客户端拥有自己的缓存。旧监听的迟到回包不能覆盖轮换后的结果。
	s.clusters[id] = c
	if client == nil {
		c.setOffline(true, time.Time{})
		s.workers.Go(func() {
			defer cancel()
			s.observeHealth(ctx, id, c)
		})
		return
	}
	s.workers.Go(func() {
		stop := context.AfterFunc(client.lifetime, cancel)
		var workers sync.WaitGroup
		workers.Go(func() { s.observeHealth(ctx, id, c) })
		workers.Go(func() { s.sampleMetrics(ctx, id, c, client, uid, version) })
		c.run(ctx, client, uid)
		cancel()
		stop()
		workers.Wait()
	})
}

// 启动时从已有加密凭据恢复客户端；网络验证在各集群独立的工作线程中进行。
func (s *clusterRegistry) restoreInspection(ctx context.Context, network clusterNetwork) error {
	rows, err := s.auth.db.QueryContext(ctx, `SELECT `+clusterColumns+` FROM clusters WHERE status='connected'`)
	if err != nil {
		return err
	}
	var records []clusterRecord
	for rows.Next() {
		var record clusterRecord
		if err := record.scan(rows); err != nil {
			rows.Close()
			return err
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, record := range records {
		var client *clusterClient
		plain, err := s.vault.get(ctx, s.auth.db, clusterCredential, record.ID)
		if err == nil {
			var secret connectionSecret
			if json.Unmarshal(plain, &secret) == nil {
				client, _ = network.newClient(record.Endpoint, secret)
			}
			clear(plain)
		}
		slot := s.slot(record.ID)
		slot.client, slot.revision = client, record.Revision
		s.observe(record.ID, record.identity, record.Metrics, client)
	}
	return ctx.Err()
}

var errInspectionIdentity = errors.New("集群身份与登记不符")

func inspectionIdentity(ctx context.Context, client *clusterClient, expected string) error {
	var ns metav1.PartialObjectMetadata
	if err := client.request(ctx, http.MethodGet, kubeSystemPath, clusterJSON, nil, &ns); err != nil {
		return err
	}
	if ns.Kind != "Namespace" || ns.APIVersion != "v1" || ns.Name != "kube-system" || expected == "" || string(ns.UID) != expected {
		return errInspectionIdentity
	}
	return nil
}

func (c *inspectionCluster) run(ctx context.Context, client *clusterClient, uid string) {
	api, err := inspectionAPI(client)
	if err != nil {
		c.setOffline(true, time.Time{})
		return
	}
	verify := func(ctx context.Context) error { return inspectionIdentity(ctx, client, uid) }
	for ctx.Err() == nil {
		err := verify(ctx)
		if err == nil {
			err = c.watchResources(ctx, api, verify)
		}
		if ctx.Err() != nil {
			return
		}
		c.setOffline(errors.Is(err, errInspectionIdentity) || errors.Is(err, errClusterAuth) || errors.Is(err, errClusterDenied) || errors.Is(err, errClusterAbsent), time.Now().UTC())
		if !waitInspection(ctx, 8*time.Second) {
			return
		}
	}
}

func (c *inspectionCluster) watchResources(ctx context.Context, api dynamic.Interface, verify func(context.Context) error) error {
	streamCtx, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	defer func() {
		cancel()
		workers.Wait()
	}()
	c.mu.Lock()
	c.connection = "connected"
	c.healthProbeAt = time.Now().UTC()
	c.mu.Unlock()
	for _, resource := range inspectionResources {
		workers.Go(func() {
			c.feeds[resource.kind].run(streamCtx, api.Resource(resource.gvr), resource, verify)
		})
	}
	for waitInspection(ctx, 8*time.Second) {
		if err := verify(ctx); err != nil {
			return err
		}
		c.mu.Lock()
		c.healthProbeAt = time.Now().UTC()
		c.mu.Unlock()
	}
	return ctx.Err()
}

func waitInspection(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (c *inspectionCluster) setOffline(clearData bool, probeAt time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.connection = "unavailable"
	c.healthProbeAt = probeAt
	for _, f := range c.feeds {
		f.failed(clearData)
	}
}

type overviewResource struct {
	Kind     string     `json:"kind"`
	State    string     `json:"state"`
	DataAt   *time.Time `json:"dataAt,omitempty"`
	Count    *int       `json:"count"`
	Ready    *int       `json:"ready,omitempty"`
	Warnings *int       `json:"warnings,omitempty"`
}

type overviewCluster struct {
	scopeSummary
	Connection string             `json:"connection,omitempty"`
	Resources  []overviewResource `json:"resources"`
	Unready    []string           `json:"unreadyNodes,omitempty"`
}

type overviewEvent struct {
	objectUID string
	ClusterID int64     `json:"clusterId"`
	UID       string    `json:"uid"`
	Namespace string    `json:"namespace,omitempty"`
	Kind      string    `json:"kind"`
	Name      string    `json:"name"`
	Type      string    `json:"type"`
	Reason    string    `json:"reason"`
	Time      time.Time `json:"time"`
}

type overviewResult struct {
	Clusters []overviewCluster `json:"clusters"`
	Events   []overviewEvent   `json:"events"`
	Choices  []overviewChoice  `json:"choices"`
}

type overviewChoice struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func (s *inspection) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var clusterID int64
	if r.URL.Query().Has("clusterId") {
		var err error
		clusterID, err = strconv.ParseInt(r.URL.Query().Get("clusterId"), 10, 64)
		if err != nil || clusterID < 1 {
			authError(w, badBody)
			return
		}
	}
	scopes, err := s.auth.visibleScopes(r.Context(), cookieToken(r, sessionCookie), 0)
	if err != nil {
		authError(w, err)
		return
	}
	result := overviewResult{Clusters: []overviewCluster{}, Events: []overviewEvent{}, Choices: []overviewChoice{}}
	for _, scope := range scopes {
		result.Choices = append(result.Choices, overviewChoice{scope.ClusterID, scope.ClusterName})
		if clusterID != 0 && scope.ClusterID != clusterID {
			continue
		}
		cache := s.cache(scope.ClusterID)
		view := overviewCluster{scopeSummary: scope}
		cache.summarize(&view, &result.Events)
		result.Clusters = append(result.Clusters, view)
	}
	if clusterID != 0 && len(result.Clusters) == 0 {
		authError(w, &authProblem{404, "此范围不可见"})
		return
	}
	// 权限裁剪在排序及截取之前，其他空间的高频事件不会挤占可见名额。
	sort.Slice(result.Events, func(i, j int) bool {
		a, b := result.Events[i], result.Events[j]
		if !a.Time.Equal(b.Time) {
			return a.Time.After(b.Time)
		}
		if a.ClusterID != b.ClusterID {
			return a.ClusterID < b.ClusterID
		}
		return a.UID < b.UID
	})
	result.Events = result.Events[:min(len(result.Events), 12)]
	authJSON(w, 200, result)
}

func (c *inspectionCluster) summarize(view *overviewCluster, events *[]overviewEvent) {
	if c != nil {
		c.mu.RLock()
		defer c.mu.RUnlock()
	}
	if view.Whole {
		view.Connection = "checking"
		if c != nil {
			view.Connection = c.connection
		}
	}
	for _, resource := range inspectionResources {
		if resource.kind == "ReplicaSet" || resource.kind == "Node" && !view.Whole {
			continue
		}
		row := overviewResource{Kind: resource.kind, State: "syncing"}
		if c != nil {
			c.feeds[resource.kind].summarize(&row, view, events)
		}
		view.Resources = append(view.Resources, row)
	}
	sort.Strings(view.Unready)
}
