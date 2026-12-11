package main

import (
	"fmt"
	"math"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

type healthVerdict uint8

const (
	healthUnknown healthVerdict = iota
	healthOK
	healthFailing
)

// 各类型只保留本规则所需的投影。零值表示没有足够证据。
type healthProjection struct {
	verdict              healthVerdict
	summary              string
	restarts             map[string]int64
	eventValid           bool
	stateRun, restartRun uint64
	lastHealthy          time.Time
}

// 同一可信 watch 流内保留两次轮询间发生的状态切换。缺测只切断计时，
// 只有真实的健康状态留下恢复时刻。计数器的连续性与镜像状态独立。
func (p *healthProjection) follow(previous healthProjection, at time.Time) {
	p.stateRun, p.restartRun, p.lastHealthy = previous.stateRun, previous.restartRun, previous.lastHealthy
	if p.verdict != previous.verdict {
		p.stateRun++
		if p.verdict == healthOK {
			p.lastHealthy = at
		}
	}
	if !continuousRestartCounts(previous.restarts, p.restarts) {
		p.restartRun++
	}
}

func continuousRestartCounts(previous, current map[string]int64) bool {
	if len(previous) != len(current) {
		return false
	}
	for name, count := range current {
		if old, ok := previous[name]; !ok || count < old {
			return false
		}
	}
	return true
}

func projectHealth(resource inspectionResource, u *unstructured.Unstructured) healthProjection {
	if u == nil || u.GetDeletionTimestamp() != nil {
		return healthProjection{}
	}
	switch resource.kind {
	case "Node":
		switch healthCondition(u, "Ready") {
		case "True":
			return healthProjection{verdict: healthOK}
		case "False":
			return healthProjection{verdict: healthFailing, summary: "节点持续未就绪"}
		case "Unknown":
			return healthProjection{verdict: healthFailing, summary: "节点持续未就绪（Ready=Unknown）"}
		}
	case "Pod":
		return projectPodHealth(u)
	case "Deployment", "StatefulSet", "DaemonSet":
		return projectReplicaHealth(resource.kind, u)
	case "Job":
		failed := healthCondition(u, "Failed")
		complete := healthCondition(u, "Complete")
		switch {
		case failed == "True" && complete != "True":
			return healthProjection{verdict: healthFailing, summary: "Job 执行失败"}
		case complete == "True" && failed != "True":
			return healthProjection{verdict: healthOK}
		}
	case "Event":
		ref, _, _ := unstructured.NestedFieldNoCopy(u.Object, "involvedObject")
		target, _ := ref.(map[string]any)
		ns, _ := target["namespace"].(string)
		for _, r := range inspectionResources {
			if target["kind"] == r.kind && target["apiVersion"] == r.gvr.GroupVersion().String() {
				valid := ns != "" && ns == u.GetNamespace()
				if r.kind == "Node" {
					valid = ns == ""
				}
				return healthProjection{eventValid: valid}
			}
		}
	}
	return healthProjection{}
}

func healthCondition(u *unstructured.Unstructured, name string) string {
	raw, _, _ := unstructured.NestedFieldNoCopy(u.Object, "status", "conditions")
	entries, _ := raw.([]any)
	var status string
	found := false
	for _, entry := range entries {
		condition, _ := entry.(map[string]any)
		if condition["type"] != name {
			continue
		}
		if found {
			return ""
		}
		found = true
		status, _ = condition["status"].(string)
	}
	return status
}

func projectReplicaHealth(kind string, u *unstructured.Unstructured) healthProjection {
	// 以控制器已观察到的目标代次为准，避免用旧可用量判断新扩缩容目标。
	observed, _, _ := unstructured.NestedInt64(u.Object, "status", "observedGeneration")
	if observed <= 0 || observed != u.GetGeneration() {
		return healthProjection{}
	}
	desiredField, desiredSection, availableField := "replicas", "spec", "availableReplicas"
	if kind == "DaemonSet" {
		desiredField, desiredSection, availableField = "desiredNumberScheduled", "status", "numberAvailable"
	}
	desired, found, err := unstructured.NestedInt64(u.Object, desiredSection, desiredField)
	if err != nil || !found || desired < 0 {
		return healthProjection{}
	}
	available, found, err := unstructured.NestedInt64(u.Object, "status", availableField)
	if err != nil || available < 0 {
		return healthProjection{}
	}
	// apps/v1 的 Deployment 和 DaemonSet 把零可用量省略。已观察代次且
	// 有正目标时可以确认不足。明确缩至零时已经没有可用副本要求。
	if !found && kind == "StatefulSet" {
		return healthProjection{}
	}
	if available < desired {
		return healthProjection{verdict: healthFailing, summary: fmt.Sprintf("工作负载可用副本不足（%d/%d）", available, desired)}
	}
	return healthProjection{verdict: healthOK}
}

var healthContainerFields = [...]struct{ spec, status string }{
	{"containers", "containerStatuses"},
	{"initContainers", "initContainerStatuses"},
	{"ephemeralContainers", "ephemeralContainerStatuses"},
}

func projectPodHealth(u *unstructured.Unstructured) healthProjection {
	// kubelet 不一定已报告每个容器。任一明确拉取失败足以触发候选；
	// 确认恢复则需所有声明容器都报告了能解释的当前状态。
	expected := make(map[string]bool)
	counts := make(map[string]int64)
	var imageFailure string
	complete, knownStates, knownCounts := true, true, true
	for _, fields := range healthContainerFields {
		raw, found, err := unstructured.NestedFieldNoCopy(u.Object, "spec", fields.spec)
		specs, ok := raw.([]any)
		if err != nil || found && !ok || fields.spec == "containers" && len(specs) == 0 {
			complete = false
		}
		for _, entry := range specs {
			spec, _ := entry.(map[string]any)
			name, _ := spec["name"].(string)
			key := fields.spec + "/" + name
			if _, duplicate := expected[key]; name == "" || duplicate {
				complete = false
			}
			expected[key] = false
		}
		raw, found, err = unstructured.NestedFieldNoCopy(u.Object, "status", fields.status)
		statuses, ok := raw.([]any)
		if err != nil || found && !ok {
			complete = false
		}
		for _, entry := range statuses {
			status, _ := entry.(map[string]any)
			name, _ := status["name"].(string)
			key := fields.spec + "/" + name
			seen, declared := expected[key]
			if !declared || seen || name == "" {
				complete = false
				continue
			}
			expected[key] = true
			count, ok := status["restartCount"].(int64)
			if !ok || count < 0 || count > math.MaxInt32 {
				knownCounts = false
			} else {
				counts[key] = count
			}
			state, _ := status["state"].(map[string]any)
			reason, known := imagePullReason(state)
			if !known {
				knownStates = false
			}
			if reason != "" && imageFailure == "" {
				imageFailure = fmt.Sprintf("容器 %s 镜像拉取失败（%s）", name, reason)
			}
		}
	}
	for _, seen := range expected {
		if !seen {
			complete = false
		}
	}
	var result healthProjection
	if imageFailure != "" {
		result.verdict, result.summary = healthFailing, imageFailure
	} else if complete && knownStates {
		result.verdict = healthOK
	}
	if complete && knownCounts {
		result.restarts = counts
	}
	return result
}

func imagePullReason(state map[string]any) (string, bool) {
	if len(state) != 1 {
		return "", false
	}
	if waiting, ok := state["waiting"].(map[string]any); ok {
		reason, _ := waiting["reason"].(string)
		switch reason {
		case "ErrImagePull", "ImagePullBackOff", "ErrImageNeverPull":
			return reason, true
		case "CrashLoopBackOff", "CreateContainerConfigError", "CreateContainerError", "RunContainerError":
			return "", true
		default:
			// ContainerCreating、PodInitializing 及未知原因无法证明镜像已取得。
			return "", false
		}
	}
	_, running := state["running"].(map[string]any)
	ended, terminated := state["terminated"].(map[string]any)
	if terminated {
		_, hasCode := ended["exitCode"].(int64)
		return "", hasCode && ended["reason"] != "ContainerStatusUnknown" && ended["reason"] != "Unknown"
	}
	return "", running
}
