package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation"
	kubeyaml "k8s.io/apimachinery/pkg/util/yaml"
	kubejson "sigs.k8s.io/json"
	"sigs.k8s.io/yaml"
)

type releaseResource struct {
	version, plural  string
	namespaced, form bool
}

var releaseResources = map[string]releaseResource{
	"Deployment":            {"apps/v1", "deployments", true, true},
	"StatefulSet":           {"apps/v1", "statefulsets", true, true},
	"DaemonSet":             {"apps/v1", "daemonsets", true, true},
	"Job":                   {"batch/v1", "jobs", true, true},
	"CronJob":               {"batch/v1", "cronjobs", true, true},
	"Service":               {"v1", "services", true, true},
	"Ingress":               {"networking.k8s.io/v1", "ingresses", true, true},
	"ConfigMap":             {"v1", "configmaps", true, false},
	"Secret":                {"v1", "secrets", true, false},
	"PersistentVolumeClaim": {"v1", "persistentvolumeclaims", true, false},
	"NetworkPolicy":         {"networking.k8s.io/v1", "networkpolicies", true, false},
	"PersistentVolume":      {"v1", "persistentvolumes", false, false},
	"StorageClass":          {"storage.k8s.io/v1", "storageclasses", false, false},
	"IngressClass":          {"networking.k8s.io/v1", "ingressclasses", false, false},
}

const releaseMarkerKey = "ops.kubeatlas.io/operation"
const releaseMaxItems = 512
const releaseExpandedLimit = 16 << 20

var (
	errReleaseInput    = errors.New("发布清单的格式或资源标识无效")
	errReleaseTarget   = errors.New("目标集群或命名空间无效或重复")
	errReleaseChoice   = errors.New("命名空间选择无效、重复或与资源不对应")
	errReleaseConflict = errors.New("请为此资源选择清单或目标集群的命名空间")
	errReleaseCount    = errors.New("单个批次须包含 1～512 个目标资源项")
	errReleaseBackend  = errors.New("请为 Ingress 的默认后端和每条路径补齐目标命名空间内的 Service")
)

type releasePosition struct {
	cluster int64
	ordinal int
}

func planRelease(req releaseRequest) ([]releaseItem, error) {
	if len(req.Rollbacks) > releaseMaxItems {
		return nil, errReleaseCount
	}
	targets := make(map[int64]string)
	var clusterOrder []int64
	for _, t := range req.Targets {
		ns := t.Namespace
		if ns == "" {
			ns = "default"
		}
		if _, exists := targets[t.ClusterID]; exists || t.ClusterID <= 0 || len(validation.IsDNS1123Label(ns)) != 0 {
			return nil, errReleaseTarget
		}
		targets[t.ClusterID] = ns
		clusterOrder = append(clusterOrder, t.ClusterID)
	}
	choices := make(map[releasePosition]string)
	for _, c := range req.Choices {
		key := releasePosition{c.ClusterID, c.Ordinal}
		if _, exists := choices[key]; exists || c.Ordinal < 0 || targets[c.ClusterID] == "" || len(validation.IsDNS1123Label(c.Namespace)) != 0 {
			return nil, errReleaseChoice
		}
		choices[key] = c.Namespace
	}
	byCluster := make(map[int64][]releaseItem)
	count, ordinal := len(req.Rollbacks), 0
	expandedBytes := 0
	account := func(payload any) error {
		data, err := json.Marshal(payload)
		if err != nil {
			return errReleaseInput
		}
		expandedBytes += len(data)
		clear(data)
		if expandedBytes > releaseExpandedLimit {
			return errors.New("按集群展开后的清单总大小超过 16 MiB")
		}
		return nil
	}
	for _, doc := range req.Documents {
		clusters := clusterOrder
		if len(targets) == 0 {
			return nil, errReleaseTarget
		}
		if doc.ClusterIDs != nil {
			clusters = doc.ClusterIDs
			if len(clusters) == 0 {
				return nil, errReleaseTarget
			}
			seen := make(map[int64]bool, len(clusters))
			for _, id := range clusters {
				if targets[id] == "" || seen[id] {
					return nil, errReleaseTarget
				}
				seen[id] = true
			}
		}
		reader := kubeyaml.NewYAMLReader(bufio.NewReader(strings.NewReader(doc.YAML)))
		for {
			raw, err := reader.Read()
			if err == io.EOF {
				break
			}
			if err != nil {
				return nil, errReleaseInput
			}
			encoded, err := yaml.YAMLToJSONStrict(raw)
			if err != nil {
				return nil, errReleaseInput
			}
			var manifest map[string]any
			if err := kubejson.UnmarshalCaseSensitivePreserveInts(encoded, &manifest); err != nil {
				return nil, errReleaseInput
			}
			if manifest == nil { // 空行、分隔符及纯注释段不占资源序号。
				continue
			}
			base, err := releaseDocumentItem(manifest, doc.Form, ordinal)
			if err != nil {
				return nil, err
			}
			if doc.CreateOnly {
				base.Mode = "create"
			}
			count += len(clusters)
			if count > releaseMaxItems {
				return nil, errReleaseCount
			}
			for _, id := range clusters {
				key := releasePosition{id, ordinal}
				item, err := scopeReleaseItem(base, req.RequestID, id, targets[id], choices[key])
				if err != nil {
					return nil, err
				}
				if doc.Form && item.Mode == "create" {
					obj := &unstructured.Unstructured{Object: item.Manifest}
					if err := releaseFormCreate(obj); err != nil {
						return nil, err
					}
				}
				if err := account(item.Manifest); err != nil {
					return nil, err
				}
				delete(choices, key)
				byCluster[id] = append(byCluster[id], item)
			}
			ordinal++
		}
	}
	for i := range req.Rollbacks {
		rb := &req.Rollbacks[i]
		ns, found := targets[rb.ClusterID]
		if !validReleaseRollback(rb) || (len(req.Targets) != 0 && !found) {
			return nil, errors.New("回滚的集群、Deployment 标识或修订无效")
		}
		if err := account(rb); err != nil {
			return nil, err
		}
		if !found {
			ns = rb.Namespace
			targets[rb.ClusterID] = ns
			clusterOrder = append(clusterOrder, rb.ClusterID)
		}
		byCluster[rb.ClusterID] = append(byCluster[rb.ClusterID], releaseItem{
			ClusterID: rb.ClusterID, Ordinal: ordinal + i, Namespace: rb.Namespace, DefaultNamespace: ns,
			ExplicitNamespace: rb.Namespace, APIVersion: "apps/v1", Kind: "Deployment", Name: rb.Name,
			Mode: "rollback", Rollback: rb,
		})
	}
	if len(choices) != 0 {
		return nil, errReleaseChoice
	}
	if count == 0 || count > releaseMaxItems {
		return nil, errReleaseCount
	}
	items := make([]releaseItem, 0, count)
	for _, id := range clusterOrder {
		ordered, err := orderReleaseItems(byCluster[id])
		if err != nil {
			return nil, err
		}
		items = append(items, ordered...)
	}
	return items, nil
}

