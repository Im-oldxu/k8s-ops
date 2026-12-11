package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestKubeconfigClientCertificateTransport(t *testing.T) {
	pair, err := serverCertificate("", "", true)
	if err != nil {
		t.Fatal(err)
	}
	key, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || len(r.TLS.PeerCertificates) != 1 ||
			!bytes.Equal(r.TLS.PeerCertificates[0].Raw, pair.Certificate[0]) {
			t.Error("upstream did not receive only the selected certificate")
		}
		io.WriteString(w, `{"gitVersion":"v1.37.0"}`)
	}))
	server.TLS = &tls.Config{ClientAuth: tls.RequireAnyClientCert, MinVersion: tls.VersionTLS12}
	server.StartTLS()
	defer server.Close()
	secret := connectionSecret{
		CA:         string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})),
		ClientCert: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]})),
		ClientKey:  string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key})),
	}
	network := fixtureClusterNetwork(t, "127.0.0.1/32")
	client, err := network.newClient(server.URL, secret)
	if err != nil {
		t.Fatal(err)
	}
	defer client.close()
	var result struct{ GitVersion string }
	if err := client.request(t.Context(), "GET", "/version", clusterJSON, nil, &result); err != nil || result.GitVersion != "v1.37.0" {
		t.Fatal("certificate-authenticated HTTPS request did not succeed", err)
	}
	secret.ClientKey = "invalid fixture"
	if _, err := network.newClient(server.URL, secret); err == nil || strings.Contains(err.Error(), secret.ClientKey) {
		t.Fatal("invalid private key must be rejected with a safe diagnostic")
	}
}

const importFixture = `apiVersion: v1
kind: Config
clusters:
- name: west
  cluster: {server: "https://west.test", certificate-authority-data: Y2EtZml4dHVyZQ==}
- name: east
  cluster: {server: "https://east.test", certificate-authority-data: Y2EtZml4dHVyZQ==}
- name: lab
  cluster: {server: "https://lab.test", certificate-authority-data: Y2EtZml4dHVyZQ==}
users:
- name: service
  user: {token: import-fixture-token}
- name: certificate
  user: {client-certificate-data: Y2VydC1maXh0dXJl, client-key-data: a2V5LWZpeHR1cmU=}
- name: expired
  user: {token: reject-old}
contexts:
- name: west-reader
  context: {cluster: west, user: service}
- name: east-reader
  context: {cluster: east, user: certificate}
- name: lab-reader
  context: {cluster: lab, user: expired}
current-context: west-reader`

func TestKubeconfigSelectionAndPendingRetry(t *testing.T) {
	s, admin, mux := clusterFixture(t)
	probes := 0
	connect := s.connect
	s.connect = func(ctx context.Context, endpoint string, secret connectionSecret) (*clusterClient, clusterCheck) {
		probes++
		if endpoint == "https://east.test" && (secret.ClientCert != "cert-fixture" || secret.ClientKey != "key-fixture" || secret.Token != "") {
			t.Fatal("certificate credential lost")
		}
		return connect(ctx, endpoint, secret)
	}
	const preview, submit = "/api/clusters/import/preview", "/api/clusters/import/context"
	guest := newBrowser(t, mux)
	body := map[string]any{"kubeconfig": importFixture}
	identityRequest(t, guest, "POST", preview, body, 401)
	service := s.auth
	service.registerIdentityAdmin(mux.(*http.ServeMux))
	member := identityTestAccount(t, admin, "导入权限测试")
	identityRequest(t, guest, "POST", "/api/auth/login", map[string]string{"username": member.Username, "password": identityTestPassword}, 200)
	guest.readSession(t)
	identityRequest(t, guest, "POST", preview, body, 403)
	identityRequest(t, guest, "POST", submit, body, 403)
	w := identityRequest(t, admin, "POST", preview, body, 200)
	for _, sensitive := range []string{"import-fixture-token", "reject-old", "key-fixture", "ca-fixture", "a2V5LWZpeHR1cmU=", "Y2EtZml4dHVyZQ=="} {
		if strings.Contains(w.Body.String(), sensitive) {
			t.Fatal("preview included raw connection material")
		}
	}
	items := decodeIdentity[map[string][]importItem](t, w)["contexts"]
	if len(items) != 3 || items[1].AuthType != "certificate" || probes != 0 {
		t.Fatal("preview changed state or lost an available authentication mode")
	}
	identityCount(t, s.auth.db, 0, `SELECT count(*) FROM clusters`)
	identityRequest(t, admin, "POST", submit, body, 400)
	var imported []clusterRecord
	for _, i := range []int{1, 2, 0} {
		body["index"], body["requestId"] = i, uuid.NewString()
		imported = append(imported, decodeIdentity[clusterRecord](t, identityRequest(t, admin, "POST", submit, body, 201)))
	}
	if imported[0].Status != "connected" || imported[1].Status != "pending" || imported[2].Status != "connected" || probes != 3 {
		t.Fatal("one failed cluster affected another selected context")
	}
	identityRequest(t, admin, "POST", submit, body, 409)
	if probes != 3 {
		t.Fatal("duplicate endpoint was probed unnecessarily")
	}
	identityCount(t, s.auth.db, 2, `SELECT count(*) FROM vault_records`)
	identityRequest(t, admin, "PUT", fmt.Sprintf("/api/clusters/%d/credentials", imported[1].ID), map[string]any{
		"revision": 1, "token": "corrected-fixture", "ca": "ca-fixture",
	}, 200)
	identityCount(t, s.auth.db, 1, `SELECT count(*) FROM clusters WHERE revision=2 AND status='connected'`)
	identityCount(t, s.auth.db, 2, `SELECT count(*) FROM clusters WHERE revision=1 AND status='connected'`)
	identityRequest(t, admin, "POST", fmt.Sprintf("/api/clusters/%d/check", imported[0].ID), map[string]int{"revision": 1}, 200)
	if probes != 5 {
		t.Fatal("single-item retry or certificate recheck repeated other targets")
	}
}

