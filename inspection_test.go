package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/dynamic"
)

// 只替代资源集合的上游；时间、分页、监听续接及快照发布都走实际采集代码。
type inspectionTestAPI struct {
	dynamic.ResourceInterface
	list  func(metav1.ListOptions) (*unstructured.UnstructuredList, error)
	watch func(metav1.ListOptions) (watch.Interface, error)
}

func (api inspectionTestAPI) List(_ context.Context, opts metav1.ListOptions) (*unstructured.UnstructuredList, error) {
	return api.list(opts)
}

func (api inspectionTestAPI) Watch(_ context.Context, opts metav1.ListOptions) (watch.Interface, error) {
	return api.watch(opts)
}

func inspectionTestObject(kind, namespace, name, uid, rv string) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": kind,
		"metadata": map[string]any{"name": name, "namespace": namespace, "uid": uid, "resourceVersion": rv}}}
	return obj
}

func inspectionTestPods(rv, next string, items ...*unstructured.Unstructured) *unstructured.UnstructuredList {
	page := &unstructured.UnstructuredList{Object: map[string]any{"kind": "PodList", "apiVersion": "v1"}}
	page.SetResourceVersion(rv)
	page.SetContinue(next)
	for _, item := range items {
		page.Items = append(page.Items, *item)
	}
	return page
}

func TestInspectionWatchRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		feed := &inspectionFeed{state: "syncing"}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var stream *watch.RaceFreeFakeWatcher
		var cursors []string
		lists := 0
		api := inspectionTestAPI{
			list: func(metav1.ListOptions) (*unstructured.UnstructuredList, error) {
				lists++
				return inspectionTestPods(fmt.Sprintf("list-%d", lists), ""), nil
			},
			watch: func(opts metav1.ListOptions) (watch.Interface, error) {
				cursors = append(cursors, opts.ResourceVersion)
				stream = watch.NewRaceFreeFake()
				return stream, nil
			},
		}
		go feed.run(ctx, api, inspectionResources[1], func(context.Context) error { return nil })
		synctest.Wait()
		stream.Add(inspectionTestObject("Pod", "orders", "worker", "old", "change-1"))
		stream.Modify(inspectionTestObject("Pod", "orders", "worker", "new", "change-2"))
		stream.Delete(inspectionTestObject("Pod", "orders", "worker", "old", "change-3"))
		synctest.Wait()
		if feed.objects["orders/worker"].uid != "new" {
			t.Fatal("迟到的旧 UID 删除了同名新对象")
		}
		time.Sleep(inspectionWatchTime)
		stream.Stop()
		synctest.Wait()
		if feed.state != "current" || !slices.Equal(cursors, []string{"list-1", "change-3"}) || lists != 1 {
			t.Fatal("正常超时应从最后的 RV 续接")
		}
		stream.Stop()
		synctest.Wait()
		if feed.state != "stale" || len(feed.objects) != 1 {
			t.Fatal("提前断线应保留带时间的上次快照")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if cursors[len(cursors)-1] != "change-3" {
			t.Fatal("断线后没有先按资源版本续接")
		}
		time.Sleep(6 * time.Second)
		synctest.Wait()
		if lists != 2 || feed.state != "current" || len(feed.objects) != 0 || feed.cursor != "list-2" {
			t.Fatal("未发事件或书签的集群没有恢复当前状态")
		}
		stream.Error(&metav1.Status{Status: "Failure", Code: 410, Reason: metav1.StatusReasonExpired})
		synctest.Wait()
		if feed.state != "stale" || feed.cursor != "" {
			t.Fatal("过期的 RV 应触发重新分页")
		}
		time.Sleep(12 * time.Second)
		synctest.Wait()
		if feed.state != "current" || feed.cursor != "list-3" || lists != 3 {
			t.Fatal("410 后没有发布新的完整快照")
		}
		stream.Error(&metav1.Status{Status: "Failure", Code: 403, Reason: metav1.StatusReasonForbidden})
		synctest.Wait()
		if feed.state != "unavailable" || feed.objects != nil || !feed.checkpoint.IsZero() {
			t.Fatal("目标 RBAC 撤权后快照仍可见")
		}
	})
}

