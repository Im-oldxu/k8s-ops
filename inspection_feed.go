package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
)

const inspectionWatchTime = 30 * time.Second

var errInspectionResync = errors.New("需要重新取得完整巡检快照")

// 分页过大时缩小页长，监听流到达上限后从最后一次处理的 RV 续接。
type inspectionTransport struct{ base http.RoundTripper }

func (t inspectionTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err == nil {
		resp.Body = http.MaxBytesReader(nil, resp.Body, 8<<20)
	}
	return resp, err
}

func inspectionAPI(c *clusterClient) (*dynamic.DynamicClient, error) {
	// 复用登记客户端验证网段、证书和认证的传输层。监听使用自己的有界生命周期。
	client := &http.Client{Transport: inspectionTransport{c.http.Transport}, CheckRedirect: c.http.CheckRedirect}
	return dynamic.NewForConfigAndClient(&rest.Config{
		Host: c.origin, UserAgent: "KubeAtlas", QPS: 5, Burst: 10, WarningHandlerWithContext: rest.NoWarnings{},
	}, client)
}

type inspectedObject struct {
	uid, name, namespace string
	ready                bool
	event                *overviewEvent
	diag                 diagnosticProjection
	usage                metricProjection
	health               healthProjection
}

// 每种资源只保留名称、作用域、UID 及本页使用的状态，不缓存完整清单。
type inspectionFeed struct {
	mu                     sync.RWMutex
	objects                map[string]inspectedObject
	cursor, state          string
	healthEpoch            uint64
	checkpoint, lastChange time.Time
	namespaceChanges       map[string]time.Time
}

func (f *inspectionFeed) failed(discard bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.state == "current" {
		f.healthEpoch++
	}
	if discard {
		f.objects, f.namespaceChanges, f.cursor = nil, nil, ""
		f.checkpoint, f.lastChange = time.Time{}, time.Time{}
	}
	f.state = "unavailable"
	if f.objects != nil {
		f.state = "stale"
	}
}

func (f *inspectionFeed) run(ctx context.Context, api dynamic.ResourceInterface, resource inspectionResource, verify func(context.Context) error) {
	delay := time.Second
	reconnect := false
	for ctx.Err() == nil {
		var err error
		if reconnect {
			err = verify(ctx)
		}
		f.mu.RLock()
		cursor := f.cursor
		f.mu.RUnlock()
		if err == nil && cursor == "" {
			cursor, err = f.list(ctx, api, resource)
		}
		start := time.Now()
		if err == nil {
			err = f.watch(ctx, api, resource, cursor)
		}
		if ctx.Err() != nil {
			return
		}
		reconnect = true
		if err == nil {
			// 服务端的正常监听期限已到，直接用最后的 RV 续接，不把静默集群标成断线。
			delay = time.Second
			continue
		}
		forbidden := apierrors.IsUnauthorized(err) || apierrors.IsForbidden(err) || apierrors.IsNotFound(err) ||
			errors.Is(err, errClusterDenied) || errors.Is(err, errClusterAuth) || errors.Is(err, errClusterAbsent) || errors.Is(err, errInspectionIdentity)
		f.failed(forbidden)
		if apierrors.IsResourceExpired(err) || apierrors.IsGone(err) || errors.Is(err, errClusterReply) || errors.Is(err, errInspectionResync) {
			// 旧快照保留并标出时间，直到分页重列全部成功。
			f.mu.Lock()
			f.cursor = ""
			f.mu.Unlock()
		}
		if time.Since(start) >= 8*time.Second {
			delay = time.Second
		}
		if !waitInspection(ctx, delay) {
			return
		}
		delay = min(delay*2, 12*time.Second)
	}
}

