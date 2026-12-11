package main

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func plannedFixture(t *testing.T, doc string, form bool) releaseItem {
	t.Helper()
	items, err := planRelease(releaseRequest{RequestID: "fixture", Targets: []releaseTarget{{7, "orders"}},
		Documents: []releaseDocument{{YAML: doc, Form: form}}})
	if err != nil || len(items) != 1 {
		t.Fatalf("计划应包含一个资源，得到 %d 项，错误 %v", len(items), err)
	}
	return items[0]
}

func TestReleasePlanTargetOrdinalsAndDependencies(t *testing.T) {
	const workload = `apiVersion: batch/v1
kind: CronJob
metadata: {name: reports}
spec:
  jobTemplate:
    spec:
      template:
        spec:
          volumes:
          - {name: a, persistentVolumeClaim: {claimName: files}}
          - {name: b, persistentVolumeClaim: {claimName: files}}
---
# 空段
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: web}
spec:
  defaultBackend: {service: {name: web, port: {number: 80}}}
  rules:
  - http:
      paths:
      - {path: /, pathType: Prefix, backend: {service: {name: web, port: {number: 80}}}}`
	req := releaseRequest{RequestID: "order", Targets: []releaseTarget{{7, "test"}, {9, "qa"}}, Documents: []releaseDocument{
		{YAML: workload}, {ClusterIDs: []int64{9}, YAML: "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: unique, namespace: special}"},
		{ClusterIDs: []int64{7}, YAML: "apiVersion: v1\nkind: Service\nmetadata: {name: web}"},
		{YAML: "apiVersion: v1\nkind: PersistentVolumeClaim\nmetadata: {name: files}\nspec: {storageClassName: outsider}"},
		{YAML: "apiVersion: storage.k8s.io/v1\nkind: StorageClass\nmetadata: {name: disk, namespace: stray}"},
	}}
	for _, choice := range []string{"", "qa", "special"} {
		if choice != "" {
			req.Choices = []releaseChoice{{9, 2, choice}}
		}
		items, err := planRelease(req)
		if err != nil || len(items) != 10 {
			t.Fatalf("多目标展开错误，得到 %d 项，%v", len(items), err)
		}
		visited := map[releasePosition]bool{}
		for _, item := range items {
			for _, dep := range item.Depends {
				if !visited[releasePosition{item.ClusterID, dep}] {
					t.Fatal("前置项必须在同一目标中先于当前项")
				}
			}
			visited[releasePosition{item.ClusterID, item.Ordinal}] = true
			switch item.Ordinal {
			case 0:
				if !slices.Equal(item.Depends, []int{4}) {
					t.Fatal("CronJob 未按原序号引用 PVC")
				}
			case 1:
				if (item.ClusterID == 7 && !slices.Equal(item.Depends, []int{3})) || (item.ClusterID == 9 && len(item.Depends) != 0) {
					t.Fatal("Ingress 引用了不同集群的 Service 或丢失本地依赖")
				}
			case 2:
				if item.ClusterID != 9 || item.DefaultNamespace != "qa" || item.ExplicitNamespace != "special" ||
					item.Conflict != (choice == "") || (item.Issue != "") != (choice == "") ||
					(choice != "" && (item.Namespace != choice || releaseMap(item.Manifest, "metadata")["namespace"] != choice)) {
					t.Fatal("显式命名空间选项与对应目标不匹配")
				}
			case 3:
				if item.ClusterID != 7 {
					t.Fatal("Service 展开到了未选集群")
				}
			case 4:
				if len(item.Depends) != 0 || item.Namespace != item.DefaultNamespace {
					t.Fatal("PVC 引用已有 StorageClass 时改变了作用域或依赖")
				}
			case 5:
				if item.Namespace != "" || item.Conflict || releaseMap(item.Manifest, "metadata")["namespace"] != nil {
					t.Fatal("集群级资源携带命名空间")
				}
			}
		}
	}
}

func TestReleasePlanSecretAndReservedFields(t *testing.T) {
	const root = "apiVersion: v1\nkind: Secret\nmetadata: {name: credential}\n"
	item := plannedFixture(t, root+"data: {existing: eA==, shared: eQ==}\nstringData: {shared: '新', empty: ''}", false)
	if item.Manifest["stringData"] != nil || !reflect.DeepEqual(item.Manifest["data"],
		map[string]any{"existing": "eA==", "shared": "5paw", "empty": ""}) {
		t.Fatal("Secret 明文合并及 Base64 规范化失败")
	}
	const canary = "sensitive-fixture-input"
	for _, doc := range []string{
		root + "data: {x: '" + canary + "'}", root + "stringData: {bad/key: '" + canary + "'}",
		root + "stringData: {k: '" + canary + "', k: duplicate}", root + "stringData: {k: [x]}",
		root + "metadata: {name: duplicate, annotations: {x: " + canary + "}}",
		"apiVersion: v1\nkind: Secret\nmetadata: {name: test, annotations: {kubectl.kubernetes.io/last-applied-configuration: " + canary + "}}",
		"apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: test}\nspec: {template: {metadata: {annotations: {ops.kubeatlas.io/operation: " + canary + "}}}}",
		"apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: test}\nspec: {template: {$patch: replace}}",
	} {
		_, err := planRelease(releaseRequest{Targets: []releaseTarget{{7, "orders"}}, Documents: []releaseDocument{{YAML: doc}}})
		if err == nil || strings.Contains(err.Error(), canary) || strings.Contains(err.Error(), "bad/key") {
			t.Fatal("无效或保留字段被接受，或错误回显了输入")
		}
	}
}

