"""DLV-04 的独立 HTTPS 服务、真实集群客户端和验收证据。由 journeys.py 调用。"""

import base64
from contextlib import ExitStack
from datetime import datetime, timezone
import hashlib
from ipaddress import ip_address
import json
from pathlib import Path
import secrets
import subprocess
import time
from urllib.parse import urlsplit
import uuid

import requests

from envtest import free_port, local_tls


RUN_LABEL = "acceptance.kubeatlas.io/journey"
MARKER = "ops.kubeatlas.io/operation"
RESOURCES = {
    "Namespace": ("v1", "namespaces"), "ConfigMap": ("v1", "configmaps"),
    "Service": ("v1", "services"), "Secret": ("v1", "secrets"), "Pod": ("v1", "pods"),
    "PersistentVolumeClaim": ("v1", "persistentvolumeclaims"), "PersistentVolume": ("v1", "persistentvolumes"),
    "Deployment": ("apps/v1", "deployments"), "ReplicaSet": ("apps/v1", "replicasets"),
    "StatefulSet": ("apps/v1", "statefulsets"), "DaemonSet": ("apps/v1", "daemonsets"),
    "Job": ("batch/v1", "jobs"), "CronJob": ("batch/v1", "cronjobs"),
    "Ingress": ("networking.k8s.io/v1", "ingresses"), "IngressClass": ("networking.k8s.io/v1", "ingressclasses"),
    "NetworkPolicy": ("networking.k8s.io/v1", "networkpolicies"), "StorageClass": ("storage.k8s.io/v1", "storageclasses"),
    "ValidatingWebhookConfiguration": ("admissionregistration.k8s.io/v1", "validatingwebhookconfigurations"),
    "ServiceAccount": ("v1", "serviceaccounts"),
    "ClusterRole": ("rbac.authorization.k8s.io/v1", "clusterroles"),
    "ClusterRoleBinding": ("rbac.authorization.k8s.io/v1", "clusterrolebindings"),
}


class CheckFailed(Exception):
    """仅携带安全的断言名称或 HTTP 方法、路径、状态码。"""


def require(ok, message):
    if not ok:
        raise CheckFailed(message)


def until(read, description, timeout=60, interval=.5):
    deadline = time.monotonic() + timeout
    while True:
        result = read()
        if result:
            return result
        if time.monotonic() >= deadline:
            raise CheckFailed(f"等待超时：{description}")
        time.sleep(interval)


def utc():
    return datetime.now(timezone.utc).isoformat(timespec="milliseconds")


class Report:
    def __init__(self, work, token, deployment, binary):
        self.path = work / "results.json"
        self.data = {
            "task": "DLV-04", "run": token, "environment": deployment, "startedAt": utc(),
            "binarySHA256": hashlib.sha256(binary.read_bytes()).hexdigest(),
            "channel": "KubeAtlas HTTPS API", "checks": [], "externalRequirements": [],
            "approvedPolicy": {"samplingSeconds": 60, "missingDataSeconds": 90, "nodePullReplicaSeconds": 300,
                               "restartWindowSeconds": 300, "restartIncrement": 3, "disconnectAndJob": "immediate",
                               "releaseRetention": "indefinite", "auditRetention": "indefinite"},
        }
        self.save()

    def save(self):
        tmp = self.path.with_suffix(".tmp")
        tmp.write_text(json.dumps(self.data, ensure_ascii=False, indent=2), encoding="utf-8")
        tmp.replace(self.path)

    def run(self, case, action):
        record = {"case": case, "startedAt": utc()}
        try:
            record["evidence"] = action()
            record["outcome"] = "passed"
        except Exception as exc:
            record["outcome"] = "failed"
            record["error"] = str(exc) if isinstance(exc, CheckFailed) else type(exc).__name__
            raise
        finally:
            record["endedAt"] = utc()
            self.data["checks"].append(record)
            self.save()
            print(case, record["outcome"], flush=True)


def session():
    http = requests.Session()
    http.trust_env = False
    return http


