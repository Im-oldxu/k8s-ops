"""DLV-05 容量实测，在全新平台数据目录创建五个测试成员，向显式指定的非生产集群发起只读巡检。

需 Python 3.9+、requests、psutil、cryptography、当前平台二进制及 kubectl。
python -B deploy/acceptance/capacity.py --help 查看入口与参数。
输出目录必须为新目录。失败保留已取得的脱敏观测，退出前关闭本次平台。
--docker-image 在同一 Linux Docker 主机使用已缓存的镜像和独立匿名数据卷。
"""

import argparse
import base64
from contextlib import ExitStack, closing
from datetime import datetime, timezone
import hashlib
import ipaddress
import json
import os
from pathlib import Path
import platform
import re
import secrets
import socket
import subprocess
import sys
import tempfile
import threading
import time
from urllib.parse import urlsplit

import psutil
import requests

from envtest import free_port, local_tls, spawn
from workload import measure, sqlite3, walk_path


def require(ok, message):
    if not ok:
        raise RuntimeError(message)


def utc():
    return datetime.now(timezone.utc).isoformat()


def checked(cmd):
    p = subprocess.run([str(part) for part in cmd], capture_output=True, timeout=60)
    if p.returncode:
        # kubectl 配置与 Docker 诊断可能包含凭据，只返回操作名与退出码。
        raise RuntimeError(f"{Path(cmd[0]).name} {cmd[1]} 返回 {p.returncode}")
    return p.stdout


def digest(path):
    h = hashlib.sha256()
    with path.open("rb") as stream:
        for block in iter(lambda: stream.read(1024 * 1024), b""):
            h.update(block)
    return h.hexdigest()


def dump(path, obj):
    tmp = path.with_suffix(".tmp")
    tmp.write_text(json.dumps(obj, ensure_ascii=False, indent=2), encoding="utf-8")
    tmp.replace(path)


def session(stack, ca):
    conn = stack.enter_context(requests.Session())
    conn.verify = str(ca)
    conn.trust_env = False
    return conn


def load_targets(stack, inventory, kubectl, private):
    targets = []
    for i, spec in enumerate(json.loads(inventory.read_text(encoding="utf-8-sig"))["clusters"]):
        require(spec.get("nonProduction") is True, "清单中的每个目标须明确属于此次非生产验证")
        namespaces = spec["businessNamespaces"]
        require(isinstance(namespaces, list) and namespaces and len(set(namespaces)) == len(namespaces)
                and all(isinstance(ns, str) and len(ns) <= 63 and
                        re.fullmatch(r"[a-z0-9](?:[-a-z0-9]*[a-z0-9])?", ns) for ns in namespaces),
                "需要明确列出本次业务命名空间")
        config = (inventory.parent / spec["kubeconfig"]).resolve(strict=True)
        # config view 只解析指定文件。将认证限制为内嵌材料，禁止执行认证插件或追读其他凭据文件。
        args = [kubectl, "config", "view", "--raw", "--minify", "--kubeconfig", config, "-o", "json"]
        if spec.get("context"):
            args += ["--context", spec["context"]]
        kube = json.loads(checked(args))
        cluster, user = kube["clusters"][0]["cluster"], kube["users"][0]["user"]
        endpoint = cluster["server"].rstrip("/")
        url = urlsplit(endpoint)
        require(url.scheme == "https" and url.hostname and not any(
            (url.username, url.password, url.query, url.fragment, url.path)), "需要独立 HTTPS API 地址")
        require(not cluster.get("insecure-skip-tls-verify") and "certificate-authority-data" in cluster,
                "每个测试目标需要内嵌 CA")
        ca = base64.b64decode(cluster["certificate-authority-data"], validate=True).decode("ascii")
        ca_file = private / f"cluster-{i}.pem"
        ca_file.write_text(ca, encoding="ascii")
        conn = session(stack, ca_file)
        register = {"name": f"dlv-target-{i+1}", "endpoint": endpoint, "ca": ca}
        if user.get("token"):
            require(set(user) == {"token"}, "每个目标只使用一种内嵌认证方式")
            register["token"] = user["token"]
            conn.headers["Authorization"] = "Bearer " + user["token"]
        else:
            require(set(user) == {"client-certificate-data", "client-key-data"}, "需要内嵌证书与私钥")
            certpaths = []
            for src, field in [("client-certificate-data", "clientCert"), ("client-key-data", "clientKey")]:
                register[field] = base64.b64decode(user[src], validate=True).decode("ascii")
                pem = private / f"cluster-{i}-{field}.pem"
                pem.write_text(register[field], encoding="ascii")
                certpaths.append(str(pem))
            conn.cert = tuple(certpaths)
        targets.append((register, conn, namespaces))
    require(targets, "没有可测目标")
    return targets


