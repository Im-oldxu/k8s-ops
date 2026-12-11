package main

import (
	"slices"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// 只保留诊断需要的状态。容器配置、环境变量和 Kubernetes 的自由文本消息不进入缓存。
type diagnosticProjection struct {
	controller diagnosticOwner
	status     diagnosticStatus
	containers []diagnosticContainer
}

type diagnosticOwner struct{ kind, name, uid string }

type diagnosticStatus struct {
	Phase        string `json:"phase"`
	Reason       string `json:"reason,omitempty"`
	Ready        *bool  `json:"ready,omitempty"`
	Desired      *int64 `json:"desired,omitempty"`
	ReadyCount   *int64 `json:"readyCount,omitempty"`
	Available    *int64 `json:"available,omitempty"`
	Active       *int64 `json:"active,omitempty"`
	Succeeded    *int64 `json:"succeeded,omitempty"`
	Failed       *int64 `json:"failed,omitempty"`
	Schedule     string `json:"schedule,omitempty"`
	LastSchedule string `json:"lastSchedule,omitempty"`
}

type diagnosticContainer struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	State    string `json:"state"`
	Reason   string `json:"reason,omitempty"`
	ExitCode *int64 `json:"exitCode,omitempty"`
	Ready    *bool  `json:"ready,omitempty"`
	Restarts *int64 `json:"restarts"`
}

func diagnosticController(u *unstructured.Unstructured) diagnosticOwner {
	var owner diagnosticOwner
	for _, ref := range u.GetOwnerReferences() {
		if ref.Controller == nil || !*ref.Controller {
			continue
		}
		version, err := schema.ParseGroupVersion(ref.APIVersion)
		group := "apps"
		switch ref.Kind {
		case "Job", "CronJob":
			group = "batch"
		case "Deployment", "ReplicaSet", "DaemonSet", "StatefulSet":
		default:
			return diagnosticOwner{}
		}
		if owner.uid != "" || ref.Name == "" || ref.UID == "" || err != nil || version.Group != group || version.Version == "" {
			return diagnosticOwner{}
		}
		owner = diagnosticOwner{ref.Kind, ref.Name, string(ref.UID)}
	}
	return owner
}

func diagnosticNumber(m map[string]any, key string) *int64 {
	if n, ok := m[key].(int64); ok && n >= 0 {
		return &n
	}
	return nil
}

// Kubernetes 的部分计数字段在值为零时省略。只有已有状态快照时才采用该默认值。
func diagnosticCount(m map[string]any, key string) *int64 {
	if _, exists := m[key]; m != nil && !exists {
		return new(int64(0))
	}
	return diagnosticNumber(m, key)
}

func diagnosticReason(m map[string]any) string {
	reason, _ := m["reason"].(string)
	if eventReason.MatchString(reason) {
		return reason
	}
	return ""
}

func diagnosticCondition(status map[string]any, typ string) (*bool, string) {
	conditions, _ := status["conditions"].([]any)
	for _, raw := range conditions {
		c, _ := raw.(map[string]any)
		if c["type"] == typ {
			switch c["status"] {
			case "True":
				return new(true), diagnosticReason(c)
			case "False":
				return new(false), diagnosticReason(c)
			case "Unknown":
				return nil, diagnosticReason(c)
			}
		}
	}
	return nil, ""
}

func projectDiagnosticContainers(spec, status map[string]any) []diagnosticContainer {
	var items []diagnosticContainer
	for _, group := range []struct{ typ, specKey, statusKey string }{
		{"app", "containers", "containerStatuses"},
		{"init", "initContainers", "initContainerStatuses"},
		{"ephemeral", "ephemeralContainers", "ephemeralContainerStatuses"},
	} {
		index := make(map[string]int)
		for _, source := range []struct {
			data map[string]any
			key  string
		}{{spec, group.specKey}, {status, group.statusKey}} {
			entries, _ := source.data[source.key].([]any)
			for _, raw := range entries {
				c, _ := raw.(map[string]any)
				name, _ := c["name"].(string)
				if name == "" {
					continue
				}
				i, exists := index[name]
				if !exists {
					i = len(items)
					index[name] = i
					items = append(items, diagnosticContainer{Name: name, Type: group.typ, State: "Unknown"})
				}
				if source.key == group.specKey {
					continue
				}
				item := &items[i]
				item.Restarts = diagnosticNumber(c, "restartCount")
				if ready, ok := c["ready"].(bool); ok {
					item.Ready = &ready
				}
				state, _ := c["state"].(map[string]any)
				for _, key := range []string{"waiting", "running", "terminated"} {
					if detail, ok := state[key].(map[string]any); ok {
						item.State, item.Reason = key, diagnosticReason(detail)
						if key == "terminated" {
							if code, ok := detail["exitCode"].(int64); ok {
								item.ExitCode = &code
							}
						}
						break
					}
				}
			}
		}
	}
	return items
}

