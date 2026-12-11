package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"

	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
)

var (
	releaseObjectGone    = &authProblem{404, "目标对象已不存在"}
	releaseObjectRebuilt = &authProblem{409, "同名对象已重建，原回执对应的实例已不存在"}
	releaseObjectChanged = &authProblem{409, "Deployment 已发生并发修改，请刷新修订后重新选择"}
	releaseReadFailed    = &authProblem{503, "暂时无法从集群读取当前状态"}
	releaseInvalidReply  = &authProblem{502, "集群返回的对象信息不完整，无法核实结果"}
)

// 哈希和回滚共用 API 实际接纳的 Pod 模板。操作副本以保留原对象和模板内的其他字段。
func releasePodTemplate(obj *unstructured.Unstructured) map[string]any {
	var path []string
	switch obj.GetKind() {
	case "Deployment", "ReplicaSet", "StatefulSet", "DaemonSet", "Job":
		path = []string{"spec", "template"}
	case "CronJob":
		path = []string{"spec", "jobTemplate", "spec", "template"}
	default:
		return nil
	}
	template, _, _ := unstructured.NestedMap(obj.Object, path...)
	containers, _, _ := unstructured.NestedFieldNoCopy(template, "spec", "containers")
	if entries, ok := containers.([]any); !ok || len(entries) == 0 {
		return nil
	}
	if meta, ok := template["metadata"].(map[string]any); ok {
		if labels, ok := meta["labels"].(map[string]any); ok {
			delete(labels, appsv1.DefaultDeploymentUniqueLabelKey)
			if len(labels) == 0 {
				delete(meta, "labels")
			}
		}
		if len(meta) == 0 {
			delete(template, "metadata")
		}
	}
	return template
}

func releaseTemplateDigest(template map[string]any) string {
	if template == nil {
		return ""
	}
	// encoding/json 按键排序，保留容器、参数和其他数组的顺序。
	data, err := json.Marshal(template)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func receiptForRelease(obj *unstructured.Unstructured) releaseReceipt {
	if obj == nil {
		return releaseReceipt{}
	}
	return releaseReceipt{
		UID: string(obj.GetUID()), ResourceVersion: obj.GetResourceVersion(),
		Generation: obj.GetGeneration(), TemplateHash: releaseTemplateDigest(releasePodTemplate(obj)),
	}
}

// 写入后丢失回执由执行器按操作标记核对。即使网关返回 Retry-After 也只发一次 PATCH。
type releaseObservationREST struct{ rest.Interface }

func (r releaseObservationREST) Patch(mediaType types.PatchType) *rest.Request {
	return r.Interface.Patch(mediaType).MaxRetries(0)
}

func releaseObservationAPI(ctx context.Context, client *clusterClient) (context.Context, dynamic.Interface, func(), error) {
	if ctx.Err() != nil || client == nil || client.http == nil || client.http.Transport == nil || client.lifetime == nil || client.lifetime.Err() != nil {
		return nil, nil, nil, releaseReadFailed
	}
	cfg := dynamic.ConfigFor(&rest.Config{Host: client.origin, UserAgent: "KubeAtlas", QPS: 5, Burst: 10, WarningHandlerWithContext: rest.NoWarnings{}})
	bounded := &http.Client{Transport: inspectionTransport{client.http.Transport}, CheckRedirect: client.http.CheckRedirect}
	connection, err := rest.UnversionedRESTClientForConfigAndClient(cfg, bounded)
	if err != nil {
		return nil, nil, nil, releaseReadFailed
	}
	ctx, cancel := context.WithTimeout(ctx, clusterRequestTimeout)
	stop := context.AfterFunc(client.lifetime, cancel)
	closeSession := func() {
		stop()
		cancel()
	}
	return ctx, dynamic.New(releaseObservationREST{connection}), closeSession, nil
}

func releaseObservationError(err error) error {
	switch {
	case apierrors.IsNotFound(err):
		return releaseObjectGone
	case apierrors.IsForbidden(err), apierrors.IsUnauthorized(err):
		return &authProblem{403, "集群未授权此次资源访问"}
	default:
		return releaseReadFailed
	}
}

func releaseObservedResource(kind string) schema.GroupVersionResource {
	if kind == "PersistentVolumeClaim" {
		return schema.GroupVersionResource{Version: "v1", Resource: "persistentvolumeclaims"}
	}
	for _, resource := range inspectionResources {
		if resource.kind == kind {
			return resource.gvr
		}
	}
	return schema.GroupVersionResource{}
}

func releaseGetInstance(ctx context.Context, api dynamic.Interface, kind, namespace, name, uid string) (*unstructured.Unstructured, error) {
	if !validReleaseToken(uid) || len(validation.IsDNS1123Label(namespace)) != 0 || len(validation.IsDNS1123Subdomain(name)) != 0 {
		return nil, badBody
	}
	gvr := releaseObservedResource(kind)
	obj, err := api.Resource(gvr).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, releaseObservationError(err)
	}
	if ctx.Err() != nil {
		return nil, releaseReadFailed
	}
	if obj.GetAPIVersion() != gvr.GroupVersion().String() || obj.GetKind() != kind ||
		obj.GetNamespace() != namespace || obj.GetName() != name || obj.GetUID() == "" {
		return nil, releaseInvalidReply
	}
	if string(obj.GetUID()) != uid {
		return nil, releaseObjectRebuilt
	}
	if obj.GetDeletionTimestamp() != nil {
		return nil, &authProblem{409, "原对象正在删除"}
	}
	return obj, nil
}

