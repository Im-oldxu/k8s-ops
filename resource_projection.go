package main

import (
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation"
)

var resourceColumns = map[string][]string{
	"Pod":                   {"就绪", "重启", "节点", "Pod IP"},
	"Deployment":            {"就绪", "可用副本", "镜像"},
	"StatefulSet":           {"就绪", "已更新副本", "镜像"},
	"DaemonSet":             {"就绪", "可用节点", "镜像"},
	"Job":                   {"完成数", "就绪 Pod", "活跃 Pod", "镜像"},
	"CronJob":               {"调度", "活跃任务", "上次调度", "镜像"},
	"Service":               {"类型", "集群 IP", "端口"},
	"Ingress":               {"入口类", "主机"},
	"NetworkPolicy":         {"策略类型", "入站规则数", "出站规则数"},
	"IngressClass":          {"控制器"},
	"PersistentVolumeClaim": {"容量", "访问模式", "存储类"},
	"PersistentVolume":      {"容量", "访问模式", "回收策略", "存储类"},
	"StorageClass":          {"供应器", "回收策略", "绑定模式", "允许扩容"},
	"ConfigMap":             {"文本项数", "二进制项数", "不可变"},
	"Node":                  {"Kubelet 版本", "操作系统", "架构"},
	"Namespace":             {"终结器数"},
}

type resourceField struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

type resourceRow struct {
	Name      string          `json:"name"`
	Namespace string          `json:"namespace"`
	UID       string          `json:"uid"`
	CreatedAt string          `json:"createdAt,omitempty"`
	Status    string          `json:"status"`
	Tone      string          `json:"tone"`
	Cells     []string        `json:"cells"`
	Fields    []resourceField `json:"fields,omitempty"`
}

const resourceUnknown = "—"

func resourceString(v any) string {
	s, _ := v.(string)
	return s
}

func resourceArray(v any) []any {
	a, _ := v.([]any)
	return a
}

func resourceEnum(v any, values ...string) string {
	if s := resourceString(v); slices.Contains(values, s) {
		return s
	}
	return ""
}

func resourceEnums(v any, allowed ...string) string {
	var result []string
	for _, value := range resourceArray(v) {
		if s := resourceEnum(value, allowed...); s != "" {
			result = append(result, s)
		}
	}
	return strings.Join(result, ", ")
}

func resourceDNS(v any) string {
	if s := resourceString(v); len(validation.IsDNS1123Subdomain(s)) == 0 {
		return s
	}
	return ""
}

func resourceNumber(n *int64) string {
	if n == nil {
		return resourceUnknown
	}
	return strconv.FormatInt(*n, 10)
}

func resourceRatio(ready, desired *int64) string {
	if ready == nil && desired == nil {
		return resourceUnknown
	}
	return resourceNumber(ready) + "/" + resourceNumber(desired)
}

func resourceBool(v any) string {
	if v == true {
		return "是"
	}
	return "否"
}

func resourceIP(v any) string {
	if addr, err := netip.ParseAddr(resourceString(v)); err == nil && addr.Zone() == "" {
		return addr.String()
	}
	return ""
}

func resourceCapacity(m map[string]any) string {
	size := resourceString(m["storage"])
	if len(size) <= 64 {
		if q, err := resource.ParseQuantity(size); err == nil && q.Sign() >= 0 {
			return q.String()
		}
	}
	return ""
}