func TestKubeconfigIsolatesInvalidEntries(t *testing.T) {
	s, admin, _ := clusterFixture(t)
	for _, tc := range []struct{ field, replacement, want string }{
		{"token: import-fixture-token", "exec: {command: unused}", "插件"},
		{"token: import-fixture-token", "tokenFile: unused", "本机文件"},
		{"token: import-fixture-token", "auth-provider: {name: unused}", "插件"},
		{"token: import-fixture-token", "client-certificate: unused, client-key: unused", "本机文件"},
		{"token: import-fixture-token", "client-key-data: '@'", "证书数据"},
		{"certificate-authority-data: Y2EtZml4dHVyZQ==", "certificate-authority: unused", "内嵌"},
		{"certificate-authority-data: Y2EtZml4dHVyZQ==", "insecure-skip-tls-verify: true", "直连"},
		{"certificate-authority-data: Y2EtZml4dHVyZQ==", "proxy-url: https://unused.test", "直连"},
	} {
		source := strings.Replace(importFixture, tc.field, tc.replacement, 1)
		items, err := parseKubeconfig(source)
		if err != nil || len(items) != 3 || !strings.Contains(items[0].Message, tc.want) || items[1].Message != "" {
			t.Fatal("unsupported source was not isolated or classified", tc.want)
		}
	}
	invalid := strings.Replace(importFixture, "https://west.test", "http://invalid.test", 1)
	s.connect = func(context.Context, string, connectionSecret) (*clusterClient, clusterCheck) {
		t.Fatal("invalid declarative input initiated a connection")
		return nil, clusterCheck{}
	}
	body := map[string]any{"kubeconfig": invalid, "index": 0, "requestId": uuid.NewString()}
	pending := decodeIdentity[clusterRecord](t, identityRequest(t, admin, "POST", "/api/clusters/import/context", body, 201))
	if pending.Endpoint != "" || pending.Status != "pending" || pending.Message == "" {
		t.Fatal("invalid endpoint was not saved for individual correction")
	}
	identityRequest(t, admin, "POST", "/api/clusters/import/context", body, 409)
	identityCount(t, s.auth.db, 1, `SELECT count(*) FROM clusters`)
	identityCount(t, s.auth.db, 0, `SELECT count(*) FROM vault_records`)
	s.connect = func(_ context.Context, endpoint string, _ connectionSecret) (*clusterClient, clusterCheck) {
		return new(clusterClient), clusterCheck{Ready: true, Identity: endpoint}
	}
	fixed := decodeIdentity[clusterRecord](t, identityRequest(t, admin, "PUT", fmt.Sprintf("/api/clusters/%d/credentials", pending.ID),
		map[string]any{"revision": 1, "endpoint": "https://fixed.test", "token": "fixture", "ca": "fixture-CA"}, 200))
	if fixed.ID != pending.ID || fixed.Status != "connected" {
		t.Fatal("could not repair missing endpoint by id")
	}
	for _, address := range []string{"one.test", "two.test"} {
		body["kubeconfig"] = strings.Replace(importFixture, "west.test", address, 1)
		body["requestId"] = uuid.NewString()
		identityRequest(t, admin, "POST", "/api/clusters/import/context", body, 201)
	}
	identityCount(t, s.auth.db, 3, `SELECT count(DISTINCT cluster_uid) FROM clusters WHERE name='west-reader'`)
	var empty any
	failed := identityRequest(t, admin, "POST", "/api/clusters/import/preview", map[string]string{"kubeconfig": importFixture + "\n---\n" + importFixture}, 400)
	if json.Unmarshal(failed.Body.Bytes(), &empty) != nil || strings.Contains(failed.Body.String(), "fixture-token") {
		t.Fatal("parser error exposed input")
	}
}