// 一个命名空间内按一致的分页列表查找控制器子对象。只把归属已确认的项交给调用者。
func visitReleaseChildren(ctx context.Context, api dynamic.Interface, parent *unstructured.Unstructured, kind string, visit func(*unstructured.Unstructured)) error {
	gvr := releaseObservedResource(kind)
	resource := api.Resource(gvr).Namespace(parent.GetNamespace())
	owner := diagnosticOwner{parent.GetKind(), parent.GetName(), string(parent.GetUID())}
	options := metav1.ListOptions{Limit: 40}
	var version string
	for {
		page, err := resource.List(ctx, options)
		if err != nil {
			// 子资源集合不可读时，父对象仍可能存在。
			if apierrors.IsNotFound(err) {
				return releaseReadFailed
			}
			return releaseObservationError(err)
		}
		if ctx.Err() != nil {
			return releaseReadFailed
		}
		if page.GetAPIVersion() != gvr.GroupVersion().String() || page.GetKind() != kind+"List" ||
			(options.Continue != "" && page.GetResourceVersion() != version) {
			return releaseInvalidReply
		}
		version = page.GetResourceVersion()
		for i := range page.Items {
			child := &page.Items[i]
			if child.GetNamespace() == parent.GetNamespace() && child.GetAPIVersion() == gvr.GroupVersion().String() &&
				child.GetKind() == kind && child.GetUID() != "" && len(validation.IsDNS1123Subdomain(child.GetName())) == 0 &&
				child.GetDeletionTimestamp() == nil && diagnosticController(child) == owner {
				visit(child)
			}
		}
		next := page.GetContinue()
		if next == "" {
			return nil
		}
		if next == options.Continue || version == "" {
			return releaseInvalidReply
		}
		options.Continue = next
	}
}

func releaseProgress(ctx context.Context, client *clusterClient, item releaseItem, receipt releaseReceipt) string {
	switch item.Kind {
	case "NetworkPolicy":
		if receipt.UID == "" {
			return "缺少 API 接纳回执"
		}
		return "API 已接纳网络策略，流量规则由目标集群网络插件执行"
	case "Deployment", "StatefulSet", "DaemonSet", "Job", "CronJob", "PersistentVolumeClaim":
	default:
		return ""
	}
	if receipt.UID == "" {
		return "回执缺少对象 UID，无法核实本次进度"
	}
	if item.APIVersion != "" && item.APIVersion != releaseObservedResource(item.Kind).GroupVersion().String() {
		return badBody.Error()
	}
	ctx, api, done, err := releaseObservationAPI(ctx, client)
	if err != nil {
		return err.Error()
	}
	defer done()
	obj, err := releaseGetInstance(ctx, api, item.Kind, item.Namespace, item.Name, receipt.UID)
	if err != nil {
		return err.Error()
	}
	if item.Kind == "PersistentVolumeClaim" {
		phase, _, _ := unstructured.NestedString(obj.Object, "status", "phase")
		switch phase {
		case "Bound":
			return "已绑定"
		case "Lost":
			return "绑定卷已丢失"
		case "Pending", "":
			return "等待绑定"
		default:
			return "绑定状态待核实"
		}
	}
	if receipt.Generation > obj.GetGeneration() {
		return "等待集群报告目标代次"
	}
	hash := releaseTemplateDigest(releasePodTemplate(obj))
	if receipt.TemplateHash == "" || hash == "" {
		return "缺少可核实的 Pod 模板，无法确认本次进度"
	}
	if hash != receipt.TemplateHash {
		return "本次发布的 Pod 模板已被替换"
	}
	// Deployment 控制器写修订注解也会增加 generation。只要 UID 和已接纳的模板仍相同，
	// 等控制器观察当前代次后，就能继续从匹配此模板的 ReplicaSet 读取就绪数。
	if item.Kind != "Deployment" && receipt.Generation > 0 && receipt.Generation != obj.GetGeneration() {
		return "对象已更新到后续代次"
	}
	switch item.Kind {
	case "Job":
		return releaseJobProgress(obj)
	case "CronJob":
		return releaseCronProgress(ctx, api, obj)
	}
	observed, _, _ := unstructured.NestedInt64(obj.Object, "status", "observedGeneration")
	if receipt.Generation <= 0 || observed < obj.GetGeneration() {
		return "等待控制器观察本次发布的目标代次"
	}
	if item.Kind == "Deployment" {
		return releaseDeploymentProgress(ctx, api, obj, hash)
	}
	return releaseSetProgress(obj)
}