func TestInspectionPagesAreAtomic(t *testing.T) {
	old := inspectionTestObject("Pod", "orders", "before", "old", "1")
	first := inspectionTestObject("Pod", "orders", "first", "a", "2")
	second := inspectionTestObject("Pod", "shared", "second", "b", "3")
	feed := &inspectionFeed{}
	list := func(fn func(metav1.ListOptions) (*unstructured.UnstructuredList, error)) error {
		_, err := feed.list(t.Context(), inspectionTestAPI{list: fn}, inspectionResources[1])
		return err
	}
	if err := list(func(metav1.ListOptions) (*unstructured.UnstructuredList, error) {
		return inspectionTestPods("1", "", old), nil
	}); err != nil {
		t.Fatal(err)
	}
	before := feed.checkpoint
	fail := true
	paginated := func(opts metav1.ListOptions) (*unstructured.UnstructuredList, error) {
		switch opts.Continue {
		case "":
			return inspectionTestPods("3", "next", first), nil
		case "next":
			if fail {
				return nil, errors.New("第二页暂不可用")
			}
			return inspectionTestPods("3", "", second), nil
		default:
			return nil, errors.New("未知分页标记")
		}
	}
	if err := list(paginated); err == nil || len(feed.objects) != 1 || feed.objects["orders/before"].uid != "old" ||
		feed.cursor != "1" || !before.Equal(feed.checkpoint) {
		t.Fatal("分页中途失败覆盖了旧快照")
	}
	fail = false
	if err := list(paginated); err != nil || len(feed.objects) != 2 || feed.objects["shared/second"].uid != "b" || feed.cursor != "3" {
		t.Fatal("重试未原子替换完整快照")
	}
}

func TestInspectionOverviewScopes(t *testing.T) {
	db, admin, owner, _, group, account := delegationFixture(t)
	service := newInspection(t.Context(), newAuthService(db, ""))
	defer service.close()
	admin.mux.(*http.ServeMux).HandleFunc("GET /api/overview", service.serve)
	cache := &inspectionCluster{connection: "connected", feeds: make(map[string]*inspectionFeed)}
	service.clusters[1] = cache
	base := time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC)
	for _, r := range inspectionResources {
		cache.feeds[r.kind] = &inspectionFeed{state: "current", checkpoint: base, objects: make(map[string]inspectedObject)}
	}
	cache.feeds["Node"].objects["/worker"] = inspectedObject{name: "node-private"}
	cache.feeds["Pod"].objects["default/app"] = inspectedObject{name: "app", namespace: "default", ready: true}
	cache.feeds["Pod"].objects["private/app"] = inspectedObject{name: "app", namespace: "private"}
	cache.feeds["Pod"].namespaceChanges = map[string]time.Time{"private": base.Add(time.Hour)}
	cache.feeds["Pod"].lastChange = base.Add(time.Hour)
	events := cache.feeds["Event"].objects
	for i := range 30 {
		ns, kind := "default", "Pod"
		if i >= 13 {
			ns = "private"
		}
		if i == 29 {
			ns, kind = "default", "Node"
		}
		name := fmt.Sprintf("event-%02d", i)
		obj := inspectionTestObject("Event", ns, name, name, "1")
		obj.SetCreationTimestamp(metav1.NewTime(base.Add(time.Duration(i) * time.Minute)))
		obj.Object["type"] = "Warning"
		obj.Object["involvedObject"] = map[string]any{"kind": kind, "apiVersion": "v1", "name": name, "namespace": ns}
		key, summary, err := projectInspectionObject(inspectionResources[len(inspectionResources)-1], obj)
		if err != nil {
			t.Fatal(err)
		}
		events[key] = summary
	}
	guest := newBrowser(t, admin.mux)
	identityRequest(t, guest, "GET", "/api/overview", nil, 401)
	identityRequest(t, guest, "POST", "/api/auth/login", map[string]string{"username": account.Username, "password": identityTestPassword}, 200)
	guest.readSession(t)
	overview := func(b *authBrowser, path string) overviewResult {
		return decodeIdentity[overviewResult](t, identityRequest(t, b, "GET", "/api/overview"+path, nil, 200))
	}
	for _, b := range []*authBrowser{guest, admin} {
		if v := overview(b, ""); len(v.Clusters)+len(v.Choices)+len(v.Events) != 0 {
			t.Fatal("未获授权的账号不应看到任何集群数据")
		}
	}
	memberPath := identityMemberPath(group.ID, account.ID)
	identityRequest(t, admin, "PUT", memberPath, struct{}{}, 204)
	identityRequest(t, admin, "PUT", fmt.Sprintf("/api/groups/%d/scopes/1", group.ID), map[string]string{"scope": "namespace", "namespace": "default"}, 204)
	member := overview(guest, "?clusterId=1")
	if len(member.Clusters) != 1 || len(member.Choices) != 1 || len(member.Events) != 12 ||
		member.Events[0].Name != "event-12" || member.Events[11].Name != "event-01" {
		t.Fatal("事件必须按授权筛选后再排序截取")
	}
	scope := member.Clusters[0]
	if scope.Whole || scope.Connection != "" || len(scope.Unready) != 0 || len(scope.Resources) != 7 {
		t.Fatal("命名空间成员获得了集群级数据")
	}
	for _, row := range scope.Resources {
		if row.Kind == "Node" || row.Kind == "Pod" && (*row.Count != 1 || *row.Ready != 1 || !row.DataAt.Equal(base)) ||
			row.Kind == "Event" && (*row.Count != 13 || *row.Warnings != 13) {
			t.Fatal("资源数量或时间泄露了范围外的对象")
		}
	}
	whole := overview(owner, "?clusterId=1")
	if len(whole.Choices) != 3 || len(whole.Clusters) != 1 || whole.Clusters[0].Connection != "connected" ||
		!slices.Equal(whole.Clusters[0].Unready, []string{"node-private"}) || whole.Events[0].Kind != "Node" {
		t.Fatal("负责人看不到所选整集群的摘要")
	}
	waiting := overview(owner, "?clusterId=2").Clusters[0]
	for _, row := range waiting.Resources {
		if row.Count != nil || row.State != "syncing" || row.DataAt != nil {
			t.Fatal("首次同步前未知数被显示为零")
		}
	}
	identityRequest(t, admin, "DELETE", memberPath, struct{}{}, 204)
	denied := identityRequest(t, guest, "GET", "/api/overview?clusterId=1", nil, 404)
	unknown := identityRequest(t, guest, "GET", "/api/overview?clusterId=999", nil, 404)
	if denied.Body.String() != unknown.Body.String() || strings.Contains(denied.Body.String(), "开发集群") ||
		len(overview(guest, "").Events) != 0 {
		t.Fatal("退组后旧会话仍可读取或推断集群")
	}
	identityRequest(t, guest, "GET", "/api/overview?clusterId=-1", nil, 400)
}