// 镜像仅展示仓库、标签和内容摘要。URL 用户信息、查询参数、自由文本均不能成为展示值。
var resourceImageRef = regexp.MustCompile(`^([A-Za-z0-9]|\[[0-9A-Fa-f:]+\])[A-Za-z0-9_./:-]*(@[A-Za-z0-9_.+-]+:[A-Fa-f0-9]{32,})?$`)
var resourceDriverRef = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*(/[A-Za-z0-9._/-]+)?$`)
var resourceCronField = regexp.MustCompile(`(?i)^([0-9*/,?-]|JAN|FEB|MAR|APR|MAY|JUN|JUL|AUG|SEP|OCT|NOV|DEC|SUN|MON|TUE|WED|THU|FRI|SAT)+$`)

func resourceSchedule(s string) string {
	if len(s) > 512 {
		return ""
	}
	if resourceEnum(s, "@yearly", "@annually", "@monthly", "@weekly", "@daily", "@midnight", "@hourly") != "" {
		return s
	}
	if interval, ok := strings.CutPrefix(s, "@every "); ok {
		if duration, err := time.ParseDuration(interval); err == nil && duration > 0 {
			return s
		}
	}
	fields := strings.Fields(s)
	if len(fields) != 5 {
		return ""
	}
	for _, field := range fields {
		if !resourceCronField.MatchString(field) {
			return ""
		}
	}
	return strings.Join(fields, " ")
}

func resourceImages(podSpec map[string]any) string {
	var images []string
	for _, raw := range resourceArray(podSpec["containers"]) {
		image := resourceString(releaseMap(raw)["image"])
		if len(image) > 1024 || strings.Contains(image, "//") || !resourceImageRef.MatchString(image) {
			image = resourceUnknown
		}
		images = append(images, image)
	}
	return strings.Join(images, ", ")
}

func resourceDriver(v any) string {
	if s := resourceString(v); len(s) <= 250 && resourceDriverRef.MatchString(s) {
		return s
	}
	return ""
}

func resourcePorts(v any) string {
	var ports []string
	for _, entry := range resourceArray(v) {
		port := releaseMap(entry)
		number := diagnosticNumber(port, "port")
		if number == nil || *number == 0 || *number > 65535 {
			continue
		}
		protocol := resourceEnum(port["protocol"], "TCP", "UDP", "SCTP")
		if port["protocol"] == nil {
			protocol = "TCP"
		}
		if protocol != "" {
			ports = append(ports, resourceNumber(number)+"/"+protocol)
		}
	}
	return strings.Join(ports, ", ")
}

func resourceHosts(rules any) string {
	var hosts []string
	for _, rule := range resourceArray(rules) {
		host := resourceString(releaseMap(rule)["host"])
		if host == "" {
			host = "*"
		} else if resourceDNS(host) == "" && len(validation.IsWildcardDNS1123Subdomain(host)) != 0 {
			continue
		}
		hosts = append(hosts, host)
	}
	return strings.Join(hosts, ", ")
}

func resourceTone(status string) string {
	switch status {
	case "Ready", "Running", "Succeeded", "Complete", "Scheduled", "Active", "Bound", "Available", "SuccessCriteriaMet":
		return "ok"
	case "NotReady", "Failed", "Lost", "Degraded", "FailureTarget", "CrashLoopBackOff", "ErrImagePull", "ImagePullBackOff":
		return "error"
	case "Pending", "Progressing", "Reconciling", "Terminating", "Released":
		return "warn"
	default:
		return "neutral"
	}
}

func (row *resourceRow) pod(spec, status map[string]any, diag diagnosticProjection) {
	// 原生 sidecar 计入就绪分母，普通 init 和临时容器只影响重启总数。
	readyNames := make(map[string]bool)
	for _, raw := range resourceArray(spec["containers"]) {
		readyNames[resourceString(releaseMap(raw)["name"])] = true
	}
	for _, raw := range resourceArray(spec["initContainers"]) {
		c := releaseMap(raw)
		if c["restartPolicy"] == "Always" {
			readyNames[resourceString(c["name"])] = true
		}
	}
	ready := 0
	for _, c := range diag.containers {
		if c.Type != "ephemeral" && readyNames[c.Name] && c.Ready != nil && *c.Ready {
			ready++
		}
		if c.State == "waiting" && resourceEnum(c.Reason, "CrashLoopBackOff", "ErrImagePull", "ImagePullBackOff") != "" {
			row.Status = c.Reason
		}
	}
	readiness := resourceUnknown
	if len(readyNames) != 0 {
		readiness = strconv.Itoa(ready) + "/" + strconv.Itoa(len(readyNames))
	}
	row.Cells = []string{readiness, resourceNumber(diagnosticRestarts(diag.containers)), resourceDNS(spec["nodeName"]), resourceIP(status["podIP"])}
	if images := resourceImages(spec); images != "" {
		row.Fields = []resourceField{{"镜像", images}}
	}
}

func projectResourceRow(kind string, u *unstructured.Unstructured) resourceRow {
	row := resourceRow{Name: u.GetName(), UID: string(u.GetUID()), Namespace: u.GetNamespace(), Status: "已创建"}
	if at := u.GetCreationTimestamp(); !at.IsZero() {
		row.CreatedAt = at.UTC().Format(time.RFC3339Nano)
	}
	spec, status := releaseMap(u.Object, "spec"), releaseMap(u.Object, "status")
	var podNotReady bool
	switch kind {
	case "Pod", "Node", "Deployment", "StatefulSet", "DaemonSet", "Job", "CronJob":
		d := projectDiagnostics(inspectionResource{kind: kind}, u)
		s := d.status
		row.Status = s.Phase
		template := releaseMap(spec, "template", "spec")
		switch kind {
		case "Pod":
			row.pod(spec, status, d)
			podNotReady = row.Status == "Running" && (s.Ready == nil || !*s.Ready)
		case "Node":
			info := releaseMap(status, "nodeInfo")
			version := clusterGitVersion.FindStringSubmatch(resourceString(info["kubeletVersion"]))
			kubelet := ""
			if len(version) > 1 {
				kubelet = version[1]
			}
			row.Cells = []string{kubelet, resourceEnum(info["operatingSystem"], "linux", "windows"), resourceDNS(info["architecture"])}
		case "Deployment", "StatefulSet", "DaemonSet":
			extra := s.Available
			if kind == "StatefulSet" {
				extra = diagnosticCount(status, "updatedReplicas")
			}
			row.Cells = []string{resourceRatio(s.ReadyCount, s.Desired), resourceNumber(extra), resourceImages(template)}
		case "Job":
			completions := resourceNumber(s.Succeeded)
			if s.Desired != nil {
				completions = resourceRatio(s.Succeeded, s.Desired)
			}
			row.Cells = []string{completions, resourceNumber(diagnosticCount(status, "ready")), resourceNumber(s.Active), resourceImages(template)}
		case "CronJob":
			row.Cells = []string{resourceSchedule(s.Schedule), resourceNumber(s.Active), s.LastSchedule, resourceImages(releaseMap(spec, "jobTemplate", "spec", "template", "spec"))}
		}
	case "Service":
		ip := resourceIP(spec["clusterIP"])
		if spec["clusterIP"] == "None" {
			ip = "None"
		}
		row.Cells = []string{resourceEnum(spec["type"], "ClusterIP", "NodePort", "LoadBalancer", "ExternalName"), ip, resourcePorts(spec["ports"])}
	case "Ingress":
		row.Cells = []string{resourceDNS(spec["ingressClassName"]), resourceHosts(spec["rules"])}
	case "NetworkPolicy":
		row.Cells = []string{resourceEnums(spec["policyTypes"], "Ingress", "Egress"),
			strconv.Itoa(len(resourceArray(spec["ingress"]))), strconv.Itoa(len(resourceArray(spec["egress"])))}
	case "IngressClass":
		row.Cells = []string{resourceDriver(spec["controller"])}
	case "PersistentVolume", "PersistentVolumeClaim":
		modeSource := spec["accessModes"]
		capacity := releaseMap(spec, "capacity")
		row.Status = resourceEnum(status["phase"], "Pending", "Bound", "Lost")
		if kind == "PersistentVolume" {
			row.Status = resourceEnum(status["phase"], "Pending", "Available", "Bound", "Released", "Failed")
		} else {
			capacity = releaseMap(status, "capacity")
			if status["accessModes"] != nil {
				modeSource = status["accessModes"]
			}
		}
		row.Cells = []string{resourceCapacity(capacity), resourceEnums(modeSource, "ReadWriteOnce", "ReadOnlyMany", "ReadWriteMany", "ReadWriteOncePod")}
		if kind == "PersistentVolume" {
			row.Cells = append(row.Cells, resourceEnum(spec["persistentVolumeReclaimPolicy"], "Retain", "Recycle", "Delete"))
		}
		row.Cells = append(row.Cells, resourceDNS(spec["storageClassName"]))
	case "StorageClass":
		row.Cells = []string{resourceDriver(u.Object["provisioner"]), resourceEnum(u.Object["reclaimPolicy"], "Retain", "Delete", "Recycle"),
			resourceEnum(u.Object["volumeBindingMode"], "Immediate", "WaitForFirstConsumer"), resourceBool(u.Object["allowVolumeExpansion"])}
	case "ConfigMap":
		row.Cells = []string{strconv.Itoa(len(releaseMap(u.Object, "data"))), strconv.Itoa(len(releaseMap(u.Object, "binaryData"))), resourceBool(u.Object["immutable"])}
	case "Namespace":
		row.Status = resourceEnum(status["phase"], "Active", "Terminating")
		row.Cells = []string{strconv.Itoa(len(resourceArray(spec["finalizers"])))}
	}
	if row.Status == "" {
		row.Status = "Unknown"
	}
	if u.GetDeletionTimestamp() != nil {
		row.Status = "Terminating"
	}
	row.Tone = resourceTone(row.Status)
	if podNotReady && row.Status == "Running" {
		row.Tone = "warn"
	}
	for i, cell := range row.Cells {
		if cell == "" {
			row.Cells[i] = resourceUnknown
		}
	}
	return row
}
