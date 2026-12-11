"""启动独立 Kubernetes API Server 与 etcd，供真实 API 联调使用。

Python 3.9+、cryptography、requests 和已校验的 envtest 二进制。项目根目录执行
python -B deploy/acceptance/envtest.py --assets <二进制目录> --run <新目录>。
只监听回环地址，每个控制面单独存储。ready.json 列出各 kubeconfig 路径。
运行期间在本次目录创建 STOP 文件即可关闭。启动失败时关闭本次所有子进程。
本次目录中含临时凭据，应按私密文件处理。
"""

import argparse
import base64
from contextlib import ExitStack
from datetime import datetime, timedelta, timezone
from ipaddress import ip_address
import json
import os
from pathlib import Path
import secrets
import socket
import subprocess
import time

import requests
from cryptography import x509
from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import rsa
from cryptography.x509.oid import ExtendedKeyUsageOID, NameOID


def free_port():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


def key():
    return rsa.generate_private_key(public_exponent=65537, key_size=2048)


def private_bytes(k):
    return k.private_bytes(serialization.Encoding.PEM, serialization.PrivateFormat.PKCS8,
                           serialization.NoEncryption())


def local_tls(directory):
    """为本次监听地址签发服务端证书。私钥仅保存在本次测试目录。"""
    ca_key, server_key = key(), key()
    now = datetime.now(timezone.utc)
    issuer = x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, "DLV isolated test CA")])
    def builder(subject, public_key):
        return (x509.CertificateBuilder().subject_name(subject).issuer_name(issuer)
                .public_key(public_key).serial_number(x509.random_serial_number())
                .not_valid_before(now - timedelta(minutes=1)).not_valid_after(now + timedelta(days=2)))
    ca_id = x509.SubjectKeyIdentifier.from_public_key(ca_key.public_key())
    ca = (builder(issuer, ca_key.public_key()).add_extension(x509.BasicConstraints(True, 0), True)
          .add_extension(ca_id, False)
          .add_extension(x509.KeyUsage(False, False, False, False, False, True, True, None, None), True)
          .sign(ca_key, hashes.SHA256()))
    names = x509.SubjectAlternativeName([x509.IPAddress(ip_address("127.0.0.1")),
                                         x509.DNSName("localhost")])
    leaf = (builder(x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, "localhost")]),
                    server_key.public_key()).add_extension(names, False)
            .add_extension(x509.AuthorityKeyIdentifier.from_issuer_subject_key_identifier(ca_id), False)
            .add_extension(x509.SubjectKeyIdentifier.from_public_key(server_key.public_key()), False)
            .add_extension(x509.ExtendedKeyUsage([ExtendedKeyUsageOID.SERVER_AUTH]), False)
            .sign(ca_key, hashes.SHA256()))
    for filename, data in [("ca.pem", ca.public_bytes(serialization.Encoding.PEM)),
                           ("tls.pem", leaf.public_bytes(serialization.Encoding.PEM)),
                           ("tls.key", private_bytes(server_key))]:
        (directory / filename).write_bytes(data)


def spawn(stack, argv, cwd, logname):
    log = stack.enter_context((cwd / logname).open("wb"))
    proc = subprocess.Popen([str(a) for a in argv], cwd=cwd, stdin=subprocess.DEVNULL,
                            stdout=log, stderr=subprocess.STDOUT,
                            creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0))
    def stop():
        if proc.poll() is None:
            proc.terminate()
            try:
                proc.wait(10)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait()
    stack.callback(stop)
    return proc


def wait_http(proc, session, url, deadline=80):
    until = time.monotonic() + deadline
    while time.monotonic() < until and proc.poll() is None:
        try:
            response = session.get(url, timeout=2, allow_redirects=False)
            if response.status_code == 200:
                return response
        except requests.RequestException:
            pass
        time.sleep(.3)
    raise RuntimeError(f"服务未就绪（{url}，进程退出码 {proc.poll()}）")