def request(http, method, base, path, expected=(200,), **kwargs):
    # 查询参数可能带 UID，认证资料只存在 HTTPS 头、正文及本次文件中。
    try:
        response = http.request(method, base + path, timeout=kwargs.pop("timeout", (4, 20)),
                                allow_redirects=False, **kwargs)
    except requests.RequestException as exc:
        raise CheckFailed(f"{method} {path}: {type(exc).__name__}") from None
    if response.status_code not in expected:
        raise CheckFailed(f"{method} {path}: HTTP {response.status_code}, expected {expected}")
    return response


def resource_path(kind, namespace=None, name=None):
    version, plural = RESOURCES[kind]
    root = "/api/v1" if version == "v1" else "/apis/" + version
    if namespace:
        root += "/namespaces/" + namespace
    return root + "/" + plural + ("/" + name if name else "")


def object_for(kind, name, token, namespace=None, **fields):
    meta = {"name": name, "labels": {RUN_LABEL: token}}
    if namespace:
        meta["namespace"] = namespace
    return {"apiVersion": RESOURCES[kind][0], "kind": kind, "metadata": meta, **fields}


class Plane:
    def __init__(self, descriptor, manifest_dir, work, number, expected_mode, token):
        cfg_path = (manifest_dir / descriptor["kubeconfig"]).resolve()
        text = cfg_path.read_text(encoding="utf-8-sig")
        try:
            cfg = json.loads(text)
        except json.JSONDecodeError:
            import yaml
            cfg = yaml.safe_load(text)
        current = cfg["current-context"]
        context = next(x["context"] for x in cfg["contexts"] if x["name"] == current)
        cluster = next(x["cluster"] for x in cfg["clusters"] if x["name"] == context["cluster"])
        user = next(x["user"] for x in cfg["users"] if x["name"] == context["user"])
        self.endpoint = cluster["server"].rstrip("/")
        uri = urlsplit(self.endpoint)
        require(uri.scheme == "https" and not uri.username and not uri.password and uri.path == ""
                and not uri.query and not uri.fragment, "集群 HTTPS 地址无效")
        addr = ip_address("127.0.0.1" if uri.hostname == "localhost" else uri.hostname)
        require(addr.is_loopback or (expected_mode != "envtest" and addr.is_private),
                "目标地址超出本次隔离测试网段")
        self.cid = str(addr) + ("/32" if addr.version == 4 else "/128")
        self.name = f"journey-{number}"
        self.uid = descriptor["kubeSystemUID"]
        self.token = token
        self.mode = expected_mode
        self.namespaces = {}
        self.global_objects = {}
        self.id = None
        directory = work / self.name
        directory.mkdir(mode=0o700)
        self.http = session()

        def pem(source, field, filename):
            if field + "-data" in source:
                data = base64.b64decode(source[field + "-data"], validate=True)
            else:
                data = (cfg_path.parent / source[field]).read_bytes()
            dst = directory / filename
            dst.write_bytes(data)
            return dst

        ca = pem(cluster, "certificate-authority", "ca.pem")
        self.http.verify = str(ca)
        self.auth = {"ca": ca.read_text(encoding="ascii")}
        if user.get("token"):
            self.auth["token"] = user["token"]
            self.http.headers["Authorization"] = "Bearer " + user["token"]
        else:
            cert = pem(user, "client-certificate", "client.pem")
            key = pem(user, "client-key", "client.key")
            self.http.cert = (str(cert), str(key))
            self.auth.update(clientCert=cert.read_text(encoding="ascii"), clientKey=key.read_text(encoding="ascii"))
        require(self.uid and self.get("/api/v1/namespaces/kube-system")["metadata"]["uid"] == self.uid,
                "kube-system UID 与专用清单不一致")
        self.version = self.get("/version")["gitVersion"]
        require(self.version.startswith("v1.37."), "目标不在约定的 Kubernetes v1.37.x 系列")
        self.nodes = self.get("/api/v1/nodes")["items"]
        require(bool(self.nodes) == (self.mode != "envtest"), "目标节点数与所选验收模式不符")

    def get(self, path, **kwargs):
        return request(self.http, "GET", self.endpoint, path, **kwargs).json()

    def obj(self, kind, ns, name):
        return self.get(resource_path(kind, ns, name))

    def create(self, obj):
        meta = obj["metadata"]
        value = request(self.http, "POST", self.endpoint, resource_path(obj["kind"], meta.get("namespace")),
                        (201,), json=obj).json()
        if obj["kind"] == "Namespace":
            self.namespaces[meta["name"]] = value["metadata"]["uid"]
        elif not meta.get("namespace"):
            self.global_objects[(obj["kind"], meta["name"])] = value["metadata"]["uid"]
        return value

    def remember(self, kind, name):
        obj = self.obj(kind, None, name)
        require(obj["metadata"]["labels"].get(RUN_LABEL) == self.token, "集群级资源缺少本轮归属")
        self.global_objects[kind, name] = obj["metadata"]["uid"]

    def remove(self, kind, ns, name, uid):
        path = resource_path(kind, ns, name)
        reply = request(self.http, "DELETE", self.endpoint, path, (200, 202, 404),
                        json={"apiVersion": "v1", "kind": "DeleteOptions", "preconditions": {"uid": uid}})
        if reply.status_code == 404:
            return
        # 无控制器的 etcd 夹具没有 PV/PVC protection controller；仅完成未绑定、本轮对象的清理。
        if self.mode == "envtest" and kind in ("PersistentVolume", "PersistentVolumeClaim"):
            remaining = request(self.http, "GET", self.endpoint, path, (200, 404))
            if remaining.status_code == 200:
                obj = remaining.json()
                meta = obj["metadata"]
                expected = "kubernetes.io/" + ("pv-protection" if kind == "PersistentVolume" else "pvc-protection")
                require(meta["uid"] == uid and meta.get("labels", {}).get(RUN_LABEL) == self.token and
                        meta.get("deletionTimestamp") and meta.get("finalizers") == [expected] and
                        not obj.get("spec", {}).get("claimRef") and not obj.get("spec", {}).get("volumeName"),
                        "卷仍有其他引用或清理条件，保留现场")
                patch = [{"op": "test", "path": "/metadata/uid", "value": uid},
                         {"op": "test", "path": "/metadata/resourceVersion", "value": meta["resourceVersion"]},
                         {"op": "remove", "path": "/metadata/finalizers"}]
                request(self.http, "PATCH", self.endpoint, path, (200,), json=patch,
                        headers={"Content-Type": "application/json-patch+json"})

    def cleanup(self):
        for (kind, name), uid in list(self.global_objects.items()):
            self.remove(kind, None, name, uid)
            require(request(self.http, "GET", self.endpoint, resource_path(kind, None, name),
                            (200, 404)).status_code == 404, "集群级临时资源仍存在")
        for ns, uid in self.namespaces.items():
            namespace = self.obj("Namespace", None, ns)
            require(namespace["metadata"]["uid"] == uid and namespace["metadata"]["labels"].get(RUN_LABEL) == self.token,
                    "命名空间归属变化，停止清理")
            if self.mode == "envtest":
                for kind in ("Deployment", "StatefulSet", "DaemonSet", "Job", "CronJob", "ReplicaSet", "Ingress",
                             "NetworkPolicy", "Service", "PersistentVolumeClaim", "Secret", "ConfigMap"):
                    for obj in self.get(resource_path(kind, ns))["items"]:
                        self.remove(kind, ns, obj["metadata"]["name"], obj["metadata"]["uid"])
            self.remove("Namespace", None, ns, uid)
            if self.mode == "envtest":
                remaining = request(self.http, "GET", self.endpoint, resource_path("Namespace", None, ns), (200, 404))
                if remaining.status_code == 200:
                    final = remaining.json()
                    require(final["metadata"]["uid"] == uid and final["metadata"].get("deletionTimestamp") and
                            final["spec"].get("finalizers") == ["kubernetes"], "命名空间 finalizer 条件变化")
                    final["spec"]["finalizers"] = []
                    request(self.http, "PUT", self.endpoint, resource_path("Namespace", None, ns) + "/finalize",
                            (200,), json=final)
            until(lambda: request(self.http, "GET", self.endpoint, resource_path("Namespace", None, ns),
                                  (200, 404)).status_code == 404, "本轮命名空间删除", 120)
        return {"namespacesRemoved": len(self.namespaces), "clusterObjectsRemoved": len(self.global_objects)}