func TestReleasePlanGenerateNameAndRollbacks(t *testing.T) {
	req := releaseRequest{RequestID: "create-a", Targets: []releaseTarget{{8, "orders"}, {9, "qa"}},
		Documents: []releaseDocument{{YAML: "apiVersion: v1\nkind: ConfigMap\nmetadata: {generateName: import-}"}},
		Rollbacks: []releaseRollback{
			{ClusterID: 9, Namespace: "billing", Name: "api", UID: "instance", ResourceVersion: "rv-87", Revision: "2"},
			{ClusterID: 8, Namespace: "orders", Name: "api", UID: "other", ResourceVersion: "rv-11", Revision: "3"},
		}}
	first, err := planRelease(req)
	if err != nil || len(first) != 4 {
		t.Fatal("具名新建及独立回滚计划失败", err)
	}
	repeated, err := planRelease(req)
	if err != nil || !reflect.DeepEqual(first, repeated) || first[0].Name == first[2].Name {
		t.Fatal("生成名未区分目标或重试改变了目标名")
	}
	for _, i := range []int{0, 2} {
		item := first[i]
		meta := releaseMap(item.Manifest, "metadata")
		if item.Mode != "create" || item.Ordinal != 0 || !strings.HasPrefix(item.Name, "import-") || meta["name"] != item.Name || meta["generateName"] != nil {
			t.Fatal("生成名未锁定为仅新建项目")
		}
	}
	if first[1].ClusterID != 8 || first[1].Ordinal != 2 || first[1].Rollback.Revision != "3" ||
		first[3].ClusterID != 9 || first[3].Ordinal != 1 || first[3].Namespace != "billing" || first[3].Mode != "rollback" {
		t.Fatal("回滚选择被交叉展开或重排序号")
	}
	req.RequestID = "create-b"
	different, err := planRelease(req)
	if err != nil || first[0].Name == different[0].Name {
		t.Fatal("新批次复用了旧生成名")
	}
	for _, change := range []func(*releaseRollback){
		func(r *releaseRollback) { r.UID = "" }, func(r *releaseRollback) { r.ResourceVersion = "" },
		func(r *releaseRollback) { r.Revision = "0" }, func(r *releaseRollback) { r.Revision = "1.0" },
		func(r *releaseRollback) { r.Name = "../api" }, func(r *releaseRollback) { r.Namespace = "bad/team" },
		func(r *releaseRollback) { r.UID = "untrusted\nvalue" }, func(r *releaseRollback) { r.ClusterID = 71 },
	} {
		bad := req
		bad.Rollbacks = slices.Clone(req.Rollbacks)
		change(&bad.Rollbacks[0])
		if _, err := planRelease(bad); err == nil {
			t.Fatal("无效修订、作用域、UID 或选版时的版本通过了计划校验")
		}
	}
}

func TestReleasePlanLimitsChoicesAndIngressIssue(t *testing.T) {
	const doc = "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: test}"
	req := releaseRequest{Targets: []releaseTarget{{7, "orders"}}, Documents: []releaseDocument{{YAML: doc}}}
	for _, ids := range [][]int64{{}, {8}, {7, 7}} {
		req.Documents[0].ClusterIDs = ids
		if _, err := planRelease(req); !errors.Is(err, errReleaseTarget) {
			t.Fatal("空、重复或未声明的 clusterIds 通过了校验")
		}
	}
	req.Documents[0].ClusterIDs = nil
	for _, choice := range []releaseChoice{{7, 0, "outsider"}, {7, 9, "orders"}, {8, 0, "orders"}} {
		req.Choices = []releaseChoice{choice}
		if _, err := planRelease(req); !errors.Is(err, errReleaseChoice) {
			t.Fatal("无效目标选择被忽略")
		}
	}
	req.Choices = nil
	req.Documents[0].YAML = doc + "\ndata: {key: '" + strings.Repeat("x", 512<<10) + "'}"
	req.Targets = nil
	for i := range 32 {
		req.Targets = append(req.Targets, releaseTarget{int64(i + 1), "orders"})
	}
	if _, err := planRelease(req); err == nil || !strings.Contains(err.Error(), "16 MiB") {
		t.Fatal("目标展开后的 16 MiB 总量上限未生效")
	}
	req.Targets = req.Targets[:31]
	if _, err := planRelease(req); err != nil {
		t.Fatal("低于展开限制的合法清单被拒绝", err)
	}
	ingress := plannedFixture(t, `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: web}
spec: {rules: [{host: shop.test, http: {paths: [{path: /buy, pathType: Prefix, backend: {}}]}}]}`, true)
	if ingress.Issue == "" || !strings.Contains(fmt.Sprint(ingress.Manifest), "shop.test") || !strings.Contains(fmt.Sprint(ingress.Manifest), "/buy") {
		t.Fatal("缺少后端时未保留主机、路径及待补齐提示")
	}
}