func TestInspectionAuthorizedTargetUsesCurrentGroupAndClient(t *testing.T) {
	db, admin, _, _, group, member := delegationFixture(t)
	auth := newAuthService(db, "")
	svc := newInspection(t.Context(), auth)
	defer svc.close()
	mux := http.NewServeMux()
	auth.register(mux)
	auth.registerIdentityAdmin(mux)
	currentAdmin := &authBrowser{mux: mux, cookies: admin.cookies, state: admin.state}
	browser := newBrowser(t, mux)
	identityRequest(t, browser, "POST", "/api/auth/login", map[string]string{"username": member.Username, "password": identityTestPassword}, 200)
	r, err := http.NewRequest(http.MethodGet, "https://localhost/api/overview", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.AddCookie(browser.cookies[sessionCookie])
	raw := cookieToken(r, sessionCookie)

	identityRequest(t, currentAdmin, "PUT", identityMemberPath(group.ID, member.ID), struct{}{}, 204)
	grantPath := fmt.Sprintf("/api/groups/%d/scopes/1", group.ID)
	grant := map[string]string{"scope": "namespace", "namespace": "orders"}
	identityRequest(t, currentAdmin, "PUT", grantPath, grant, 204)
	clientCtx, closeClient := context.WithCancel(t.Context())
	defer closeClient()
	client := &clusterClient{lifetime: clientCtx}
	svc.clusters[1] = &inspectionCluster{client: client, identity: "dev"}
	if c, uid, err := svc.authorizedTarget(t.Context(), raw, 1, "orders"); err != nil || uid != "dev" || c != client {
		t.Fatal("未取得当前代已授权客户端")
	}
	status := func(cluster int64, ns string) int {
		t.Helper()
		_, _, err := svc.authorizedTarget(t.Context(), raw, cluster, ns)
		var p *authProblem
		if !errors.As(err, &p) {
			t.Fatalf("缺少授权或连接错误: %v", err)
		}
		return p.status
	}
	if status(1, "") != 404 || status(1, "other") != 404 || status(2, "orders") != 404 {
		t.Fatal("错误地扩大了授权范围")
	}
	closeClient()
	if status(1, "orders") != 503 {
		t.Fatal("已取消的客户端仍能被新请求使用")
	}
	change := auth.scopeChanges()
	identityRequest(t, currentAdmin, "DELETE", grantPath, grant, 204)
	select {
	case <-change:
	default:
		t.Fatal("运行中的读取未收到撤权通知")
	}
	if status(1, "orders") != 404 {
		t.Fatal("撤权后需要隐藏原目标的存在性")
	}
}
