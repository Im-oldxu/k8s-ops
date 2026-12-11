package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	kubejson "sigs.k8s.io/json"
)

const releaseFieldManager = "kubeatlas-release"

var (
	errReleaseUncertain = errors.New("写入可能已派发，现有证据无法核实结果")
	errReleaseDiscovery = errors.New("集群未提供该资源版本、作用域或所需操作")
	errReleaseVersion   = errors.New("资源版本或字段所有权冲突，请刷新后核对")
	errReleaseExists    = errors.New("目标名称已被使用，本次新建未提交")
)

func (r releaseResource) apiPath() string {
	if r.version == "v1" {
		return "/api/v1"
	}
	return "/apis/" + r.version
}

func (r releaseResource) collection(namespace string) string {
	path := r.apiPath()
	if r.namespaced {
		path += "/namespaces/" + namespace
	}
	return path + "/" + r.plural
}

func releaseVerbs(ctx context.Context, client *clusterClient, kind string, resource releaseResource) (metav1.Verbs, error) {
	if client == nil || client.http == nil || client.lifetime == nil || client.limiter == nil {
		return nil, errClusterClosed
	}
	var list struct {
		Kind, GroupVersion string
		APIVersion         json.RawMessage
		Resources          []struct {
			Name, Kind, Group, Version string
			Namespaced                 *bool
			Verbs                      metav1.Verbs
		}
	}
	if err := client.request(ctx, http.MethodGet, resource.apiPath(), clusterJSON, nil, &list); err != nil {
		return nil, err
	}
	// Kubernetes 核心 /api/v1 的 discovery 使用 legacy 编码，可以省略 TypeMeta.apiVersion。
	var apiVersion string
	versionOK := len(list.APIVersion) == 0 && resource.version == "v1" || json.Unmarshal(list.APIVersion, &apiVersion) == nil && apiVersion == "v1"
	if list.Kind == "APIResourceList" && versionOK && list.GroupVersion == resource.version {
		group, version, grouped := strings.Cut(resource.version, "/")
		if !grouped {
			group, version = "", resource.version
		}
		for _, r := range list.Resources {
			if r.Kind == kind && r.Name == resource.plural && r.Namespaced != nil && *r.Namespaced == resource.namespaced &&
				(r.Group == "" || r.Group == group) && (r.Version == "" || r.Version == version) && len(r.Verbs) != 0 {
				return r.Verbs, nil
			}
		}
	}
	return nil, errReleaseDiscovery
}

func releaseItemResource(item releaseItem) (releaseResource, error) {
	r, ok := releaseResources[item.Kind]
	if !ok || item.APIVersion != r.version || !validReleaseName(item.Kind, item.Name) || item.ClusterID <= 0 ||
		r.namespaced != (item.Namespace != "") || r.namespaced && len(validation.IsDNS1123Label(item.Namespace)) != 0 ||
		item.PriorUID != "" && !validReleaseToken(item.PriorUID) {
		return r, errReleaseInput
	}
	if item.Conflict || item.Issue != "" {
		return r, errors.New("发布项仍有待解决的问题")
	}
	if item.Mode == "rollback" {
		rb := item.Rollback
		if item.Kind != "Deployment" || !validReleaseRollback(rb) || item.ClusterID != rb.ClusterID ||
			item.Namespace != rb.Namespace || item.Name != rb.Name {
			return r, errReleaseInput
		}
		return r, nil
	}
	if item.Rollback != nil || (item.Mode != "apply" && item.Mode != "create" && !(item.Mode == "form" && r.form)) {
		return r, errReleaseInput
	}
	meta := releaseMap(item.Manifest, "metadata")
	if item.Manifest["apiVersion"] != item.APIVersion || item.Manifest["kind"] != item.Kind || meta["name"] != item.Name ||
		r.namespaced && meta["namespace"] != item.Namespace || !r.namespaced && meta["namespace"] != nil ||
		meta["generateName"] != nil {
		return r, errReleaseInput
	}
	return r, releaseCheckFields(item.Manifest)
}

func matchesReleaseObject(obj *unstructured.Unstructured, item releaseItem) bool {
	if obj == nil {
		return false
	}
	meta := releaseMap(obj.Object, "metadata")
	ns, present := meta["namespace"]
	return (!present || ns == item.Namespace) && obj.GetAPIVersion() == item.APIVersion && obj.GetKind() == item.Kind &&
		obj.GetName() == item.Name && obj.GetNamespace() == item.Namespace &&
		validReleaseToken(string(obj.GetUID())) && validReleaseToken(obj.GetResourceVersion()) && meta["deletionTimestamp"] == nil
}