def topology(target):
    register, conn, namespaces = target
    def get(path):
        r = conn.get(register["endpoint"] + path, timeout=12, allow_redirects=False)
        require(r.status_code == 200, f"{register['name']} {path} HTTP {r.status_code}")
        return r.json()
    def items(path):
        # Kubernetes 返回的分页续标只交回同一 API。不得将第一页的数量当成集群总数。
        result, cursor = [], ""
        while True:
            r = conn.get(register["endpoint"] + path, params={"limit": 250, "continue": cursor},
                         timeout=12, allow_redirects=False)
            require(r.status_code == 200, f"{register['name']} {path} HTTP {r.status_code}")
            page = r.json()
            result.extend(page["items"])
            cursor = page["metadata"].get("continue", "")
            if not cursor:
                return result
    nodes = items("/api/v1/nodes")
    pods = [pod for ns in namespaces for pod in items(f"/api/v1/namespaces/{ns}/pods")]
    def ready(obj):
        return any(c["type"] == "Ready" and c["status"] == "True" for c in obj["status"].get("conditions", []))
    row = {"name": register["name"], "kubeSystemUID": get("/api/v1/namespaces/kube-system")["metadata"]["uid"],
           "version": get("/version")["gitVersion"], "nodes": len(nodes), "readyNodes": sum(map(ready, nodes)),
           "nodeIdentities": [{"name": n["metadata"]["name"], "uid": n["metadata"]["uid"]} for n in nodes],
           "businessNamespaces": namespaces, "businessPods": len(pods),
           "runningBusinessPods": sum(p.get("status", {}).get("phase") == "Running" for p in pods),
           "readyBusinessPods": sum(map(ready, pods)), "businessPodsWithFreshMetrics": 0,
           "metricsVersion": None, "metricsServerImages": [], "nodeMetricSamples": 0, "podMetricSamples": 0}
    pod_specs = {(p["metadata"]["namespace"], p["metadata"]["name"]): p for p in pods}
    node_names = {n["metadata"]["name"] for n in nodes}
    def has_usage(usage):
        return all(isinstance(usage.get(key), str) and usage[key] for key in ("cpu", "memory"))
    metrics = next((g for g in get("/apis")["groups"] if g["name"] == "metrics.k8s.io"), None)
    if metrics:
        version = metrics["preferredVersion"]["version"]
        row["metricsVersion"] = version
        try:
            svc = get(f"/apis/apiregistration.k8s.io/v1/apiservices/{version}.metrics.k8s.io")["spec"]["service"]
            selector = get(f"/api/v1/namespaces/{svc['namespace']}/services/{svc['name']}")["spec"]["selector"]
            for pod in items(f"/api/v1/namespaces/{svc['namespace']}/pods"):
                if selector and ready(pod) and all(pod["metadata"].get("labels", {}).get(k) == v for k, v in selector.items()):
                    row["metricsServerImages"] += [c["image"] for c in pod["spec"]["containers"]
                                                   if re.search(r"(?:^|/)(?:mirrored-)?metrics-server[:@]", c["image"])]
            for resource, key in (("nodes", "nodeMetricSamples"), ("pods", "podMetricSamples")):
                sampled = get(f"/apis/metrics.k8s.io/{version}/{resource}")["items"]
                fresh = [v for v in sampled if 0 <= (datetime.now(timezone.utc) -
                         datetime.fromisoformat(v["timestamp"].replace("Z", "+00:00"))).total_seconds() <= 90]
                row[key] = len(fresh)
                if fresh:
                    row[key + "SourceRange"] = [min(v["timestamp"] for v in fresh), max(v["timestamp"] for v in fresh)]
                if resource == "nodes":
                    row["nodeUsage"] = {v["metadata"]["name"]: {"at": v["timestamp"], **v["usage"]}
                                        for v in fresh if v["metadata"]["name"] in node_names and has_usage(v["usage"])}
                    row[key] = len(row["nodeUsage"])
                else:
                    measured = {}
                    for v in fresh:
                        identity = (v["metadata"]["namespace"], v["metadata"]["name"])
                        pod = pod_specs.get(identity)
                        if pod is None:
                            continue
                        usage = {c["name"]: c["usage"] for c in v["containers"] if has_usage(c["usage"])}
                        if all(c["name"] in usage for c in pod["spec"]["containers"]):
                            measured["/".join(identity)] = {"uid": pod["metadata"]["uid"], "at": v["timestamp"],
                                                            "containers": usage}
                    row["businessPodUsage"] = measured
                    row["businessPodsWithFreshMetrics"] = len(measured)
        except (RuntimeError, KeyError, ValueError) as exc:
            row["metricsEvidenceError"] = str(exc)
    return row


