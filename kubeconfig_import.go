package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"unicode"

	"github.com/google/uuid"
	kubeyaml "k8s.io/apimachinery/pkg/util/yaml"
	configv1 "k8s.io/client-go/tools/clientcmd/api/v1"
	"sigs.k8s.io/yaml"
)

const kubeconfigLimit = 1 << 20

type importItem struct {
	Index    int    `json:"index"`
	Name     string `json:"name"`
	Endpoint string `json:"endpoint"`
	AuthType string `json:"authType"`
	Message  string `json:"message"`
	secret   connectionSecret
}

// 延迟解码每个凭据和集群，使一份损坏的证书不会影响其他上下文。
type namedConfigEntry struct {
	Name    string          `json:"name"`
	Cluster json.RawMessage `json:"cluster"`
	User    json.RawMessage `json:"user"`
}

type importCluster struct{ endpoint, ca, message string }
type importUser struct{ token, cert, key, message string }

// 编号按原文件顺序展示，引用按名称解析。共享同一 CA 或私钥的上下文复用解析结果。
func configIndex[T any](entries []namedConfigEntry, read func(namedConfigEntry) T) map[string]*T {
	result := make(map[string]*T, len(entries))
	for _, entry := range entries {
		if _, exists := result[entry.Name]; exists || entry.Name == "" {
			result[entry.Name] = nil
			continue
		}
		value := read(entry)
		result[entry.Name] = &value
	}
	return result
}

func parseKubeconfig(source string) ([]importItem, error) {
	if len(source) > kubeconfigLimit {
		return nil, &authProblem{413, "kubeconfig 文件最大为 1 MiB"}
	}
	reader := kubeyaml.NewYAMLReader(bufio.NewReader(strings.NewReader(source)))
	document, err := reader.Read()
	if err != nil {
		return nil, &authProblem{400, "请上传或粘贴一份 kubeconfig"}
	}
	if _, err = reader.Read(); err != io.EOF {
		return nil, &authProblem{400, "请每次提交一份 kubeconfig 文档"}
	}
	data, err := yaml.YAMLToJSONStrict(document)
	var cfg struct {
		Kind, APIVersion string
		Clusters, Users  []namedConfigEntry
		Contexts         []configv1.NamedContext
	}
	if err != nil || json.Unmarshal(data, &cfg) != nil || cfg.Kind != "Config" || cfg.APIVersion != "v1" || len(cfg.Contexts) == 0 {
		return nil, &authProblem{400, "请提供包含上下文的 v1 Config 格式 kubeconfig"}
	}
	clusters, users := configIndex(cfg.Clusters, readImportCluster), configIndex(cfg.Users, readImportUser)
	items := make([]importItem, len(cfg.Contexts))
	for i, entry := range cfg.Contexts {
		name := strings.TrimSpace(entry.Name)
		if name == "" || strings.IndexFunc(name, unicode.IsControl) >= 0 {
			name = fmt.Sprintf("上下文 %d", i+1)
		}
		item := &items[i]
		item.Index, item.Name = i, name
		item.setConnection(clusters[entry.Context.Cluster], users[entry.Context.AuthInfo])
	}
	return items, nil
}

func readImportCluster(entry namedConfigEntry) importCluster {
	var c configv1.Cluster
	clusterErr := json.Unmarshal(entry.Cluster, &c)
	endpoint, err := normalizeClusterEndpoint(c.Server)
	if err != nil {
		return importCluster{message: "请补充有效的 Kubernetes HTTPS API 地址和内嵌凭据"}
	}
	value := importCluster{endpoint: endpoint}
	origin, _ := url.Parse(endpoint)
	switch {
	case clusterErr != nil:
		value.message = "请提供有效的内嵌 CA 证书数据"
	case c.ProxyURL != "" || c.InsecureSkipTLSVerify || c.TLSServerName != "" && !strings.EqualFold(c.TLSServerName, origin.Hostname()):
		value.message = "请提供可直连并能验证 API 主机名的 HTTPS 地址及 CA"
	case len(c.CertificateAuthorityData) == 0:
		value.message = "请将 CA 证书内嵌到 certificate-authority-data"
	default:
		value.ca = string(c.CertificateAuthorityData)
	}
	return value
}