// 读写均经登记客户端的定址、TLS、限速和生命周期。变更只调用一次传输层；
// 已交给传输层后丢失连接、收到网关错误或读不到回执，都只能通过具名 GET 核对。
func releaseObjectRequest(ctx context.Context, client *clusterClient, method, path, contentType string, body map[string]any) (*unstructured.Unstructured, error) {
	ctx, cancel := context.WithTimeout(ctx, clusterRequestTimeout)
	stop := context.AfterFunc(client.lifetime, cancel)
	defer stop()
	defer cancel()
	if client.lifetime.Err() != nil {
		return nil, errClusterClosed
	}
	if err := client.limiter.Wait(ctx); err != nil {
		return nil, safeClusterError(err)
	}
	var input io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, errReleaseInput
		}
		defer clear(b)
		input = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, client.origin+path, input)
	if err != nil {
		return nil, errClusterOrigin
	}
	req.Header.Set("Accept", clusterJSON)
	req.Header.Set("User-Agent", "KubeAtlas")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if ctx.Err() != nil || client.lifetime.Err() != nil {
		return nil, errClusterClosed
	}
	write := method != http.MethodGet
	resp, err := client.http.Do(req)
	if err != nil {
		if write {
			return nil, errReleaseUncertain
		}
		return nil, safeClusterError(err)
	}
	defer resp.Body.Close()
	switch status := resp.StatusCode; {
	case status == http.StatusUnauthorized:
		return nil, errClusterAuth
	case status == http.StatusForbidden:
		return nil, errClusterDenied
	case status == http.StatusNotFound:
		return nil, errClusterAbsent
	case status == http.StatusConflict && method == http.MethodPost:
		return nil, errReleaseExists
	case status == http.StatusConflict:
		return nil, errReleaseVersion
	case status == http.StatusUnprocessableEntity || status == http.StatusBadRequest:
		return nil, errors.New("集群拒绝了资源字段、不可变配置或准入条件")
	case status == http.StatusTooManyRequests:
		return nil, errors.New("集群暂时限制请求频率")
	case status >= 400 && status < 500 && status != http.StatusRequestTimeout:
		return nil, errors.New("集群拒绝了此次资源请求")
	case status != http.StatusOK && status != http.StatusCreated:
		if write {
			return nil, errReleaseUncertain
		}
		return nil, errClusterReply
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, sensitiveObjectLimit+1))
	defer clear(b)
	var obj map[string]any
	if err != nil || len(b) > sensitiveObjectLimit || ctx.Err() != nil || client.lifetime.Err() != nil ||
		kubejson.UnmarshalCaseSensitivePreserveInts(b, &obj) != nil || obj == nil {
		if write {
			return nil, errReleaseUncertain
		}
		return nil, errClusterReply
	}
	return &unstructured.Unstructured{Object: obj}, nil
}

func getReleaseObject(ctx context.Context, client *clusterClient, item releaseItem) (*unstructured.Unstructured, error) {
	path := releaseResources[item.Kind].collection(item.Namespace) + "/" + item.Name
	obj, err := releaseObjectRequest(ctx, client, http.MethodGet, path, "", nil)
	if err == nil && !matchesReleaseObject(obj, item) {
		return nil, errClusterReply
	}
	return obj, err
}

func validateReleaseBackends(ctx context.Context, client *clusterClient, item releaseItem, items []releaseItem) error {
	if item.Kind != "Ingress" {
		return nil
	}
	if _, err := releaseItemResource(item); err != nil {
		return err
	}
	names, err := releaseIngressServices(item.Manifest)
	if err != nil {
		return err
	}
	planned := make(map[string]bool)
	for _, svc := range items {
		if svc.ClusterID == item.ClusterID && svc.Namespace == item.Namespace && svc.Kind == "Service" {
			if _, err := releaseItemResource(svc); err == nil {
				planned[svc.Name] = true
			}
		}
	}
	var checkedVerbs bool
	for _, name := range names {
		if planned[name] {
			continue
		}
		if !checkedVerbs {
			verbs, err := releaseVerbs(ctx, client, "Service", releaseResources["Service"])
			if err != nil {
				return err
			}
			if !slices.Contains(verbs, "get") {
				return errReleaseDiscovery
			}
			checkedVerbs = true
		}
		service := releaseItem{Kind: "Service", APIVersion: "v1", Namespace: item.Namespace, Name: name}
		if _, err := getReleaseObject(ctx, client, service); err != nil {
			if errors.Is(err, errClusterAbsent) {
				return errReleaseBackend
			}
			return err
		}
	}
	return nil
}