func (s *diagnosticStatus) projectReplicas(kind string, spec, status map[string]any, generation int64) {
	s.Desired, s.ReadyCount = diagnosticNumber(spec, "replicas"), diagnosticNumber(status, "readyReplicas")
	s.Available = diagnosticNumber(status, "availableReplicas")
	if kind == "DaemonSet" {
		s.Desired = diagnosticNumber(status, "desiredNumberScheduled")
		s.ReadyCount, s.Available = diagnosticNumber(status, "numberReady"), diagnosticNumber(status, "numberAvailable")
	}
	observed := diagnosticNumber(status, "observedGeneration")
	if generation > 0 && (observed == nil || *observed != generation) {
		s.Phase = "Reconciling"
		return
	}
	if observed != nil && *observed > 0 {
		switch kind {
		case "Deployment":
			s.ReadyCount, s.Available = diagnosticCount(status, "readyReplicas"), diagnosticCount(status, "availableReplicas")
		case "StatefulSet":
			s.ReadyCount = diagnosticCount(status, "readyReplicas")
		case "DaemonSet":
			s.Available = diagnosticCount(status, "numberAvailable")
		}
	}
	if kind == "Deployment" && spec["paused"] == true {
		s.Phase = "Paused"
		return
	}
	if progressing, reason := diagnosticCondition(status, "Progressing"); progressing != nil && !*progressing {
		s.Phase, s.Reason = "Degraded", reason
		return
	}
	if failed, reason := diagnosticCondition(status, "ReplicaFailure"); failed != nil && *failed {
		s.Phase, s.Reason = "Degraded", reason
		return
	}
	if s.Desired == nil || s.ReadyCount == nil {
		return
	}
	switch {
	case *s.Desired == 0 && *s.ReadyCount == 0:
		s.Phase = "ScaledDown"
	case *s.Desired == 0 || *s.ReadyCount < *s.Desired || (s.Available != nil && *s.Available < *s.Desired):
		s.Phase = "Progressing"
	default:
		s.Phase = "Ready"
	}
}

func projectDiagnostics(resource inspectionResource, u *unstructured.Unstructured) diagnosticProjection {
	var p diagnosticProjection
	spec, _ := u.Object["spec"].(map[string]any)
	status, _ := u.Object["status"].(map[string]any)
	s := &p.status
	s.Phase = "Unknown"
	switch resource.kind {
	case "Event":
		return diagnosticProjection{}
	case "ReplicaSet":
		return diagnosticProjection{controller: diagnosticController(u)}
	case "Node":
		s.Ready, s.Reason = diagnosticCondition(status, "Ready")
		if s.Ready != nil {
			s.Phase = "NotReady"
			if *s.Ready {
				s.Phase = "Ready"
			}
		}
	case "Pod":
		p.controller = diagnosticController(u)
		p.containers = projectDiagnosticContainers(spec, status)
		s.Ready, _ = diagnosticCondition(status, "Ready")
		s.Reason = diagnosticReason(status)
		if phase, _ := status["phase"].(string); slices.Contains([]string{"Pending", "Running", "Succeeded", "Failed"}, phase) {
			s.Phase = phase
		}
	case "Deployment", "StatefulSet", "DaemonSet":
		s.projectReplicas(resource.kind, spec, status, u.GetGeneration())
	case "Job":
		p.controller = diagnosticController(u)
		s.Desired = diagnosticNumber(spec, "completions")
		s.Active, s.Succeeded, s.Failed = diagnosticCount(status, "active"), diagnosticCount(status, "succeeded"), diagnosticCount(status, "failed")
		for _, condition := range []string{"Failed", "Complete", "FailureTarget", "SuccessCriteriaMet", "Suspended"} {
			if value, reason := diagnosticCondition(status, condition); value != nil && *value {
				s.Phase, s.Reason = condition, reason
				break
			}
		}
		if s.Phase == "Unknown" {
			switch {
			case spec["suspend"] == true:
				s.Phase = "Suspended"
			case s.Active != nil && *s.Active > 0:
				s.Phase = "Running"
			case status != nil:
				s.Phase = "Pending"
			}
		}
	case "CronJob":
		s.Schedule, _ = spec["schedule"].(string)
		if at, _ := status["lastScheduleTime"].(string); at != "" {
			if _, err := time.Parse(time.RFC3339Nano, at); err == nil {
				s.LastSchedule = at
			}
		}
		if status != nil {
			active, _ := status["active"].([]any)
			s.Active = new(int64(len(active)))
		}
		switch {
		case spec["suspend"] == true:
			s.Phase = "Suspended"
		case s.Active != nil && *s.Active > 0:
			s.Phase = "Running"
		case s.Schedule != "":
			s.Phase = "Scheduled"
		}
	}
	if u.GetDeletionTimestamp() != nil {
		s.Phase = "Terminating"
	}
	return p
}