def matches_topology(rows):
    return (len(rows) == 3 and len({r["kubeSystemUID"] for r in rows}) == 3
            and all(re.match(r"^v1\.37\.", r["version"]) for r in rows)
            and sorted(r["nodes"] for r in rows) == [1, 1, 2] and sum(r["readyNodes"] for r in rows) == 4
            and all(r["metricsServerImages"] and r["nodeMetricSamples"] == r["nodes"]
                    and r["businessPods"] == r["runningBusinessPods"] == r["readyBusinessPods"]
                    == r["businessPodsWithFreshMetrics"] == 10 for r in rows))


class Platform:
    def __init__(self, stack, origin, ca):
        self.conn, self.origin = session(stack, ca), origin
        self.csrf = None

    def call(self, route, method="GET", body=None, params=None):
        headers = {} if method == "GET" else {"Origin": self.origin, "X-CSRF-Token": self.csrf}
        res = self.conn.request(method, self.origin + route, headers=headers, json=body, params=params,
                                timeout=12, allow_redirects=False)
        require(200 <= res.status_code < 300, f"{method} {route} HTTP {res.status_code}")
        return res.json() if res.content else None

    def enter(self, username, password, bootstrap=None):
        self.csrf = self.call("/api/auth/session")["csrfToken"]
        body = {"username": username, "password": password}
        if bootstrap:
            body["bootstrapToken"] = bootstrap
        info = self.call("/api/auth/" + ("bootstrap" if bootstrap else "login"), "POST", body)
        self.csrf = info["csrfToken"]
        return info["user"]