def start_plane(stack, assets, folder, name, seed_search):
    folder.mkdir(mode=0o700)
    local_tls(folder)
    signing = key()
    (folder / "service.key").write_bytes(private_bytes(signing))
    (folder / "service.pub").write_bytes(signing.public_key().public_bytes(
        serialization.Encoding.PEM, serialization.PublicFormat.SubjectPublicKeyInfo))
    tokens = [secrets.token_urlsafe(40) for _ in range(2)]
    # 这两个身份仅由新建的回环 API 认可。它们支持对本次空 etcd 执行发布专项验证。
    (folder / "tokens.csv").write_text("".join(
        f'{t},dlv-{i},dlv-{i},"system:masters"\n' for i, t in enumerate(tokens)), encoding="ascii")
    ports = set()
    while len(ports) < 3:
        ports.add(free_port())
    client_port, peer_port, api_port = sorted(ports)
    client, peer = f"http://127.0.0.1:{client_port}", f"http://127.0.0.1:{peer_port}"
    endpoint = f"https://127.0.0.1:{api_port}"
    suffix = ".exe" if os.name == "nt" else ""
    etcd = spawn(stack, [assets / ("etcd" + suffix), "--name", name, "--data-dir", "etcd-data",
                         "--listen-client-urls", client, "--advertise-client-urls", client,
                         "--listen-peer-urls", peer, "--initial-advertise-peer-urls", peer,
                         "--initial-cluster", f"{name}={peer}"], folder, "etcd.log")
    session = stack.enter_context(requests.Session())
    session.trust_env = False
    wait_http(etcd, session, client + "/health")
    api = spawn(stack, [assets / ("kube-apiserver" + suffix), "--bind-address=127.0.0.1",
                        "--advertise-address=127.0.0.1", f"--secure-port={api_port}",
                        f"--etcd-servers={client}", "--service-cluster-ip-range=10.99.0.0/24",
                        "--endpoint-reconciler-type=none", "--cert-dir=.",
                        "--tls-cert-file=tls.pem", "--tls-private-key-file=tls.key",
                        "--service-account-issuer=https://dlv.invalid",
                        "--service-account-key-file=service.pub", "--service-account-signing-key-file=service.key",
                        "--authorization-mode=RBAC", "--anonymous-auth=false", "--token-auth-file=tokens.csv"],
                folder, "api.log")
    session.verify = str(folder / "ca.pem")
    session.headers["Authorization"] = "Bearer " + tokens[0]
    wait_http(api, session, endpoint + "/readyz")
    uid = wait_http(api, session, endpoint + "/api/v1/namespaces/kube-system").json()["metadata"]["uid"]
    version = wait_http(api, session, endpoint + "/version").json()["gitVersion"]
    ca = (folder / "ca.pem").read_text(encoding="ascii")
    cluster = {"server": endpoint, "certificate-authority-data": base64.b64encode(ca.encode()).decode()}
    cfg = {"apiVersion": "v1", "kind": "Config", "current-context": name,
           "clusters": [{"name": name, "cluster": cluster}],
           "contexts": [{"name": name, "context": {"cluster": name, "user": name}}],
           "users": [{"name": name, "user": {"token": tokens[0]}}]}
    (folder / "kubeconfig.json").write_text(json.dumps(cfg), encoding="utf-8")
    (folder / "fixture.json").write_text(json.dumps(
        {"endpoint": endpoint, "ca": ca, "token": tokens[0], "secondToken": tokens[1]}), encoding="utf-8")
    if seed_search:
        ns = "dlv-capacity"
        labels = {"app": "orders-api"}
        objects = [
            ("/api/v1/namespaces", {"apiVersion": "v1", "kind": "Namespace", "metadata": {"name": ns}}),
            (f"/apis/apps/v1/namespaces/{ns}/deployments",
             {"apiVersion": "apps/v1", "kind": "Deployment", "metadata": {"name": "orders-api"},
              "spec": {"replicas": 1, "selector": {"matchLabels": labels}, "template": {
                  "metadata": {"labels": labels}, "spec": {"containers": [
                      {"name": "orders", "image": "registry.k8s.io/pause:3.10"}]}}}})]
        for path, obj in objects:
            response = session.post(endpoint + path, json=obj, timeout=10, allow_redirects=False)
            if response.status_code != 201:
                raise RuntimeError(f"{obj['kind']} 创建返回 HTTP {response.status_code}")
    return {"name": name, "version": version, "kubeSystemUID": uid, "endpoint": endpoint,
            "kubeconfig": str(folder / "kubeconfig.json"), "fixture": str(folder / "fixture.json"),
            "etcdPid": etcd.pid, "apiPid": api.pid}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--assets", type=Path, required=True)
    parser.add_argument("--run", type=Path, required=True)
    parser.add_argument("--count", type=int, choices=range(1, 4), default=3)
    parser.add_argument("--seed-search", action="store_true", help="在各新控制面创建隔离命名空间与可搜索的 Deployment")
    args = parser.parse_args()
    assets, run = args.assets.resolve(), args.run.resolve()
    for binary in ("etcd", "kube-apiserver"):
        if not (assets / (binary + (".exe" if os.name == "nt" else ""))).is_file():
            parser.error(f"缺少 {binary}")
    run.mkdir(mode=0o700, parents=True, exist_ok=False)
    with ExitStack() as stack:
        planes = []
        for number in range(1, args.count + 1):
            name = f"dlv-{number}"
            planes.append(start_plane(stack, assets, run / name, name, args.seed_search))
        (run / "ready.json").write_text(json.dumps(planes, indent=2), encoding="utf-8")
        if args.seed_search:
            inventory = {"clusters": [{"kubeconfig": p["kubeconfig"], "nonProduction": True,
                                       "businessNamespaces": ["dlv-capacity"]} for p in planes]}
            (run / "inventory.json").write_text(json.dumps(inventory, indent=2), encoding="utf-8")
        print(run / "ready.json", flush=True)
        while not (run / "STOP").exists():
            time.sleep(1)


if __name__ == "__main__":
    main()