def cleanup_runtime(planes, save=None, timeout=180):
    pending = []
    for plane in planes:
        owned = [("Namespace", name, uid) for name, uid in plane.namespaces.items()]
        owned += [(kind, name, uid) for (kind, name), uid in plane.global_objects.items()]
        for kind, name, uid in owned:
            path = resource_path(kind, None, name)
            reply = request(plane.http, "GET", plane.endpoint, path, (200, 404))
            if reply.status_code == 404:
                continue
            meta = reply.json()["metadata"]
            require(meta["uid"] == uid and meta.get("labels", {}).get(RUN_LABEL) == plane.token,
                    "清理前的 UID 或本轮归属标签已变化")
            plane.remove(kind, None, name, uid)
            pending.append((plane, kind, name, uid))

    def remaining():
        notes = []
        for plane, kind, name, uid in pending[:]:
            response = request(plane.http, "GET", plane.endpoint, resource_path(kind, None, name), (200, 404))
            if response.status_code == 404:
                pending.remove((plane, kind, name, uid))
                continue
            obj = response.json()
            require(obj["metadata"]["uid"] == uid, "清理期间出现同名替换对象")
            item = {"kubeSystemUID": plane.uid, "kind": kind, "name": name, "uid": uid}
            if kind == "Namespace":
                failed = [c for c in obj.get("status", {}).get("conditions", []) if c["status"] == "True"]
                item["conditions"] = [c["type"] for c in failed]
                if any("metrics.k8s.io" in c.get("message", "") for c in failed):
                    item["unavailableAPIGroup"] = "metrics.k8s.io"
            notes.append(item)
        if save:
            save(notes)
        return not pending
    until(remaining, "全部本轮命名空间和集群级资源由 Kubernetes 完成删除", timeout, 5)
    return {"namespaces": sum(len(p.namespaces) for p in planes),
            "clusterObjects": sum(len(p.global_objects) for p in planes), "remaining": []}