def start_platform(stack, args, inputs, targets):
    local_tls(inputs)
    for name in ("master.key", "bootstrap.token"):
        (inputs / name).write_bytes(base64.b64encode(secrets.token_bytes(32)))
    port = free_port()
    networks = set()
    for register, _, _ in targets:
        for info in socket.getaddrinfo(urlsplit(register["endpoint"]).hostname, None, type=socket.SOCK_STREAM):
            ip = ipaddress.ip_address(info[4][0])
            networks.add(f"{ip}/{ip.max_prefixlen}")
    inside = Path("/dlv-input") if args.docker_image else inputs
    dbdir = Path("/dlv-data") if args.docker_image else inputs / "data"
    flags = ["-listen", f"127.0.0.1:{port}", "-data-dir", str(dbdir), "-tls-cert", str(inside / "tls.pem"),
             "-tls-key", str(inside / "tls.key"), "-master-key-file", str(inside / "master.key"),
             "-bootstrap-token-file", str(inside / "bootstrap.token"), "-cluster-cidrs", ",".join(sorted(networks))]
    facts = {"hostSystem": platform.platform(), "hostLogicalCPUs": psutil.cpu_count(),
             "hostMemoryBytes": psutil.virtual_memory().total, "binarySha256": digest(args.binary)}
    cgroup = None
    if args.docker_image:
        require(sys.platform == "linux", "请在 Docker 运行所在 Linux 主机测量其进程和 cgroup")
        image = json.loads(checked(["docker", "image", "inspect", args.docker_image]))[0]
        options = ["docker", "create", "--network=host", "--cpus=2", "--memory=4g", "--memory-swap=4g",
                   "--mount", "type=volume,dst=/dlv-data"]
        for name in ("tls.pem", "tls.key", "master.key", "bootstrap.token"):
            options.extend(["--mount", f"type=bind,src={inputs / name},dst=/dlv-input/{name},readonly"])
        if args.packaged:
            require(image["Config"]["Entrypoint"] == ["/kubeatlas"], "镜像入口须为 /kubeatlas")
        else:
            options.extend(["--mount", f"type=bind,src={args.binary},dst=/dlv-platform,readonly", "--entrypoint=/dlv-platform"])
        cid = checked([*options, image["Id"], *flags]).decode().strip()
        # 只清理本次 create 返回的容器 ID 及它自己的匿名卷。
        stack.callback(checked, ["docker", "rm", "-f", "-v", cid])
        prepared = json.loads(checked(["docker", "inspect", cid]))[0]
        volume = next(m for m in prepared["Mounts"] if m["Destination"] == "/dlv-data")
        require(volume["Type"] == "volume" and volume["Driver"] == "local", "需要本次创建的本地卷")
        dbdir = Path(volume["Source"])
        if args.packaged:
            identity = image["Config"].get("User", "")
            if identity:
                require(re.fullmatch(r"\d+:\d+", identity), "运行镜像需可核实的数字 UID、GID")
                require(not any(dbdir.iterdir()), "需要空白的本次 Docker 卷")
                os.chown(dbdir, *map(int, identity.split(":")))
        checked(["docker", "start", cid])
        live = json.loads(checked(["docker", "inspect", cid]))[0]
        pid = live["State"]["Pid"]
        require(pid > 0, "本次容器中的平台未正常启动")
        proc = psutil.Process(pid)
        require(digest(Path(f"/proc/{pid}/exe")) == facts["binarySha256"], "实际运行的程序与指定二进制哈希不符")
        membership = Path(f"/proc/{pid}/cgroup").read_text().splitlines()
        relative = next(line[3:] for line in membership if line.startswith("0::"))
        cgroup = Path("/sys/fs/cgroup") / relative.lstrip("/")
        quota, period = (cgroup / "cpu.max").read_text().split()
        facts.update({"management": "linux-docker-cgroup-v2", "containerId": cid, "baseImageId": image["Id"],
                      "cpuQuotaCores": int(quota) / int(period), "memoryLimitBytes": int((cgroup / "memory.max").read_text()),
                      "sqliteVolume": "fresh anonymous local Docker volume", "volumeDriver": volume["Driver"],
                      "packagedEntrypoint": args.packaged, "imageRepoDigests": image["RepoDigests"],
                      "imageUser": image["Config"].get("User"), "binaryVerifiedFromPID": True,
                      "imageSourceSHA256": (image["Config"].get("Labels") or {}).get("io.kubeatlas.source.sha256")})
    else:
        child = spawn(stack, [args.binary, *flags], inputs, "platform.log")
        proc = psutil.Process(child.pid)
        facts["management"] = "native-process"
    return f"https://127.0.0.1:{port}", dbdir / "kubeatlas.db", proc, cgroup, facts


