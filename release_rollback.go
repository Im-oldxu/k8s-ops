package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
)

const releaseRSRevisionKey = "deployment.kubernetes.io/revision"

type releaseRevision struct {
	Revision string `json:"revision"`
	Image    string `json:"image"`
}

type releaseRevisionList struct {
	UID             string            `json:"uid"`
	ResourceVersion string            `json:"resourceVersion"`
	Revisions       []releaseRevision `json:"revisions"`
}

func releaseRevisionImages(template map[string]any) string {
	containers, _, _ := unstructured.NestedFieldNoCopy(template, "spec", "containers")
	entries, _ := containers.([]any)
	var images []string
	for _, entry := range entries {
		container, _ := entry.(map[string]any)
		if image, _ := container["image"].(string); image != "" {
			images = append(images, image)
		}
	}
	return strings.Join(images, ", ")
}

func releaseRevisions(ctx context.Context, client *clusterClient, namespace, name, uid string) (releaseRevisionList, error) {
	ctx, api, done, err := releaseObservationAPI(ctx, client)
	if err != nil {
		return releaseRevisionList{}, err
	}
	defer done()
	deployment, err := releaseGetInstance(ctx, api, "Deployment", namespace, name, uid)
	if err != nil {
		return releaseRevisionList{}, err
	}
	if !validReleaseToken(deployment.GetResourceVersion()) {
		return releaseRevisionList{}, releaseInvalidReply
	}
	// 重复的修订号无法指明唯一的模板。只向页面提供可唯一选定的修订。
	byNumber := make(map[int64]releaseRevision)
	err = visitReleaseChildren(ctx, api, deployment, "ReplicaSet", func(rs *unstructured.Unstructured) {
		revision := rs.GetAnnotations()[releaseRSRevisionKey]
		number, err := strconv.ParseInt(revision, 10, 64)
		if err != nil || number < 1 || strconv.FormatInt(number, 10) != revision {
			return
		}
		template := releasePodTemplate(rs)
		if _, seen := byNumber[number]; seen || template == nil {
			byNumber[number] = releaseRevision{}
			return
		}
		byNumber[number] = releaseRevision{Revision: revision, Image: releaseRevisionImages(template)}
	})
	if err != nil {
		return releaseRevisionList{}, err
	}
	numbers := make([]int64, 0, len(byNumber))
	for number, revision := range byNumber {
		if revision.Revision != "" {
			numbers = append(numbers, number)
		}
	}
	sort.Slice(numbers, func(i, j int) bool { return numbers[i] > numbers[j] })
	list := releaseRevisionList{UID: uid, ResourceVersion: deployment.GetResourceVersion(), Revisions: make([]releaseRevision, 0, len(numbers))}
	for _, number := range numbers {
		list.Revisions = append(list.Revisions, byNumber[number])
	}
	return list, nil
}

func releaseRollbackTemplate(ctx context.Context, api dynamic.Interface, deployment *unstructured.Unstructured, revision string) (map[string]any, error) {
	matches := 0
	var template map[string]any
	err := visitReleaseChildren(ctx, api, deployment, "ReplicaSet", func(rs *unstructured.Unstructured) {
		if rs.GetAnnotations()[releaseRSRevisionKey] == revision {
			matches++
			template = releasePodTemplate(rs)
		}
	})
	switch {
	case err != nil:
		return nil, err
	case matches == 0:
		return nil, &authProblem{409, "所选修订已清理或已不属于此 Deployment"}
	case matches > 1:
		return nil, &authProblem{409, "所选修订对应多个 ReplicaSet，无法唯一确定回滚模板"}
	case template == nil:
		return nil, &authProblem{409, "所选修订的 Pod 模板不完整"}
	default:
		return template, nil
	}
}

type releaseRollbackOp struct {
	Op    string `json:"op"`
	Path  string `json:"path"`
	Value any    `json:"value"`
}