func validReleaseRollback(rb *releaseRollback) bool {
	if rb == nil || rb.ClusterID <= 0 || len(validation.IsDNS1123Label(rb.Namespace)) != 0 ||
		len(validation.IsDNS1123Subdomain(rb.Name)) != 0 || !validReleaseToken(rb.UID) ||
		!validReleaseToken(rb.ResourceVersion) {
		return false
	}
	revision, err := strconv.ParseInt(rb.Revision, 10, 64)
	return err == nil && revision > 0 && strconv.FormatInt(revision, 10) == rb.Revision
}

// UID 和资源版本是上游的不透明标识，同时也是会进入回执的少数字段。
func validReleaseToken(s string) bool {
	if s == "" || len(s) > 256 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-._:", r)) {
			return false
		}
	}
	return true
}

func releaseDocumentItem(obj map[string]any, form bool, ordinal int) (releaseItem, error) {
	kind, _ := obj["kind"].(string)
	res, ok := releaseResources[kind]
	if !ok || obj["apiVersion"] != res.version || form && !res.form {
		return releaseItem{}, errors.New("发布入口不支持该资源类型或 API 版本")
	}
	if err := releaseCheckFields(obj); err != nil {
		return releaseItem{}, err
	}
	meta, ok := obj["metadata"].(map[string]any)
	if !ok {
		return releaseItem{}, errReleaseInput
	}
	for _, key := range []string{"name", "generateName", "namespace"} {
		if v, present := meta[key]; present {
			if _, ok := v.(string); !ok {
				return releaseItem{}, errReleaseInput
			}
		}
	}
	name, _ := meta["name"].(string)
	prefix, _ := meta["generateName"].(string)
	ns, _ := meta["namespace"].(string)
	if ns != "" && len(validation.IsDNS1123Label(ns)) != 0 {
		return releaseItem{}, errReleaseTarget
	}
	mode := "apply"
	if form {
		mode = "form"
	}
	if name == "" {
		if prefix == "" || len(validation.IsDNS1123Subdomain(strings.TrimSuffix(prefix, "-")+"a")) != 0 {
			return releaseItem{}, errReleaseInput
		}
		mode = "create"
	} else if !validReleaseName(kind, name) {
		return releaseItem{}, errReleaseInput
	}
	delete(obj, "status")
	for _, field := range []string{"uid", "resourceVersion", "managedFields", "generation", "creationTimestamp", "deletionTimestamp", "deletionGracePeriodSeconds", "selfLink"} {
		delete(meta, field)
	}
	if kind == "Secret" {
		if err := normalizeReleaseSecret(obj); err != nil {
			return releaseItem{}, err
		}
	}
	return releaseItem{Ordinal: ordinal, Kind: kind, APIVersion: res.version, ExplicitNamespace: ns, Name: name, Mode: mode, Manifest: obj}, nil
}