func (f *inspectionFeed) list(ctx context.Context, api dynamic.ResourceInterface, resource inspectionResource) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	objects := make(map[string]inspectedObject)
	options := metav1.ListOptions{Limit: 40}
	var rv string
	for {
		page, err := api.List(ctx, options)
		if err != nil {
			var over *http.MaxBytesError
			if errors.As(err, &over) && options.Limit > 1 {
				options.Limit = max(1, options.Limit/2)
				continue
			}
			return "", err
		}
		if page.GetKind() != resource.kind+"List" || page.GetAPIVersion() != resource.gvr.GroupVersion().String() ||
			page.GetResourceVersion() == "" || (rv != "" && page.GetResourceVersion() != rv) {
			return "", errClusterReply
		}
		rv = page.GetResourceVersion()
		for i := range page.Items {
			key, obj, err := projectInspectionObject(resource, &page.Items[i])
			if err != nil {
				return "", err
			}
			objects[key] = obj
		}
		next := page.GetContinue()
		if next == "" {
			break
		}
		if options.Continue == next {
			return "", errClusterReply
		}
		options.Continue = next
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objects, f.cursor, f.state = objects, rv, "current"
	f.checkpoint, f.lastChange = time.Now().UTC(), time.Time{}
	f.namespaceChanges = make(map[string]time.Time)
	return rv, nil
}

func (f *inspectionFeed) watch(ctx context.Context, api dynamic.ResourceInterface, resource inspectionResource, rv string) error {
	ctx, cancel := context.WithTimeout(ctx, inspectionWatchTime+15*time.Second)
	defer cancel()
	timeout := int64(inspectionWatchTime / time.Second)
	started := time.Now()
	stream, err := api.Watch(ctx, metav1.ListOptions{ResourceVersion: rv, AllowWatchBookmarks: true, TimeoutSeconds: &timeout})
	if err != nil {
		return err
	}
	defer stream.Stop()
	f.mu.RLock()
	recovering := f.state == "stale"
	f.mu.RUnlock()
	var resync <-chan time.Time
	if recovering {
		// RV 续接可能正在回放积压事件。若上游一直没有书签，就用完整列表确认已追平。
		timer := time.NewTimer(3 * time.Second)
		defer timer.Stop()
		resync = timer.C
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-resync:
			return errInspectionResync
		case change, ok := <-stream.ResultChan():
			if !ok {
				if err := ctx.Err(); err != nil {
					return err
				}
				if !recovering && time.Since(started) >= inspectionWatchTime-time.Second {
					return nil
				}
				return io.EOF
			}
			if change.Type == watch.Error {
				return apierrors.FromObject(change.Object)
			}
			obj, ok := change.Object.(*unstructured.Unstructured)
			if !ok || obj.GetResourceVersion() == "" {
				return errClusterReply
			}
			if change.Type == watch.Bookmark {
				f.mu.Lock()
				f.cursor, f.checkpoint, f.state = obj.GetResourceVersion(), time.Now().UTC(), "current"
				f.mu.Unlock()
				recovering, resync = false, nil
				continue
			}
			if change.Type != watch.Added && change.Type != watch.Modified && change.Type != watch.Deleted {
				return errClusterReply
			}
			key, summary, err := projectInspectionObject(resource, obj)
			if err != nil {
				return err
			}
			f.apply(key, summary, obj.GetResourceVersion(), change.Type == watch.Deleted)
		}
	}
}

func (f *inspectionFeed) apply(key string, obj inspectedObject, rv string, deleted bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := time.Now().UTC()
	previous, exists := f.objects[key]
	if deleted {
		if exists && previous.uid == obj.uid {
			delete(f.objects, key)
			f.namespaceChanges[previous.namespace] = now
		}
	} else {
		if exists && previous.uid == obj.uid && f.state == "current" {
			obj.health.follow(previous.health, now)
		}
		f.objects[key] = obj
		if exists && previous.namespace != obj.namespace {
			f.namespaceChanges[previous.namespace] = now
		}
		f.namespaceChanges[obj.namespace] = now
	}
	f.lastChange, f.cursor = now, rv
}