func writeReleaseRollback(ctx context.Context, client *clusterClient, item releaseItem, marker string) (releaseReceipt, error) {
	target := item.Rollback
	if target != nil && target.ResourceVersion == "" {
		return releaseReceipt{}, &authProblem{409, "缺少选版时的资源版本，请刷新修订后重新选择"}
	}
	if !validReleaseRollback(target) || !validReleaseToken(marker) || item.Kind != "Deployment" || item.APIVersion != "apps/v1" ||
		item.ClusterID != target.ClusterID || item.Namespace != target.Namespace || item.Name != target.Name {
		return releaseReceipt{}, badBody
	}
	ctx, api, done, err := releaseObservationAPI(ctx, client)
	if err != nil {
		return releaseReceipt{}, err
	}
	defer done()
	deployment, err := releaseGetInstance(ctx, api, "Deployment", item.Namespace, item.Name, target.UID)
	if err != nil {
		return releaseReceipt{}, err
	}
	if deployment.GetResourceVersion() != target.ResourceVersion {
		return releaseReceipt{}, releaseObjectChanged
	}
	template, err := releaseRollbackTemplate(ctx, api, deployment, target.Revision)
	if err != nil {
		return releaseReceipt{}, err
	}
	// 注解容器不存在时原子创建；已有容器仅写单键。两个前置条件覆盖读取至 PATCH 之间的并发变更。
	annotation := releaseRollbackOp{"add", "/metadata/annotations/" + strings.ReplaceAll(releaseMarkerKey, "/", "~1"), marker}
	if deployment.GetAnnotations() == nil {
		annotation = releaseRollbackOp{"add", "/metadata/annotations", map[string]string{releaseMarkerKey: marker}}
	}
	patch, err := json.Marshal([]releaseRollbackOp{
		{"test", "/metadata/uid", target.UID},
		{"test", "/metadata/resourceVersion", target.ResourceVersion},
		{"replace", "/spec/template", template},
		annotation,
	})
	if err != nil {
		return releaseReceipt{}, releaseInvalidReply
	}
	if ctx.Err() != nil || client.lifetime.Err() != nil {
		return releaseReceipt{}, releaseReadFailed
	}
	resource := api.Resource(releaseObservedResource("Deployment")).Namespace(item.Namespace)
	updated, err := resource.Patch(ctx, item.Name, types.JSONPatchType, patch, metav1.PatchOptions{})
	if err != nil {
		return releaseReceipt{}, releaseRollbackFailure(ctx, api, target, marker, err)
	}
	if ctx.Err() != nil || client.lifetime.Err() != nil || !matchesReleaseObject(updated, item) ||
		string(updated.GetUID()) != target.UID || updated.GetAnnotations()[releaseMarkerKey] != marker {
		return releaseReceipt{}, errReleaseUncertain
	}
	receipt := receiptForRelease(updated)
	if receipt.Generation <= 0 || receipt.TemplateHash == "" {
		return releaseReceipt{}, errReleaseUncertain
	}
	return receipt, nil
}

// apiserver 对 JSON Patch test 失败也可返回 422。重新读取以区分对象重建、版本竞争和准入拒绝。
func releaseRollbackFailure(ctx context.Context, api dynamic.Interface, target *releaseRollback, marker string, err error) error {
	var status apierrors.APIStatus
	if !errors.As(err, &status) {
		return errReleaseUncertain
	}
	switch code := status.Status().Code; {
	case code == http.StatusConflict || code == http.StatusUnprocessableEntity:
		current, readErr := releaseGetInstance(ctx, api, "Deployment", target.Namespace, target.Name, target.UID)
		switch {
		case readErr == releaseObjectRebuilt || readErr == releaseObjectGone:
			return readErr
		case readErr == nil && current.GetAnnotations()[releaseMarkerKey] == marker:
			return errReleaseUncertain
		case code == http.StatusConflict || readErr == nil && current.GetResourceVersion() != target.ResourceVersion:
			return releaseObjectChanged
		default:
			return &authProblem{409, "集群拒绝回滚模板或对象前置条件，请刷新修订"}
		}
	case code == http.StatusForbidden || code == http.StatusUnauthorized || code == http.StatusNotFound:
		return releaseObservationError(err)
	case code >= 400 && code < 500 && code != http.StatusRequestTimeout:
		return &authProblem{int(code), "集群拒绝了 Deployment 回滚请求"}
	default:
		return errReleaseUncertain
	}
}