class Platform:
    def __init__(self, directory, binary, planes):
        self.directory = directory
        self.binary = binary
        self.process = None
        directory.mkdir(mode=0o700)
        local_tls(directory)
        private = directory / "private"
        flags = getattr(subprocess, "CREATE_NO_WINDOW", 0)
        setup = subprocess.run([str(binary), "-init-secrets", str(private)], stdin=subprocess.DEVNULL,
                               stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, creationflags=flags)
        require(setup.returncode == 0, "无法生成独立实例的秘密文件")
        self.bootstrap = private / "bootstrap.token"
        self.ca = str(directory / "ca.pem")
        endpoint = "127.0.0.1:" + str(free_port())
        self.origin = "https://" + endpoint
        self.args = [str(binary), "-listen", endpoint, "-tls-cert", str(directory / "tls.pem"), "-tls-key",
                     str(directory / "tls.key"), "-master-key-file", str(private / "master.key"),
                     "-bootstrap-token-file", str(self.bootstrap), "-data-dir", str(directory / "data"),
                     "-cluster-cidrs", ",".join(sorted({p.cid for p in planes})), "-release-retention", "0", "-audit-retention", "0"]

    def start(self):
        with (self.directory / "process.log").open("ab") as log:
            self.process = subprocess.Popen(self.args, cwd=self.directory, stdin=subprocess.DEVNULL, stdout=log,
                                            stderr=subprocess.STDOUT, creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0))
        with session() as http:
            http.verify = self.ca
            def ready():
                require(self.process.poll() is None, "独立平台实例启动失败")
                try:
                    return http.get(self.origin + "/api/status", timeout=1, allow_redirects=False).status_code == 200
                except requests.RequestException:
                    return False
            until(ready, "独立平台 HTTPS 就绪", 30)

    def stop(self):
        if self.process and self.process.poll() is None:
            self.process.kill()
            self.process.wait(timeout=15)


class User:
    def __init__(self, platform, username, password, bootstrap=False):
        self.http = session()
        self.http.verify = platform.ca
        self.origin = platform.origin
        self.name = username
        self.csrf = self.call("GET", "/api/auth/session")["csrfToken"]
        data = {"username": username, "password": password}
        if bootstrap:
            data["bootstrapToken"] = platform.bootstrap.read_text(encoding="ascii").strip()
        auth = self.call("POST", "/api/auth/" + ("bootstrap" if bootstrap else "login"), data)
        self.csrf = auth["csrfToken"]
        self.id = auth["user"]["id"]

    def raw(self, method, path, data=None, expected=(200,), **kwargs):
        headers = {"Origin": self.origin, "X-CSRF-Token": self.csrf} if method != "GET" else {}
        return request(self.http, method, self.origin, path, expected, json=data, headers=headers, **kwargs)

    def call(self, method, path, data=None, code=200, **kwargs):
        reply = self.raw(method, path, data, (code,), **kwargs)
        return reply.json() if reply.content else None


