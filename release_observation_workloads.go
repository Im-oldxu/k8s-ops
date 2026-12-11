package main

import (
	"context"
	"fmt"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
)

func releaseDeploymentProgress(ctx context.Context, api dynamic.Interface, obj *unstructured.Unstructured, hash string) string {
	var target *unstructured.Unstructured
	err := visitReleaseChildren(ctx, api, obj, "ReplicaSet", func(rs *unstructured.Unstructured) {
		if releaseTemplateDigest(releasePodTemplate(rs)) != hash {
			return
		}
		// Deployment 控制器遇到多个相同模板时选择最早创建的 ReplicaSet。
		if target == nil || releaseCreatedBefore(rs, target) {
			target = rs
		}
	})
	if err != nil {
		return err.Error()
	}
	status, _ := obj.Object["status"].(map[string]any)
	paused, _, _ := unstructured.NestedBool(obj.Object, "spec", "paused")
	prefix := ""
	switch progressing, reason := diagnosticCondition(status, "Progressing"); {
	case paused:
		prefix = "发布已暂停，"
	case progressing != nil && !*progressing && reason == "ProgressDeadlineExceeded":
		prefix = "发布超过进度期限，"
	case healthCondition(obj, "ReplicaFailure") == "True":
		prefix = "副本创建或删除失败，"
	}
	if target == nil {
		return prefix + "等待本次模板对应的 ReplicaSet"
	}
	desired, ok, err := unstructured.NestedInt64(obj.Object, "spec", "replicas")
	if err != nil || desired < 0 {
		return releaseInvalidReply.Error()
	}
	if !ok {
		desired = 1
	}
	rsStatus, _ := target.Object["status"].(map[string]any)
	ready := diagnosticCount(rsStatus, "readyReplicas")
	observed := diagnosticNumber(rsStatus, "observedGeneration")
	if ready == nil || target.GetGeneration() > 0 && (observed == nil || *observed != target.GetGeneration()) {
		return prefix + "等待新版 ReplicaSet 报告就绪副本"
	}
	return prefix + fmt.Sprintf("新版副本就绪 %d/%d", *ready, desired)
}

func releaseCreatedBefore(a, b *unstructured.Unstructured) bool {
	at, bt := a.GetCreationTimestamp(), b.GetCreationTimestamp()
	if at.Equal(&bt) {
		return a.GetName() < b.GetName()
	}
	return at.Before(&bt)
}

func releaseSetProgress(obj *unstructured.Unstructured) string {
	spec, _ := obj.Object["spec"].(map[string]any)
	status, _ := obj.Object["status"].(map[string]any)
	strategy, _, _ := unstructured.NestedString(spec, "updateStrategy", "type")
	description := "滚动更新（RollingUpdate）"
	switch strategy {
	case "OnDelete":
		description = "按删除更新（OnDelete），旧 Pod 删除后使用新模板"
	case "Recreate":
		if obj.GetKind() != "StatefulSet" {
			return "更新策略待核实"
		}
		description = "重建更新（Recreate）"
	case "", "RollingUpdate":
	default:
		return "更新策略待核实"
	}

	if obj.GetKind() == "DaemonSet" {
		desired := diagnosticNumber(status, "desiredNumberScheduled")
		updated := diagnosticCount(status, "updatedNumberScheduled")
		ready := diagnosticNumber(status, "numberReady")
		if desired == nil || updated == nil || ready == nil {
			return description + "，等待节点状态"
		}
		return fmt.Sprintf("%s，已更新节点 %d/%d，整体就绪节点 %d/%d", description, *updated, *desired, *ready, *desired)
	}
	desired := diagnosticNumber(spec, "replicas")
	updated := diagnosticCount(status, "updatedReplicas")
	ready := diagnosticCount(status, "readyReplicas")
	if desired == nil || updated == nil || ready == nil {
		return description + "，等待副本状态"
	}
	if strategy == "" || strategy == "RollingUpdate" {
		partition, _, _ := unstructured.NestedInt64(spec, "updateStrategy", "rollingUpdate", "partition")
		if partition > 0 {
			description = fmt.Sprintf("分区滚动更新（partition=%d），自动更新目标 %d 个副本", partition, max(0, *desired-partition))
		}
	}
	return fmt.Sprintf("%s，已更新副本 %d/%d，整体就绪副本 %d/%d", description, *updated, *desired, *ready, *desired)
}

func releaseJobProgress(obj *unstructured.Unstructured) string {
	status := projectDiagnostics(inspectionResource{kind: "Job"}, obj).status
	switch status.Phase {
	case "Failed":
		return "Job 执行失败"
	case "Complete":
		return "Job 执行已完成"
	case "FailureTarget":
		return "Job 已触发失败条件，等待终态"
	case "SuccessCriteriaMet":
		return "Job 已满足成功条件，等待终态"
	case "Suspended":
		return "Job 已暂停"
	case "Running", "Pending":
		if status.Active != nil && status.Succeeded != nil && status.Failed != nil {
			return fmt.Sprintf("Job 等待完成，活跃 %d，成功 %d，失败 %d 个 Pod", *status.Active, *status.Succeeded, *status.Failed)
		}
	}
	return "等待 Job 报告运行状态"
}

func releaseCronProgress(ctx context.Context, api dynamic.Interface, cron *unstructured.Unstructured) string {
	state := projectDiagnostics(inspectionResource{kind: "CronJob"}, cron).status
	progress := "等待下次调度"
	if state.Phase == "Suspended" {
		progress = "调度已暂停"
	}
	if state.LastSchedule != "" {
		progress += "，上次调度 " + state.LastSchedule
	}
	var last *unstructured.Unstructured
	var lastSchedule time.Time
	active := 0
	err := visitReleaseChildren(ctx, api, cron, "Job", func(job *unstructured.Unstructured) {
		// 控制器的 scheduled-timestamp 可区分延迟创建的 Job，旧集群用创建时间。
		at, err := time.Parse(time.RFC3339Nano, job.GetAnnotations()[batchv1.CronJobScheduledTimestampAnnotation])
		if err != nil {
			at = job.GetCreationTimestamp().Time
		}
		if last == nil || at.After(lastSchedule) || at.Equal(lastSchedule) && releaseCreatedBefore(last, job) {
			last, lastSchedule = job, at
		}
		if count, _, _ := unstructured.NestedInt64(job.Object, "status", "active"); count > 0 {
			active++
		}
	})
	if err != nil {
		return progress + "，关联 Job 状态暂不可用"
	}
	if last == nil {
		return progress + "，暂无关联 Job"
	}
	return fmt.Sprintf("%s，活跃 Job %d，最近关联 Job %s（%s）", progress, active, last.GetName(), releaseJobProgress(last))
}