var eventReason = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_.-]{0,127}$`)

func projectInspectionObject(resource inspectionResource, u *unstructured.Unstructured) (string, inspectedObject, error) {
	o := inspectedObject{uid: string(u.GetUID()), name: u.GetName(), namespace: u.GetNamespace()}
	key := o.namespace + "/" + o.name
	if o.uid == "" || o.name == "" || (resource.kind == "Node") != (o.namespace == "") ||
		(u.GetKind() != "" && u.GetKind() != resource.kind) ||
		(u.GetAPIVersion() != "" && u.GetAPIVersion() != resource.gvr.GroupVersion().String()) {
		return "", o, errClusterReply
	}
	switch resource.kind {
	case "Node", "Pod":
		conditions, _, _ := unstructured.NestedFieldNoCopy(u.Object, "status", "conditions")
		entries, _ := conditions.([]any)
		for _, entry := range entries {
			condition, _ := entry.(map[string]any)
			if condition["type"] == "Ready" && condition["status"] == "True" && u.GetDeletionTimestamp() == nil {
				o.ready = true
			}
		}
	case "Event":
		o.event, o.namespace = projectInspectionEvent(u)
	}
	o.diag = projectDiagnostics(resource, u)
	o.usage = projectMetrics(resource, u)
	o.health = projectHealth(resource, u)
	return key, o, nil
}

func projectInspectionEvent(u *unstructured.Unstructured) (*overviewEvent, string) {
	ref, _, _ := unstructured.NestedMap(u.Object, "involvedObject")
	kind, _ := ref["kind"].(string)
	name, _ := ref["name"].(string)
	ns, _ := ref["namespace"].(string)
	version, _ := ref["apiVersion"].(string)
	objectUID, _ := ref["uid"].(string)
	// Node 等集群级对象的 Event 也可存放在 default。按关联对象的实际作用域过滤。
	visibleNS := ""
	if ns != "" && ns == u.GetNamespace() {
		switch version + "/" + kind {
		case "v1/Pod", "v1/Service", "v1/ConfigMap", "v1/Secret", "v1/PersistentVolumeClaim",
			"apps/v1/Deployment", "apps/v1/ReplicaSet", "apps/v1/StatefulSet", "apps/v1/DaemonSet",
			"batch/v1/Job", "batch/v1/CronJob", "networking.k8s.io/v1/Ingress", "networking.k8s.io/v1/NetworkPolicy":
			visibleNS = ns
		}
	}
	typ, _ := u.Object["type"].(string)
	if typ != "Warning" && typ != "Normal" {
		typ = "Other"
	}
	reason, _ := u.Object["reason"].(string)
	if !eventReason.MatchString(reason) {
		reason = "Event"
	}
	at := u.GetCreationTimestamp().Time
	series, _, _ := unstructured.NestedString(u.Object, "series", "lastObservedTime")
	last, _ := u.Object["lastTimestamp"].(string)
	first, _ := u.Object["eventTime"].(string)
	for _, stamp := range []string{series, last, first} {
		if value, err := time.Parse(time.RFC3339Nano, stamp); err == nil && value.After(at) {
			at = value
		}
	}
	return &overviewEvent{objectUID: objectUID, UID: string(u.GetUID()), Kind: kind, Name: name, Namespace: ns, Type: typ, Reason: reason, Time: at.UTC()}, visibleNS
}

func (f *inspectionFeed) summarize(row *overviewResource, view *overviewCluster, events *[]overviewEvent) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	row.State = f.state
	if f.objects == nil {
		return
	}
	count, ready, warnings := 0, 0, 0
	for _, obj := range f.objects {
		if !view.Whole && !slices.Contains(view.Namespaces, obj.namespace) {
			continue
		}
		count++
		if obj.ready {
			ready++
		} else if row.Kind == "Node" {
			view.Unready = append(view.Unready, obj.name)
		}
		if obj.event != nil {
			event := *obj.event
			event.ClusterID = view.ClusterID
			*events = append(*events, event)
			if event.Type == "Warning" {
				warnings++
			}
		}
	}
	row.Count = &count
	if row.Kind == "Pod" || row.Kind == "Node" {
		row.Ready = &ready
	}
	if row.Kind == "Event" {
		row.Warnings = &warnings
	}
	at := f.checkpoint
	if view.Whole && f.lastChange.After(at) {
		at = f.lastChange
	}
	for _, ns := range view.Namespaces {
		if changed := f.namespaceChanges[ns]; changed.After(at) {
			at = changed
		}
	}
	row.DataAt = &at
}
