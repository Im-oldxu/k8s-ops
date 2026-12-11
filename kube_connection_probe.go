package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"
	authenticationv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	metricsv1 "k8s.io/metrics/pkg/apis/metrics/v1"
	metricsbeta "k8s.io/metrics/pkg/apis/metrics/v1beta1"
)

const (
	selfIdentityPath  = "/apis/authentication.k8s.io/v1/selfsubjectreviews"
	selfAccessPath    = "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews"
	kubeSystemPath    = "/api/v1/namespaces/kube-system"
	clusterJSON       = "application/json"
	clusterListAccept = "application/json;as=PartialObjectMetadataList;g=meta.k8s.io;v=v1"
)

// 只展示数值版本；构建标记、发行商后缀等上游可控文本不进入登记或诊断。
var clusterGitVersion = regexp.MustCompile(`^(v[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,6})([-+][0-9A-Za-z.+-]+)?$`)

func (n clusterNetwork) connect(ctx context.Context, endpoint string, secret connectionSecret) (*clusterClient, clusterCheck) {
	c, err := n.newClient(endpoint, secret)
	if err != nil {
		return nil, clusterCheck{Message: err.Error()}
	}
	checkCtx, cancel := context.WithTimeout(ctx, clusterCheckTimeout)
	defer cancel()
	check, err := c.coreCheck(checkCtx, secret.Token)
	if err != nil {
		c.close()
		return nil, clusterCheck{Message: err.Error()}
	}
	metricsCtx, stop := context.WithTimeout(checkCtx, clusterMetricsTimeout)
	check.MetricsVersion, err = c.checkMetrics(metricsCtx)
	stop()
	if ctx.Err() != nil {
		c.close()
		return nil, clusterCheck{Message: safeClusterError(ctx.Err()).Error()}
	}
	check.Ready = true
	if err != nil {
		check.Message = err.Error()
	}
	return c, check
}

func (c *clusterClient) coreCheck(ctx context.Context, token string) (clusterCheck, error) {
	review := authenticationv1.SelfSubjectReview{
		TypeMeta: metav1.TypeMeta{APIVersion: authenticationv1.SchemeGroupVersion.String(), Kind: "SelfSubjectReview"},
	}
	var identityReview authenticationv1.SelfSubjectReview
	if err := c.request(ctx, http.MethodPost, selfIdentityPath, clusterJSON, &review, &identityReview); err != nil {
		return clusterCheck{}, fmt.Errorf("接入凭据身份验证失败：%w", err)
	}
	user := identityReview.Status.UserInfo
	if identityReview.TypeMeta != review.TypeMeta || strings.TrimSpace(user.Username) == "" || user.Username == "system:anonymous" ||
		slices.Contains(user.Groups, "system:unauthenticated") || !slices.Contains(user.Groups, "system:authenticated") {
		return clusterCheck{}, errors.New("Kubernetes API 未确认凭据对应的已认证身份")
	}

	var version struct{ GitVersion string }
	if err := c.request(ctx, http.MethodGet, "/version", clusterJSON, nil, &version); err != nil {
		return clusterCheck{}, fmt.Errorf("读取 Kubernetes 版本失败：%w", err)
	}
	match := clusterGitVersion.FindStringSubmatch(version.GitVersion)
	if match == nil || token != "" && strings.Contains(match[1], token) {
		return clusterCheck{}, errors.New("Kubernetes API 未返回有效版本")
	}
	var namespace metav1.PartialObjectMetadata
	if err := c.request(ctx, http.MethodGet, kubeSystemPath, clusterJSON, nil, &namespace); err != nil {
		return clusterCheck{}, fmt.Errorf("读取 kube-system 集群标识失败：%w", err)
	}
	uid := string(namespace.UID)
	id, err := uuid.Parse(uid)
	if namespace.APIVersion != "v1" || namespace.Kind != "Namespace" || namespace.Name != "kube-system" ||
		err != nil || id == uuid.Nil || uid != id.String() || token != "" && strings.Contains(uid, token) {
		return clusterCheck{}, errors.New("kube-system Namespace 未返回有效的集群标识")
	}
	// 只申请元数据，不取下一页。必须实际接受全集群 LIST，包括集群中尚无对象的情形。
	for _, resource := range [...]string{"namespaces", "nodes", "pods"} {
		var list struct {
			metav1.TypeMeta
			Items json.RawMessage
		}
		err := c.request(ctx, http.MethodGet, "/api/v1/"+resource+"?limit=1", clusterListAccept, nil, &list)
		if err != nil {
			return clusterCheck{}, fmt.Errorf("读取核心资源 %s 失败：%w", resource, err)
		}
		// API Server 对空的元数据列表可能编码为 items:null，缺失 items 则不是完整的列表。
		var items []struct{}
		if list.APIVersion != "meta.k8s.io/v1" || list.Kind != "PartialObjectMetadataList" ||
			json.Unmarshal(list.Items, &items) != nil || len(items) > 1 {
			return clusterCheck{}, fmt.Errorf("核心资源 %s 返回的列表无效", resource)
		}
	}
	return clusterCheck{Version: match[1], Identity: uid}, nil
}

