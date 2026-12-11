package main

import (
	"context"
	"reflect"
	"slices"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	patchmeta "k8s.io/apimachinery/third_party/forked/golang/json"
)

// 仅读取固定内置 API 类型的 JSON 字段和 strategic merge key，不做默认化。
var releaseTypes = func() *runtime.Scheme {
	s := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, appsv1.AddToScheme, batchv1.AddToScheme, networkingv1.AddToScheme, storagev1.AddToScheme} {
		utilruntime.Must(add(s))
	}
	return s
}()

func reconcileRelease(ctx context.Context, client *clusterClient, item releaseItem, marker string) (releaseReceipt, error) {
	r, err := releaseItemResource(item)
	if err != nil || !validReleaseToken(marker) {
		return releaseReceipt{}, errReleaseUncertain
	}
	verbs, err := releaseVerbs(ctx, client, item.Kind, r)
	if err != nil || !slices.Contains(verbs, "get") {
		return releaseReceipt{}, errReleaseUncertain
	}
	live, err := getReleaseObject(ctx, client, item)
	if err != nil || live.GetAnnotations()[releaseMarkerKey] != marker || item.PriorUID != "" && string(live.GetUID()) != item.PriorUID {
		return releaseReceipt{}, errReleaseUncertain
	}
	if item.Mode == "rollback" {
		if string(live.GetUID()) != item.Rollback.UID || live.GetResourceVersion() == item.Rollback.ResourceVersion {
			return releaseReceipt{}, errReleaseUncertain
		}
		readCtx, api, done, err := releaseObservationAPI(ctx, client)
		if err != nil {
			return releaseReceipt{}, errReleaseUncertain
		}
		defer done()
		template, err := releaseRollbackTemplate(readCtx, api, live, item.Rollback.Revision)
		if err != nil || !reflect.DeepEqual(releasePodTemplate(live), template) {
			return releaseReceipt{}, errReleaseUncertain
		}
	} else {
		desired := item.Manifest
		if item.Mode == "form" && item.Kind == "Ingress" {
			desired = (&unstructured.Unstructured{Object: desired}).DeepCopy().Object
			if err := mergeReleaseIngressRules(desired, live.Object); err != nil {
				return releaseReceipt{}, errReleaseUncertain
			}
		}
		model, err := releaseTypes.New(schema.FromAPIVersionAndKind(item.APIVersion, item.Kind))
		if err != nil || !releaseFieldsMatch(desired, live.Object, reflect.TypeOf(model), "") {
			return releaseReceipt{}, errReleaseUncertain
		}
	}
	return receiptForRelease(live), nil
}

// 比较本次声明的全部字段。普通数组按顺序逐项核对，关联数组按 Kubernetes
// 定义的键匹配，允许其他管理者添加 sidecar 或 API 对对象补默认字段。
func releaseFieldsMatch(want, got any, t reflect.Type, mergeKey string) bool {
	if t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch v := want.(type) {
	case map[string]any:
		actual, ok := got.(map[string]any)
		if !ok {
			return false
		}
		for k, value := range v {
			var field reflect.Type
			var key string
			if t != nil {
				switch t.Kind() {
				case reflect.Map:
					field = t.Elem()
				case reflect.Struct:
					field, _, key, _ = patchmeta.LookupPatchMetadataForStruct(t, k)
				}
			}
			if !releaseFieldsMatch(value, actual[k], field, key) {
				return false
			}
		}
		return true
	case []any:
		actual, ok := got.([]any)
		if !ok || len(actual) < len(v) {
			return false
		}
		var element reflect.Type
		if t != nil && t.Kind() == reflect.Slice {
			element = t.Elem()
		}
		if mergeKey != "" && len(v) != 0 {
			index := make(map[any][]map[string]any, len(actual))
			for _, entry := range actual {
				m := releaseMap(entry)
				key := m[mergeKey]
				if !releaseMergeKey(key) {
					return false
				}
				index[key] = append(index[key], m)
			}
			for _, entry := range v {
				fields := releaseMap(entry)
				key := fields[mergeKey]
				if !releaseMergeKey(key) {
					return false
				}
				candidates := index[key]
				if len(candidates) > 1 && (element != reflect.TypeFor[corev1.ServicePort]() || fields["protocol"] == nil && fields["name"] == nil) {
					return false
				}
				match := -1
				for i, candidate := range candidates {
					if candidate != nil && releaseFieldsMatch(entry, candidate, element, "") {
						if match >= 0 {
							return false
						}
						match = i
					}
				}
				if match < 0 {
					return false
				}
				candidates[match] = nil
			}
			return true
		}
		if len(actual) != len(v) {
			return false
		}
		for i, entry := range v {
			if !releaseFieldsMatch(entry, actual[i], element, "") {
				return false
			}
		}
		return true
	default:
		if t == reflect.TypeFor[resource.Quantity]() {
			a, aOK := want.(string)
			b, bOK := got.(string)
			if aOK && bOK {
				left, errA := resource.ParseQuantity(a)
				right, errB := resource.ParseQuantity(b)
				return errA == nil && errB == nil && left.Equal(right)
			}
		}
		return reflect.DeepEqual(want, got)
	}
}

func releaseMergeKey(v any) bool {
	switch v.(type) {
	case string, int64, float64:
		return true
	default:
		return false
	}
}
