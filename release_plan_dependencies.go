package main

import (
	"errors"
	"slices"

	"k8s.io/apimachinery/pkg/util/validation"
)

type releaseReference struct{ kind, namespace, name string }

func releaseMap(value any, fields ...string) map[string]any {
	obj, _ := value.(map[string]any)
	for _, field := range fields {
		obj, _ = obj[field].(map[string]any)
	}
	return obj
}

func releaseIngressServices(obj map[string]any) ([]string, error) {
	spec := releaseMap(obj, "spec")
	var services []string
	seen := make(map[string]bool)
	add := func(backend any) bool {
		b := releaseMap(backend)
		service := releaseMap(b, "service")
		name, _ := service["name"].(string)
		if b["resource"] != nil || service["namespace"] != nil || len(validation.IsDNS1123Label(name)) != 0 {
			return false
		}
		if !seen[name] {
			services = append(services, name)
			seen[name] = true
		}
		return true
	}
	if b, present := spec["defaultBackend"]; present && !add(b) {
		return nil, errReleaseBackend
	}
	if raw, present := spec["rules"]; present {
		rules, ok := raw.([]any)
		if !ok {
			return nil, errReleaseBackend
		}
		for _, rule := range rules {
			paths, _ := releaseMap(rule, "http")["paths"].([]any)
			if len(paths) == 0 {
				return nil, errReleaseBackend
			}
			for _, path := range paths {
				if !add(releaseMap(path)["backend"]) {
					return nil, errReleaseBackend
				}
			}
		}
	}
	if len(services) == 0 {
		return nil, errReleaseBackend
	}
	return services, nil
}

func releaseReferences(item releaseItem) ([]releaseReference, error) {
	var refs []releaseReference
	if item.Kind == "Ingress" {
		names, err := releaseIngressServices(item.Manifest)
		for _, name := range names {
			refs = append(refs, releaseReference{"Service", item.Namespace, name})
		}
		return refs, err
	}
	spec := releaseMap(item.Manifest, "spec")
	switch item.Kind {
	case "StatefulSet":
		if name, _ := spec["serviceName"].(string); name != "" {
			refs = append(refs, releaseReference{"Service", item.Namespace, name})
		}
	case "CronJob":
		spec = releaseMap(spec, "jobTemplate", "spec")
	case "Deployment", "DaemonSet", "Job":
	default:
		return nil, nil
	}
	volumes, _ := releaseMap(spec, "template", "spec")["volumes"].([]any)
	for _, volume := range volumes {
		if name, _ := releaseMap(volume, "persistentVolumeClaim")["claimName"].(string); name != "" {
			refs = append(refs, releaseReference{"PersistentVolumeClaim", item.Namespace, name})
		}
	}
	return refs, nil
}

// 输入是一个集群。依赖保存源文档序号；输出顺序把当前项所需的前置项提前。
func orderReleaseItems(items []releaseItem) ([]releaseItem, error) {
	objects := make(map[releaseReference]int)
	indices := make(map[int]int)
	for i, item := range items {
		indices[item.Ordinal] = i
		if item.Conflict {
			continue
		}
		key := releaseReference{item.Kind, item.Namespace, item.Name}
		if _, exists := objects[key]; exists {
			return nil, errors.New("同一目标集群及作用域内重复指定了同一资源")
		}
		objects[key] = item.Ordinal
	}
	for i, item := range items {
		if item.Conflict || item.Mode == "rollback" {
			continue
		}
		refs, err := releaseReferences(item)
		if err != nil {
			items[i].Issue = err.Error()
			continue
		}
		var deps []int
		for _, ref := range refs {
			if ord, ok := objects[ref]; ok {
				deps = append(deps, ord)
			}
		}
		slices.Sort(deps)
		items[i].Depends = slices.Compact(deps)
	}
	// 前置项只有 Service 和 PVC，两类自身均无前置项。
	ordered := make([]releaseItem, 0, len(items))
	seen := make(map[int]bool)
	add := func(item releaseItem) {
		if !seen[item.Ordinal] {
			ordered = append(ordered, item)
			seen[item.Ordinal] = true
		}
	}
	for _, item := range items {
		for _, ord := range item.Depends {
			add(items[indices[ord]])
		}
		add(item)
	}
	return ordered, nil
}