func readImportUser(entry namedConfigEntry) importUser {
	var user configv1.AuthInfo
	if json.Unmarshal(entry.User, &user) != nil {
		return importUser{message: "用户凭据格式或证书数据无效，请补充内嵌凭据"}
	}
	switch {
	case user.Exec != nil || user.AuthProvider != nil || user.Username != "" || user.Password != "":
		return importUser{message: "此上下文依赖认证插件或账号登录，请提供可移植的令牌或内嵌客户端证书与私钥"}
	case user.Impersonate != "" || user.ImpersonateUID != "" || len(user.ImpersonateGroups) != 0 || len(user.ImpersonateUserExtra) != 0:
		return importUser{message: "请提供直接代表目标身份的凭据"}
	case user.TokenFile != "" || user.ClientCertificate != "" && len(user.ClientCertificateData) == 0 || user.ClientKey != "" && len(user.ClientKeyData) == 0:
		return importUser{message: "此上下文依赖本机文件，请提供内嵌令牌或内嵌客户端证书与私钥"}
	}
	return importUser{token: user.Token, cert: string(user.ClientCertificateData), key: string(user.ClientKeyData)}
}

func (item *importItem) setConnection(cluster *importCluster, user *importUser) {
	if cluster == nil {
		item.Message = "集群引用缺失或重名，请补充准确的 API 地址"
		return
	}
	item.Endpoint = cluster.endpoint
	switch {
	case cluster.message != "":
		item.Message = cluster.message
	case user == nil:
		item.Message = "用户引用缺失或重名，请补充内嵌凭据"
	case user.message != "":
		item.Message = user.message
	default:
		secret := connectionSecret{Token: user.token, CA: cluster.ca, ClientCert: user.cert, ClientKey: user.key}
		if err := secret.validate(); err != nil {
			item.Message = err.Error()
			return
		}
		item.secret = secret
		item.AuthType = "token"
		if secret.ClientCert != "" {
			item.AuthType = "certificate"
		}
	}
}

func (s *clusterRegistry) previewImport(w http.ResponseWriter, r *http.Request, _ *localAccount, _ []byte, _ int64) error {
	var input struct{ Kubeconfig string }
	if err := readJSONBody(w, r, &input, 2*kubeconfigLimit); err != nil {
		return err
	}
	items, err := parseKubeconfig(input.Kubeconfig)
	if err == nil {
		authJSON(w, 200, map[string]any{"contexts": items})
	}
	return err
}

func (s *clusterRegistry) importContext(w http.ResponseWriter, r *http.Request, _ *localAccount, token []byte, _ int64) error {
	var input struct {
		Kubeconfig, RequestID string
		Index                 *int
	}
	if err := readJSONBody(w, r, &input, 2*kubeconfigLimit); err != nil {
		return err
	}
	key, err := uuid.Parse(input.RequestID)
	if err != nil || key == uuid.Nil || key.String() != input.RequestID || input.Index == nil {
		return badBody
	}
	items, err := parseKubeconfig(input.Kubeconfig)
	if err != nil {
		return err
	}
	if *input.Index < 0 || *input.Index >= len(items) {
		return &authProblem{400, "请选择预览中的上下文"}
	}
	item := items[*input.Index]
	if err := checkClusterAddress(r.Context(), s.auth.db, item.Endpoint, 0); err != nil {
		return err
	}
	name := []rune(item.Name)
	record := clusterRecord{Name: string(name[:min(len(name), 64)]), Endpoint: item.Endpoint, Message: item.Message, importKey: input.RequestID}
	return s.verifyAndSave(w, r, token, &record, item.secret, "cluster_import", nil)
}
