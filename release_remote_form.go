package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"slices"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// 只有已确认新建时才补控制器需要的字段。更新交给 apiserver 按内置资源的
// strategic merge key 合并容器、环境变量、卷和 Service 端口。
func releaseFormCreate(obj *unstructured.Unstructured) error {
	kind := obj.GetKind()
	if kind == "Ingress" || kind == "Service" {
		return nil
	}
	spec := releaseMap(obj.Object, "spec")
	if kind == "CronJob" {
		if schedule, _ := spec["schedule"].(string); schedule == "" {
			return errors.New("创建 CronJob 需要填写调度表达式")
		}
		spec = releaseMap(spec, "jobTemplate", "spec")
	}
	template := releaseMap(spec, "template")
	podSpec := releaseMap(template, "spec")
	if containers, _ := podSpec["containers"].([]any); len(containers) == 0 {
		return errors.New("创建工作负载需要 Pod 模板和容器")
	}
	labels := releaseMap(template, "metadata", "labels")
	if labels == nil {
		labels = make(map[string]any)
		meta := releaseMap(template, "metadata")
		if meta == nil {
			meta = make(map[string]any)
			template["metadata"] = meta
		}
		meta["labels"] = labels
	}
	if kind != "Job" && kind != "CronJob" && spec["selector"] != nil {
		// 已填写选择器时沿用其键值，显式冲突由集群校验。
		for k, v := range releaseMap(spec, "selector", "matchLabels") {
			if _, ok := labels[k]; !ok {
				labels[k] = v
			}
		}
		return nil
	}
	if _, exists := labels["app"]; !exists {
		label := obj.GetName()
		if len(label) > 63 {
			sum := sha256.Sum256([]byte(label))
			label = label[:50] + "-" + hex.EncodeToString(sum[:6])
		}
		labels["app"] = label
	}
	if kind == "Job" || kind == "CronJob" {
		if _, exists := podSpec["restartPolicy"]; !exists {
			podSpec["restartPolicy"] = "Never"
		}
	} else {
		spec["selector"] = map[string]any{"matchLabels": map[string]any{"app": labels["app"]}}
	}
	return nil
}

// Ingress 的 rules 和 paths 在 Kubernetes 中是原子列表。表单按 host 和
// (path, pathType) 编辑，先从此次 GET 补全同列表的其他项，并以该 RV 提交。
func mergeReleaseIngressRules(patch, current map[string]any) error {
	spec := releaseMap(patch, "spec")
	if service := releaseMap(spec, "defaultBackend", "service"); service != nil {
		// ServiceBackendPort 是 name/number 二选一。切换类型时清除旧分支。
		port := releaseMap(service, "port")
		old := releaseMap(current, "spec", "defaultBackend", "service", "port")
		if port["name"] != nil && port["number"] == nil && old["number"] != nil {
			port["number"] = nil
		} else if port["number"] != nil && port["name"] == nil && old["name"] != nil {
			port["name"] = nil
		}
		if releaseMap(current, "spec", "defaultBackend")["resource"] != nil {
			releaseMap(spec, "defaultBackend")["resource"] = nil
		}
	}
	raw, edited := spec["rules"]
	if !edited {
		return nil
	}
	rules, ok := raw.([]any)
	if !ok {
		return errReleaseBackend
	}
	old, _ := releaseMap(current, "spec")["rules"].([]any)
	rules, err := mergeReleaseIngressList(old, rules, true)
	if err != nil {
		return err
	}
	spec["rules"] = rules
	return nil
}

// ServicePort 的 strategic merge key 只有 port。同一个端口号可以同时出现在
// TCP 和 UDP 上；此时用显式协议或端口名定位，按已读 RV 保留列表中的其他项。
func mergeReleaseServicePorts(patch, current map[string]any) error {
	spec := releaseMap(patch, "spec")
	edits, _ := spec["ports"].([]any)
	if len(edits) == 0 {
		return nil
	}
	old, _ := releaseMap(current, "spec")["ports"].([]any)
	indices := map[int64][]int{}
	for i, v := range old {
		port, _ := releaseMap(v)["port"].(int64)
		indices[port] = append(indices[port], i)
	}
	seen := map[int64]bool{}
	ambiguous := false
	for _, v := range edits {
		n, ok := releaseMap(v)["port"].(int64)
		if !ok || n <= 0 || n > 65535 {
			return errors.New("Service 表单需要有效的端口号")
		}
		ambiguous = ambiguous || len(indices[n]) > 1 || seen[n]
		seen[n] = true
	}
	if !ambiguous {
		return nil
	}
	result := slices.Clone(old)
	for _, v := range edits {
		edit := releaseMap(v)
		n := edit["port"].(int64)
		protocol, _ := edit["protocol"].(string)
		name, _ := edit["name"].(string)
		match := -1
		for _, i := range indices[n] {
			port := releaseMap(result[i])
			matches := protocol != "" && port["protocol"] == protocol || protocol == "" && (name == "" || port["name"] == name)
			if matches {
				if match != -1 {
					return errors.New("同一 Service 端口号有多个协议，请指定协议或端口名称")
				}
				match = i
			}
		}
		if match < 0 {
			indices[n] = append(indices[n], len(result))
			result = append(result, edit)
		} else {
			port := maps.Clone(releaseMap(result[match]))
			maps.Copy(port, edit)
			result[match] = port
		}
	}
	spec["ports"] = append([]any{map[string]any{"$patch": "replace"}}, result...)
	return nil
}

func mergeReleaseIngressList(old, edits []any, hosts bool) ([]any, error) {
	type key struct{ first, second string }
	identify := func(entry map[string]any) key {
		if hosts {
			host, _ := entry["host"].(string)
			return key{host, ""}
		}
		path, _ := entry["path"].(string)
		pathType, _ := entry["pathType"].(string)
		return key{path, pathType}
	}
	indices := make(map[key]int)
	result := slices.Clone(old)
	for i, v := range result {
		k := identify(releaseMap(v))
		if _, duplicate := indices[k]; duplicate {
			indices[k] = -1
		} else {
			indices[k] = i
		}
	}
	for _, v := range edits {
		entry := releaseMap(v)
		k := identify(entry)
		i, exists := indices[k]
		indices[k] = -1
		if exists && i < 0 {
			return nil, errors.New("Ingress 表单不能唯一定位重复的主机或路径")
		}
		if !exists {
			result = append(result, entry)
			continue
		}
		base := maps.Clone(releaseMap(result[i]))
		if base == nil || entry == nil {
			return nil, errReleaseBackend
		}
		if hosts {
			oldHTTP := releaseMap(base, "http")
			editedHTTP := releaseMap(entry, "http")
			paths, _ := oldHTTP["paths"].([]any)
			pathEdits, _ := editedHTTP["paths"].([]any)
			merged, err := mergeReleaseIngressList(paths, pathEdits, false)
			if err != nil {
				return nil, err
			}
			httpRule := make(map[string]any)
			maps.Copy(httpRule, oldHTTP)
			maps.Copy(httpRule, editedHTTP)
			httpRule["paths"] = merged
			entry = maps.Clone(entry)
			entry["http"] = httpRule
		}
		maps.Copy(base, entry)
		result[i] = base
	}
	return result, nil
}