func writeRelease(ctx context.Context, client *clusterClient, item releaseItem, marker string) (releaseReceipt, error) {
	r, err := releaseItemResource(item)
	if err != nil {
		return releaseReceipt{}, err
	}
	if !validReleaseToken(marker) {
		return releaseReceipt{}, errReleaseInput
	}
	verbs, err := releaseVerbs(ctx, client, item.Kind, r)
	if err != nil {
		return releaseReceipt{}, err
	}
	if item.Mode == "rollback" {
		if !slices.Contains(verbs, "get") || !slices.Contains(verbs, "patch") {
			return releaseReceipt{}, errReleaseDiscovery
		}
		rsVerbs, err := releaseVerbs(ctx, client, "ReplicaSet", releaseResource{"apps/v1", "replicasets", true, false})
		if err != nil {
			return releaseReceipt{}, err
		}
		if !slices.Contains(rsVerbs, "list") {
			return releaseReceipt{}, errReleaseDiscovery
		}
		return writeReleaseRollback(ctx, client, item, marker)
	}
	// 模板和元数据的修改只发生在这个目标的本次写入副本上。
	obj := (&unstructured.Unstructured{Object: item.Manifest}).DeepCopy()
	meta := releaseMap(obj.Object, "metadata")
	annotations, _ := meta["annotations"].(map[string]any)
	if annotations == nil {
		annotations = make(map[string]any)
		meta["annotations"] = annotations
	}
	annotations[releaseMarkerKey] = marker
	path := r.collection(item.Namespace)
	method, verb, media := http.MethodPatch, "patch", string(types.ApplyPatchType)
	var current *unstructured.Unstructured
	switch item.Mode {
	case "apply":
		if item.PriorUID != "" {
			meta["uid"] = item.PriorUID
		}
	case "create":
		method, verb, media = http.MethodPost, "create", clusterJSON
	case "form":
		if !slices.Contains(verbs, "get") {
			return releaseReceipt{}, errReleaseDiscovery
		}
		current, err = getReleaseObject(ctx, client, item)
		switch {
		case item.PriorUID != "" && errors.Is(err, errClusterAbsent):
			return releaseReceipt{}, releaseObjectGone
		case errors.Is(err, errClusterAbsent):
			method, verb, media = http.MethodPost, "create", clusterJSON
			if err := releaseFormCreate(obj); err != nil {
				return releaseReceipt{}, err
			}
		case err != nil:
			return releaseReceipt{}, err
		case item.PriorUID != "" && string(current.GetUID()) != item.PriorUID:
			return releaseReceipt{}, releaseObjectRebuilt
		default:
			media = string(types.StrategicMergePatchType)
			meta["resourceVersion"], meta["uid"] = current.GetResourceVersion(), string(current.GetUID())
			switch item.Kind {
			case "Ingress":
				err = mergeReleaseIngressRules(obj.Object, current.Object)
			case "Service":
				err = mergeReleaseServicePorts(obj.Object, current.Object)
			}
			if err != nil {
				return releaseReceipt{}, err
			}
		}
	}
	if !slices.Contains(verbs, verb) {
		return releaseReceipt{}, errReleaseDiscovery
	}
	if item.Kind == "Ingress" {
		// 启动写入前总是现读每个后端，包括计划中已先提交的 Service。
		check := item
		if current != nil {
			spec := make(map[string]any)
			maps.Copy(spec, releaseMap(current.Object, "spec"))
			maps.Copy(spec, releaseMap(obj.Object, "spec"))
			check.Manifest = maps.Clone(item.Manifest)
			check.Manifest["spec"] = spec
		}
		if err := validateReleaseBackends(ctx, client, check, nil); err != nil {
			return releaseReceipt{}, err
		}
	}
	if method == http.MethodPatch {
		path += "/" + item.Name
	}
	path += "?fieldManager=" + releaseFieldManager + "&fieldValidation=Strict"
	updated, err := releaseObjectRequest(ctx, client, method, path, media, obj.Object)
	if err != nil {
		return releaseReceipt{}, err
	}
	if !matchesReleaseObject(updated, item) || updated.GetAnnotations()[releaseMarkerKey] != marker ||
		item.PriorUID != "" && string(updated.GetUID()) != item.PriorUID ||
		current != nil && updated.GetUID() != current.GetUID() {
		return releaseReceipt{}, errReleaseUncertain
	}
	return receiptForRelease(updated), nil
}