class Journey:
    def __init__(self, stack: ExitStack, args, work, token, report):
        raw = json.loads(args.ready.read_text(encoding="utf-8-sig"))
        rows = raw if isinstance(raw, list) else raw["clusters"]
        require(len(rows) == 3, "需要三套专用控制面的文件描述")
        self.planes = [Plane(row, args.ready.parent, work, i + 1, args.environment, token) for i, row in enumerate(rows)]
        require(len({p.uid for p in self.planes}) == 3, "三个目标必须对应三个独立的 kube-system UID")
        report.data["observedTopology"] = [{"version": p.version, "kubeSystemUID": p.uid,
            "nodes": [{"name": n["metadata"]["name"], "uid": n["metadata"]["uid"],
                       "ready": next((c["status"] for c in n.get("status", {}).get("conditions", [])
                                      if c["type"] == "Ready"), None)} for n in p.nodes]} for p in self.planes]
        report.save()
        for p in self.planes:
            stack.callback(p.http.close)
        self.work, self.token, self.report = work, token, report
        self.mode = args.environment
        self.platform = Platform(work / "platform", args.binary, self.planes)
        stack.callback(self.platform.stop)
        self.platform.start()
        self.admin = User(self.platform, "admin", secrets.token_urlsafe(27), bootstrap=True)
        stack.callback(self.admin.http.close)
        self.stack = stack
        self.ns = [f"{token}-{i + 1}" for i in range(3)]
        self.other_ns = f"{token}-explicit"
        self.image = "localhost/journey-fixture:v1"
        if args.runtime_file:
            self.image = json.loads(args.runtime_file.read_text(encoding="utf-8-sig"))["image"]

    def actor(self, name):
        password = secrets.token_urlsafe(27)
        self.admin.call("POST", "/api/accounts", {"username": name, "password": password}, 201)
        user = User(self.platform, name, password)
        self.stack.callback(user.http.close)
        return user

    def group(self, name):
        return self.admin.call("POST", "/api/groups", {"name": name}, 201)["id"]

    def member(self, group, actor, add=True):
        self.admin.call("PUT" if add else "DELETE", f"/api/groups/{group}/members/{actor.id}", {}, 204)

    def grant(self, group, plane, ns=None, add=True):
        body = {"scope": "namespace", "namespace": ns} if ns else {"scope": "cluster"}
        self.admin.call("PUT" if add else "DELETE", f"/api/groups/{group}/scopes/{plane.id}", body, 204)

    def plan(self, planes, documents, **extra):
        return {"requestId": str(uuid.uuid4()),
                "targets": [{"clusterId": p.id, "namespace": self.ns[self.planes.index(p)]} for p in planes],
                "documents": documents, **extra}

    def submit(self, actor, plan):
        return actor.call("POST", "/api/releases", plan, 202)

    def detail(self, actor, batch):
        return actor.call("GET", f"/api/releases/{batch}")

    def settled(self, actor, batch):
        def result():
            detail = self.detail(actor, batch)
            return detail if detail["pending"] == 0 else None
        return until(result, f"发布批次 {batch} 逐项结束", 120, .6)

    def accepted(self, actor, plan):
        reply = self.submit(actor, plan)
        require(not reply["skipped"], "预期可见批次有越权项")
        detail = self.settled(actor, reply["id"])
        failed = [(i["kind"], i["status"], i["reason"]) for i in detail["items"] if i["status"] != "submitted"]
        require(detail["total"] == detail["submitted"], f"批次 {reply['id']} 含未提交项 {failed}")
        return detail

    def cleanup(self):
        if self.mode != "envtest":
            def save(notes):
                self.report.data["cleanupPending"] = notes
                self.report.save()
            return cleanup_runtime(self.planes, save)
        return [p.cleanup() for p in self.planes]


def document(obj, form=False, targets=None):
    doc = {"yaml": json.dumps(obj), "form": form}
    if targets:
        doc["clusterIds"] = [p.id for p in targets]
    return doc