def execute(args, report):
    require(sqlite3.sqlite_version_info >= (3, 37),
            "采样驱动需 SQLite 3.37+ 以读取 STRICT 表，可在虚拟环境安装 pysqlite3-binary")
    report["probeSQLiteVersion"] = sqlite3.sqlite_version
    with ExitStack() as stack:
        private = Path(stack.enter_context(tempfile.TemporaryDirectory(dir=args.out)))
        targets = load_targets(stack, args.inventory, args.kubectl, private)
        deadline = time.monotonic() + args.wait_ready
        while True:
            report["topologyBefore"] = [topology(t) for t in targets]
            dump(args.out / "latest-topology.json", {"at": utc(), "clusters": report["topologyBefore"]})
            if not args.wait_ready or matches_topology(report["topologyBefore"]):
                break
            require(time.monotonic() < deadline, "等待四个就绪节点、三十个运行中业务 Pod 和三套有效 Metrics 超时")
            time.sleep(min(15, max(0, deadline - time.monotonic())))
        require(len({t["kubeSystemUID"] for t in report["topologyBefore"]}) == len(targets), "同一集群被重复登记")
        origin, db, proc, cgroup, facts = start_platform(stack, args, private, targets)
        report["management"] = facts
        admin = Platform(stack, origin, private / "ca.pem")
        deadline = time.monotonic() + 45
        while True:
            try:
                initialized = admin.call("/api/status")["initializedAt"]
                break
            except requests.ConnectionError:
                require(proc.is_running() and time.monotonic() < deadline, "本次平台 HTTPS 未就绪")
                time.sleep(.25)
        # 绑定所采样的 PID、监听入口与初次创建的数据库，防止误测其他实例。
        with closing(sqlite3.connect(db.as_uri() + "?mode=ro", uri=True)) as ro:
            require(ro.execute("SELECT initialized_at FROM platform_instance").fetchone()[0] == initialized,
                    "HTTPS 与 SQLite 的平台初始化标识不同")
        admin.enter("dlv-admin", secrets.token_urlsafe(24), (private / "bootstrap.token").read_text())
        group = admin.call("/api/groups", "POST", {"name": "DLV capacity"})["id"]
        cluster_ids = []
        for target, before in zip(targets, report["topologyBefore"]):
            cluster = admin.call("/api/clusters", "POST", target[0])
            require(cluster["status"] == "connected", f"{before['name']} 未能接入本次平台")
            before["platformVersion"], before["platformMetricsVersion"] = cluster["version"], cluster["metricsVersion"]
            with closing(sqlite3.connect(db.as_uri() + "?mode=ro", uri=True)) as ro:
                uid = ro.execute("SELECT cluster_uid FROM clusters WHERE id=?", (cluster["id"],)).fetchone()[0]
                require(uid == before["kubeSystemUID"], "直读 Kubernetes 与平台登记的身份不一致")
            cluster_ids.append(cluster["id"])
            for ns in target[2]:
                admin.call(f"/api/groups/{group}/scopes/{cluster['id']}", "PUT", {"scope": "namespace", "namespace": ns})
        clients, accounts = [], []
        for i in range(5):
            name, pw = f"dlv-reader-{i+1}", secrets.token_urlsafe(24)
            acc = admin.call("/api/accounts", "POST", {"username": name, "password": pw})["id"]
            admin.call(f"/api/groups/{group}/members/{acc}", "PUT", {})
            client = Platform(stack, origin, private / "ca.pem")
            require(client.enter(name, pw)["id"] == acc, "登录身份不一致")
            scopes = client.call("/api/me/scopes")["clusters"]
            require({r["clusterId"] for r in scopes} == set(cluster_ids), "五个测试用户须覆盖本次搜索范围")
            clients.append(client)
            accounts.append(acc)
        cookie_name = "__Host-kubeatlas-session"
        require(len(set(accounts)) == 5 and len({c.conn.cookies[cookie_name] for c in clients}) == 5,
                "需要五个不同成员与五个独立服务端登录会话")
        deadline = time.monotonic() + 90
        while True:
            search = clients[0].call("/api/diagnostics/search", params={"q": args.query})
            if search["total"] > 0 and not search["issues"]:
                break
            require(time.monotonic() < deadline, "在已授权且完成同步的范围内未找到指定应用")
            time.sleep(.5)
        report["accounts"] = accounts
        report["diagnosticPath"] = walk_path(clients[0], args.query)
        report["topologyAtLoadStart"] = [topology(t) for t in targets]
        checkpoints = []
        stopped = threading.Event()
        def observe():
            due = time.monotonic() + 15
            while not stopped.wait(max(0, due - time.monotonic())):
                try:
                    checkpoints.append({"at": utc(), "clusters": [topology(t) for t in targets]})
                except Exception as exc:
                    checkpoints.append({"at": utc(), "error": type(exc).__name__})
                due += 15
                if due < time.monotonic():
                    due = time.monotonic() + 15
        observer = threading.Thread(target=observe)
        observer.start()
        try:
            report["loadStartedAt"] = utc()
            dump(args.out / "load-start.json", {"at": report["loadStartedAt"], "management": facts,
                                                "topology": report["topologyAtLoadStart"], "accounts": accounts})
            report["load"] = measure(clients, accounts, proc, cgroup, db, args)
            report["loadFinishedAt"] = utc()
        finally:
            stopped.set()
            observer.join()
        report["topologyDuringLoad"] = checkpoints
        report["topologyAfter"] = [topology(t) for t in targets]
        report["platformMetricPoints"] = {}
        for cid in cluster_ids:
            series = clients[0].call("/api/inspection/metrics", params={"clusterId": cid, "kind": "Pod"})
            report["platformMetricPoints"][str(cid)] = {key: len(series[key]["points"]) for key in ("cpu", "memory")}
        for client, acc in zip(clients, accounts):
            require(client.call("/api/auth/session")["user"]["id"] == acc, "采样末尾的登录会话已变化")
        load = report["load"]
        gates = {"topologyAtStart": matches_topology(report["topologyAtLoadStart"]), "topologyAtEnd": matches_topology(report["topologyAfter"]),
                 "topologyDuringLoad": bool(checkpoints) and all("clusters" in p and matches_topology(p["clusters"]) for p in checkpoints),
                 "platformMetricsForAllClusters": all(r["platformMetricsVersion"] for r in report["topologyBefore"])
                 and all(min(points.values()) > 0 for points in report["platformMetricPoints"].values()),
                 "fiveOverlappingAuthorizedSearches": load["maxOverlappingSuccessfulSessions"] == 5,
                 "successfulWorkload": load["failedRequests"] == 0,
                 "sqliteWriteP95Measured": load["writeLockP95Ms"] is not None,
                 "concurrentDatabaseWritesObserved": load["dataVersionChangesObserved"] > 0,
                 "cpuBudget": load["cpuP95Cores"] <= .5, "memoryBudget": load["peakMemoryBytes"] <= 512*1024**2,
                 "managementProfile": (facts.get("cpuQuotaCores") == 2 and facts.get("memoryLimitBytes") == 4*1024**3)
                 or (facts["hostLogicalCPUs"] == 2 and facts["hostMemoryBytes"] == 4*1024**3)}
        report["measurementGates"] = gates
        report["capacityNumericVerdict"] = ("meets-measured-conditions" if all(gates.values())
                                            else "conditions-incomplete-or-budget-exceeded")
        report["capacityAndPathPassed"] = all(gates.values()) and report["diagnosticPath"]["completed"]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--inventory", required=True, type=Path, help="明确确认的非生产目标 JSON 清单")
    parser.add_argument("--binary", required=True, type=Path, help="待测平台二进制")
    parser.add_argument("--kubectl", default="kubectl", help="解析显式 kubeconfig 的客户端")
    parser.add_argument("--out", required=True, type=Path, help="必须尚不存在的结果目录")
    parser.add_argument("--query", required=True, help="已授权范围中实际存在的应用名")
    parser.add_argument("--seconds", type=int, default=120, help="稳定负载的采样秒数，最短 20 秒")
    parser.add_argument("--wait-ready", type=int, default=0, help="最多等待目标拓扑就绪的秒数，默认直接测量当前可用环境")
    parser.add_argument("--docker-image", help="Linux 本地缓存的容器基底，将待测二进制只读挂入")
    parser.add_argument("--packaged", action="store_true", help="直接运行所选封版镜像的 /kubeatlas，与 --binary 核对 SHA-256")
    args = parser.parse_args()
    if args.seconds < 20 or not args.query.strip():
        parser.error("需要至少 20 秒测量窗口与非空搜索词")
    if args.packaged and not args.docker_image:
        parser.error("--packaged 需要 --docker-image")
    if args.wait_ready < 0:
        parser.error("--wait-ready 须为非负秒数")
    args.binary, args.inventory = args.binary.resolve(strict=True), args.inventory.resolve(strict=True)
    args.out = args.out.resolve()
    args.out.mkdir(mode=0o700, parents=True, exist_ok=False)
    report = {"startedAt": utc(), "query": args.query, "windowSeconds": args.seconds,
              "evidenceScope": "platform HTTPS and process measurements",
              "browserPath": "separate verification", "installUpgradeSteps": "separate verification"}
    try:
        execute(args, report)
    except Exception as exc:
        report["runError"] = str(exc) if type(exc) is RuntimeError else type(exc).__name__
        report["capacityNumericVerdict"] = "incomplete"
    report["finishedAt"] = utc()
    dump(args.out / "report.json", report)
    print(args.out / "report.json", flush=True)
    return 1 if "runError" in report else 0 if report["capacityAndPathPassed"] else 2


if __name__ == "__main__":
    sys.exit(main())