func scopeReleaseItem(item releaseItem, requestID string, cluster int64, ns, choice string) (releaseItem, error) {
	item.ClusterID, item.DefaultNamespace = cluster, ns
	item.Manifest = (&unstructured.Unstructured{Object: item.Manifest}).DeepCopy().Object
	meta := releaseMap(item.Manifest, "metadata")
	if releaseResources[item.Kind].namespaced {
		item.Namespace = ns
		if item.ExplicitNamespace != "" && item.ExplicitNamespace != ns {
			switch choice {
			case "":
				item.Conflict, item.Issue = true, errReleaseConflict.Error()
			case ns, item.ExplicitNamespace:
				item.Namespace = choice
				choice = ""
			}
		}
		meta["namespace"] = item.Namespace
	} else {
		item.ExplicitNamespace = ""
		delete(meta, "namespace")
	}
	if choice != "" {
		return releaseItem{}, errReleaseChoice
	}
	if item.Mode == "create" && item.Name == "" {
		if requestID == "" {
			return releaseItem{}, errors.New("生成资源名称需要提交标识")
		}
		prefix := meta["generateName"].(string)
		// 同一次预览、提交和恢复使用同名；批次、目标、原始序号均参与派生。
		digest := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%d\x00%d\x00%s\x00%s\x00%s", requestID, cluster, item.Ordinal, item.Namespace, item.Kind, prefix)))
		limit := 63
		if item.Kind == "CronJob" {
			limit = 52
		}
		suffix := hex.EncodeToString(digest[:6])
		item.Name = prefix[:min(len(prefix), limit-len(suffix))] + suffix
		if !validReleaseName(item.Kind, item.Name) {
			return releaseItem{}, errReleaseInput
		}
		meta["name"] = item.Name
	}
	delete(meta, "generateName")
	return item, nil
}

func validReleaseName(kind, name string) bool {
	if kind == "Service" {
		return len(validation.IsDNS1123Label(name)) == 0
	}
	return len(validation.IsDNS1123Subdomain(name)) == 0 && (kind != "CronJob" || len(name) <= 52)
}

func releaseCheckFields(v any) error {
	switch x := v.(type) {
	case map[string]any:
		if meta, ok := x["metadata"].(map[string]any); ok {
			if raw, present := meta["annotations"]; present {
				ann, ok := raw.(map[string]any)
				if !ok {
					return errReleaseInput
				}
				for k, v := range ann {
					if k == releaseMarkerKey || k == "kubectl.kubernetes.io/last-applied-configuration" {
						return errors.New("请移除清单中的操作标记或保存完整配置的注解")
					}
					if _, ok := v.(string); !ok {
						return errReleaseInput
					}
				}
			}
		}
		for k, child := range x {
			if strings.HasPrefix(k, "$") {
				return errors.New("发布清单不能包含补丁控制指令")
			}
			if err := releaseCheckFields(child); err != nil {
				return err
			}
		}
	case []any:
		for _, child := range x {
			if err := releaseCheckFields(child); err != nil {
				return err
			}
		}
	}
	return nil
}

func normalizeReleaseSecret(obj map[string]any) error {
	invalid := errors.New("Secret 的键、Base64 数据或明文数据格式无效")
	data := make(map[string]any)
	for _, section := range []string{"data", "stringData"} {
		raw, present := obj[section]
		if !present {
			continue
		}
		fields, ok := raw.(map[string]any)
		if !ok {
			return invalid
		}
		for k, v := range fields {
			s, ok := v.(string)
			if !ok || len(validation.IsConfigMapKey(k)) != 0 {
				return invalid
			}
			if section == "stringData" {
				data[k] = base64.StdEncoding.EncodeToString([]byte(s))
			} else {
				b, err := base64.StdEncoding.DecodeString(s)
				if err != nil {
					return invalid
				}
				data[k] = base64.StdEncoding.EncodeToString(b)
				clear(b)
			}
		}
	}
	if obj["data"] != nil || obj["stringData"] != nil {
		obj["data"] = data
	}
	delete(obj, "stringData")
	return nil
}