func (c *clusterClient) checkMetrics(ctx context.Context) (string, error) {
	var failure error
	for _, gv := range [...]schema.GroupVersion{metricsv1.SchemeGroupVersion, metricsbeta.SchemeGroupVersion} {
		if ctx.Err() != nil {
			return "", fmt.Errorf("Metrics 验证未完成：%w", safeClusterError(ctx.Err()))
		}
		var api metav1.APIResourceList
		err := c.request(ctx, http.MethodGet, "/apis/"+gv.String(), clusterJSON, nil, &api)
		if errors.Is(err, errClusterAbsent) {
			continue
		}
		if err != nil {
			failure = fmt.Errorf("Metrics API 发现失败：%w", err)
			continue
		}
		if api.Kind != "APIResourceList" || api.GroupVersion != gv.String() || !hasMetricLists(api.APIResources) {
			failure = errors.New("Metrics API 未提供完整的节点和 Pod 指标列表")
			continue
		}
		if err := c.metricPermissions(ctx, gv); err != nil {
			failure = err
			continue
		}
		return gv.Version, nil
	}
	if failure != nil {
		return "", failure
	}
	return "", errors.New("集群未提供受支持的 Metrics API")
}

func hasMetricLists(resources []metav1.APIResource) bool {
	var nodes, pods bool
	for _, r := range resources {
		if !slices.Contains(r.Verbs, "list") {
			continue
		}
		switch r.Name {
		case "nodes":
			nodes = nodes || (!r.Namespaced && r.Kind == "NodeMetrics")
		case "pods":
			pods = pods || (r.Namespaced && r.Kind == "PodMetrics")
		}
	}
	return nodes && pods
}

func (c *clusterClient) metricPermissions(ctx context.Context, gv schema.GroupVersion) error {
	for _, resource := range [...]string{"nodes", "pods"} {
		review := authorizationv1.SelfSubjectAccessReview{
			TypeMeta: metav1.TypeMeta{APIVersion: authorizationv1.SchemeGroupVersion.String(), Kind: "SelfSubjectAccessReview"},
			Spec: authorizationv1.SelfSubjectAccessReviewSpec{ResourceAttributes: &authorizationv1.ResourceAttributes{
				Group: gv.Group, Version: gv.Version, Resource: resource, Verb: "list",
			}},
		}
		var result authorizationv1.SelfSubjectAccessReview
		if err := c.request(ctx, http.MethodPost, selfAccessPath, clusterJSON, &review, &result); err != nil {
			return fmt.Errorf("Metrics %s 权限验证失败：%w", resource, err)
		}
		if result.TypeMeta != review.TypeMeta || result.Status.EvaluationError != "" {
			return fmt.Errorf("Metrics %s 权限验证未得到有效结果", resource)
		}
		if !result.Status.Allowed || result.Status.Denied {
			return fmt.Errorf("接入凭据缺少 Metrics %s 的集群范围 list 权限", resource)
		}
	}
	return nil
}
