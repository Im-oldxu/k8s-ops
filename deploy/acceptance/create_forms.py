"""创建表单专项。项目根目录运行 python -B deploy/acceptance/create_forms.py。

需要 Python 3.11+、requests、cryptography、PyYAML、psutil、Node、已安装的 web 依赖、
本机 v1.37.0 envtest 和 Go 平台二进制。--assets、--binary 可指定这两处文件。
每轮启动全新的回环 API、etcd 和平台数据库。凭据与数据库只存在于本轮临时目录，
结束时按归属清理。test-results/create-forms 保存无密值的独立 JSON，失败返回非零。
"""

import argparse
import base64
from contextlib import ExitStack
import hashlib
import json
import os
from pathlib import Path
import secrets
import shutil
import subprocess
import tempfile
from urllib.parse import urlsplit
import uuid

import psutil
import yaml

from envtest import start_plane
from journeys_fixture import (CheckFailed, Plane, Platform, RESOURCES, RUN_LABEL, User, object_for,
                              request, require, resource_path, session, until, utc)


ROOT = Path(__file__).resolve().parents[2]
OUT = ROOT / "test-results/create-forms"
MODEL = ROOT / "tests/create-forms-model.mjs"
BUNDLER = ROOT / "web/node_modules/rolldown/bin/cli.mjs"
SUFFIX = ".exe" if os.name == "nt" else ""
KINDS = {"Deployment", "StatefulSet", "DaemonSet", "Job", "CronJob", "Service", "Ingress",
         "NetworkPolicy", "IngressClass", "PersistentVolumeClaim", "PersistentVolume", "StorageClass",
         "ConfigMap", "Secret"}
DRY = {"fieldValidation": "Strict", "dryRun": "All"}
MASK = "••••••"


def sha(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def encoded(text):
    return base64.b64encode(text.encode()).decode("ascii")


def need_no_markers(text, markers):
    require(all(value not in text and encoded(value) not in text for value in markers.values()),
            "合成 Secret 标记出现在可见输出中")


def safe_error(exc, markers):
    text = str(exc)
    for value in markers.values():
        text = text.replace(value, "<masked>").replace(encoded(value), "<masked>")
    return text


def equal_json(left, right):
    # Python 的 False == 0；这里使用 JSON 类型语义。
    return json.dumps(left, sort_keys=True) == json.dumps(right, sort_keys=True)


def model_cases(work, ns, markers, evidence):
    inputs = [MODEL, *(ROOT / "web/src" / name for name in ("createManifest.ts", "createSchema.ts", "ReleaseModel.ts"))]
    hashes = {str(p.relative_to(ROOT).as_posix()): sha(p) for p in inputs}
    bundle = work / "model.mjs"
    subprocess.run(["node", str(BUNDLER), str(MODEL), "--platform", "node", "--format", "esm", "-o", str(bundle)],
                   cwd=ROOT, check=True, stdout=subprocess.DEVNULL)
    require(all(sha(p) == hashes[p.relative_to(ROOT).as_posix()] for p in inputs), "编译期间模型源文件发生变化，请重跑")
    result = subprocess.run(["node", str(bundle)], cwd=work, check=True, capture_output=True, encoding="utf-8",
                            input=json.dumps({"namespace": ns, "ownerLabel": RUN_LABEL, "markers": markers}))
    cases = json.loads(result.stdout)
    require(len(cases) == 28 and {(c["variant"], c["kind"]) for c in cases} ==
            {(v, k) for v in ("minimal", "deep") for k in KINDS}, "模型用例与 14 种可发布资源名单不一致")
    evidence.update(sourceSHA256=hashes, bundleSHA256=sha(bundle),
                    node=subprocess.check_output(["node", "--version"], text=True).strip(),
                    rolldown=json.loads((BUNDLER.parents[1] / "package.json").read_text("utf-8"))["version"],
                    entryPoints=["newManifest", "setField", "creationDocument", "previewManifest", "manifestYAML"])
    return cases


def object_path(obj):
    meta = obj["metadata"]
    return resource_path(obj["kind"], meta.get("namespace"), meta["name"])


def expected_preview(obj):
    if obj["kind"] != "Secret":
        return obj
    result = {k: obj[k] for k in ("apiVersion", "kind", "type", "immutable") if k in obj}
    result["metadata"] = {k: obj["metadata"][k] for k in ("name", "namespace")}
    for field in ("data", "stringData"):
        if field in obj:
            result[field] = dict.fromkeys(obj[field], MASK)
    return result


def compare_fields(expected, observed, path):
    """容许 Kubernetes 增加默认属性，原始清单的每个键、数组位置和标量类型都必须保留。"""
    require(type(observed) is type(expected), f"字段类型变化 {path}")
    if isinstance(expected, dict):
        for key, value in expected.items():
            child = f"{path}.{key}"
            require(key in observed, f"缺少字段 {child}")
            compare_fields(value, observed[key], child)
    elif isinstance(expected, list):
        require(len(expected) == len(observed), f"数组长度变化 {path}")
        for i, (left, right) in enumerate(zip(expected, observed)):
            compare_fields(left, right, f"{path}[{i}]")
    else:
        require(expected == observed, f"字段值变化 {path}")


def compare_object(obj, observed):
    expected = obj
    if obj["kind"] == "Secret":
        # API Server 将 stringData 合入 data，同名时 stringData 优先。
        expected = {k: v for k, v in obj.items() if k != "stringData"}
        if "stringData" in obj:
            expected["data"] = {**obj.get("data", {}), **{k: encoded(v) for k, v in obj["stringData"].items()}}
        require("stringData" not in observed and expected.get("data", {}) == observed.get("data", {}),
                "Secret 的键、原值或覆盖顺序错误")
    compare_fields(expected, observed, obj["kind"])


def read_samples(case, observed):
    if case["kind"] == "Secret":
        return {"type": observed["type"], "immutable": observed["immutable"], "dataKeys": sorted(observed["data"]),
                "stringDataMergedAndValuesCompared": True}
    samples = {}
    for path in case["editedPaths"]:
        if path[0] == "metadata":
            continue
        value = observed
        for step in path:
            value = value[step]
        samples[".".join(map(str, path))] = value
    if case["kind"] in ("Deployment", "StatefulSet", "DaemonSet"):
        samples["spec.selector.matchLabels"] = observed["spec"]["selector"]["matchLabels"]
        samples["spec.template.metadata.labels"] = observed["spec"]["template"]["metadata"]["labels"]
    return samples


def strict_case(plane, case, row, markers):
    require("error" not in case, case.get("error", "模型生成失败"))
    doc = case["document"]
    obj = json.loads(doc["yaml"])
    require(doc.get("createOnly") is True and not doc.get("form") and obj["apiVersion"] == RESOURCES[case["kind"]][0],
            "表单输出模式或资源版本不正确")
    need_no_markers(case["previewYAML"], markers)
    require(equal_json(yaml.safe_load(case["previewYAML"]), expected_preview(obj)), "YAML 预览往返时值或类型变化")
    path = object_path(obj)
    row.update(name=obj["metadata"]["name"], collection=path.rsplit("/", 1)[0], createOnly=True,
               editedFields=len(case["editedPaths"]), previewYAMLRoundTrip=True)
    if obj["kind"] != "Secret":
        row["wireSHA256"] = hashlib.sha256(doc["yaml"].encode()).hexdigest()
    # 保留 creationDocument 产生的原始 UTF-8 字节。
    reply = request(plane.http, "POST", plane.endpoint, row["collection"], (201, 400, 403, 409, 422),
                    params=DRY, data=doc["yaml"].encode(), headers={"Content-Type": "application/json"})
    row["postHTTP"] = reply.status_code
    actual = reply.json()
    if reply.status_code != 201:
        fields = [c.get("field") for c in actual.get("details", {}).get("causes", [])]
        raise CheckFailed(f"{actual.get('reason')} {fields}")
    row["getAfterDryRunHTTP"] = request(plane.http, "GET", plane.endpoint, path, (404,)).status_code
    compare_object(obj, actual)
    if case["variant"] == "deep":
        row["admittedFields"] = read_samples(case, actual)
    row["passed"] = True


def strict_control(plane, case):
    # 仅给阴性对照的线上副本注入未知字段。所有正例继续使用原始模型输出。
    obj = json.loads(case["document"]["yaml"])
    obj["acceptanceUnknownField"] = True
    path = object_path(obj)
    reply = request(plane.http, "POST", plane.endpoint, path.rsplit("/", 1)[0], (400,), params=DRY, json=obj)
    status = reply.json()
    require(status.get("reason") == "BadRequest" and 'unknown field "acceptanceUnknownField"' in status.get("message", ""),
            "严格模式对照未明确拒绝未知字段")
    return {"kind": obj["kind"], "injectedField": "acceptanceUnknownField", "postHTTP": reply.status_code,
            "reason": status["reason"], "getAfterHTTP": request(plane.http, "GET", plane.endpoint, path, (404,)).status_code}


def publisher(stack, platform, plane):
    admin = User(platform, "admin", secrets.token_urlsafe(28), bootstrap=True)
    stack.callback(admin.http.close)
    cluster = admin.call("POST", "/api/clusters", {"name": "create-forms", "endpoint": plane.endpoint, **plane.auth}, 201)
    require(cluster["status"] == "connected", "Go 平台连接新建控制面失败")
    plane.id = cluster["id"]
    group = admin.call("POST", "/api/groups", {"name": "forms-publishers"}, 201)["id"]
    password = secrets.token_urlsafe(28)
    actor_id = admin.call("POST", "/api/accounts", {"username": "forms-publisher", "password": password}, 201)["id"]
    admin.call("PUT", f"/api/groups/{group}/members/{actor_id}", {}, 204)
    admin.call("PUT", f"/api/groups/{group}/scopes/{plane.id}", {"scope": "cluster"}, 204)
    actor = User(platform, "forms-publisher", password)
    stack.callback(actor.http.close)
    return actor


def submit(actor, plan, evidence, markers):
    accepted = actor.raw("POST", "/api/releases", plan, (202,))
    need_no_markers(accepted.text, markers)
    receipt = accepted.json()
    evidence.update(id=receipt["id"], submitHTTP=accepted.status_code)
    require(receipt["skipped"] == [], "发布回执出现跳过项")

    def finished():
        detail = actor.raw("GET", f"/api/releases/{receipt['id']}", timeout=(4, 65))
        need_no_markers(detail.text, markers)
        data = detail.json()
        return data if data["pending"] == 0 else None

    detail = until(finished, "Go 发布批次进入终态", 120, 1)
    evidence.update(total=detail["total"], submitted=detail["submitted"], failed=detail["failed"],
                    items=[{k: i[k] for k in ("ordinal", "kind", "name", "namespace", "mode", "status", "reason", "uid")}
                           for i in detail["items"]])
    return detail


def platform_release(actor, plane, ns, cases, report, markers, uids):
    plan = {"requestId": str(uuid.uuid4()), "targets": [{"clusterId": plane.id, "namespace": ns}],
            "documents": [c["document"] for c in cases]}
    objects = [json.loads(doc["yaml"]) for doc in plan["documents"]]
    reply = actor.raw("POST", "/api/releases/preview", plan)
    need_no_markers(reply.text, markers)
    items = reply.json()["items"]
    require(sorted(i["ordinal"] for i in items) == list(range(len(cases))), "预览序号有遗漏或重复")
    for item in items:
        obj = objects[item["ordinal"]]
        require(item["allowed"] and item["action"] == "create" and not item["issue"] and not item["conflict"]
                and item["kind"] == obj["kind"] and item["name"] == obj["metadata"]["name"]
                and item["namespace"] == obj["metadata"].get("namespace", "") and item["clusterId"] == plane.id,
                f"{obj['kind']} 预览的范围、操作或权限不正确")
        request(plane.http, "GET", plane.endpoint, object_path(obj), (404,))
    report["preview"] = {"http": reply.status_code, "createOnlyItems": len(items), "absentAfterPreview": len(items)}
    report["batch"] = {}
    detail = submit(actor, plan, report["batch"], markers)
    require(detail["total"] == detail["submitted"] == len(cases)
            and sorted(i["ordinal"] for i in detail["items"]) == list(range(len(cases))), "Go 批次存在未成功项，见逐项回执")
    report["readback"] = []
    for item in detail["items"]:
        obj = objects[item["ordinal"]]
        actual = plane.get(object_path(obj))
        meta = actual["metadata"]
        require(item["kind"] == obj["kind"] and item["name"] == meta["name"] and item["namespace"] == meta.get("namespace", "")
                and item["mode"] == "create" and item["status"] == "submitted" and meta["uid"] == item["uid"]
                and meta["labels"].get(RUN_LABEL) == ns, "读回对象与 Go 创建回执或归属不一致")
        uids[object_path(obj)] = meta["uid"]
        compare_object(obj, actual)
        report["readback"].append({"kind": obj["kind"], "http": 200, "uid": meta["uid"],
                                   "resourceVersion": meta["resourceVersion"], "allInputFieldsCompared": True})
        if obj["kind"] == "Secret":
            history = yaml.safe_load(item["manifest"])
            require(history == {"apiVersion": "v1", "kind": "Secret", "metadata": {"name": meta["name"], "namespace": ns},
                                "data": dict.fromkeys(actual["data"], MASK)}, "Go 历史未按键遮盖 Secret")
            report["secretHistory"] = {"data": history["data"], "metadataFields": sorted(history["metadata"])}

    index = next(i for i, obj in enumerate(objects) if obj["kind"] == "ConfigMap")
    path = object_path(objects[index])
    before = plane.get(path)
    second = {**plan, "requestId": str(uuid.uuid4()), "documents": [plan["documents"][index]]}
    report["duplicate"] = {}
    duplicate = submit(actor, second, report["duplicate"], markers)
    item = duplicate["items"][0]
    require(duplicate["id"] != detail["id"] and duplicate["total"] == duplicate["failed"] == 1
            and duplicate["submitted"] == 0 and item["status"] == "failed" and item["mode"] == "create"
            and item["reason"] == "目标名称已被使用，本次新建未提交", "同名重提未得到明确的占用回执")
    after = plane.get(path)
    require(equal_json(before, after), "重名提交改变了原对象")
    report["duplicate"].update(originalUID=after["metadata"]["uid"], originalResourceVersion=after["metadata"]["resourceVersion"],
                               originalObjectUnchanged=True)


def clean_objects(plane, ns, cases, uids, evidence):
    # 即使批次只写入一部分也核对全部用例。删除前同时检查本次 namespace、标签和已知 UID。
    owner = plane.obj("Namespace", None, ns)["metadata"]
    require(owner["uid"] == plane.namespaces[ns] and owner["labels"].get(RUN_LABEL) == ns, "清理前命名空间归属已变化")
    evidence["objects"] = []
    for case in cases:
        if "document" not in case:
            continue
        obj = json.loads(case["document"]["yaml"])
        path = object_path(obj)
        reply = request(plane.http, "GET", plane.endpoint, path, (200, 404))
        if reply.status_code == 404:
            require(path not in uids, "已登记的本轮对象在清理前消失")
            continue
        meta = reply.json()["metadata"]
        require(meta["labels"].get(RUN_LABEL) == ns and meta["uid"] == uids.get(path, meta["uid"]), "待清对象归属已变化")
        if obj["kind"] in ("Job", "CronJob"):
            # 此控制面没有垃圾回收控制器。显式后台删除，避免等待孤儿传播的 finalizer。
            request(plane.http, "DELETE", plane.endpoint, path, (200, 202), json={
                "apiVersion": "v1", "kind": "DeleteOptions", "propagationPolicy": "Background",
                "preconditions": {"uid": meta["uid"]}})
        else:
            plane.remove(obj["kind"], meta.get("namespace"), meta["name"], meta["uid"])
        def deleted():
            status = request(plane.http, "GET", plane.endpoint, path, (200, 404)).status_code
            return status if status == 404 else None
        code = until(deleted, f"清理 {obj['kind']}/{meta['name']}", 15)
        evidence["objects"].append({"kind": obj["kind"], "name": meta["name"], "uid": meta["uid"], "getAfterDelete": code})
    require(plane.cleanup()["namespacesRemoved"] == 1, "命名空间清理未完成")
    evidence["namespace"] = {"name": ns, "uid": owner["uid"],
                             "getAfterDelete": request(plane.http, "GET", plane.endpoint, resource_path("Namespace", None, ns), (404,)).status_code}
    remaining = {k: len(plane.get(resource_path(k), params={"labelSelector": f"{RUN_LABEL}={ns}"})["items"]) for k in sorted(KINDS)}
    evidence["remainingByKind"] = remaining
    require(not any(remaining.values()), "API 中仍有本轮对象")


def directory_owners(work):
    """只读取本轮新建目录的所有者。报告记录与本进程的关系，省略本机账号。"""
    paths = [".", "api", "api/etcd-data", "platform", "platform/data", "platform/private"]
    if os.name == "nt":
        check = r"""
$ErrorActionPreference = 'Stop'
$identity = [System.Security.Principal.WindowsIdentity]::GetCurrent()
$paths = [Console]::In.ReadToEnd() | ConvertFrom-Json
foreach ($path in $paths) {
    $acl = [System.IO.Directory]::GetAccessControl($path, [System.Security.AccessControl.AccessControlSections]::Owner)
    $sid = $acl.GetOwner([System.Security.Principal.SecurityIdentifier]).Value
    if ($sid -eq $identity.User.Value) { 'currentUser' }
    elseif ($sid -eq $identity.Owner.Value) { 'tokenDefaultOwner' }
    else { 'otherOwner' }
}
"""
        result = subprocess.run(["powershell.exe", "-NoProfile", "-NonInteractive", "-Command", check],
                                input=json.dumps([str(work / p) for p in paths]), capture_output=True, text=True)
        require(result.returncode == 0, "无法读取本轮目录的 Windows 所有者")
        owners = result.stdout.split()
    else:
        owners = ["currentUser" if (work / p).stat().st_uid == os.geteuid() else "otherOwner" for p in paths]
    require(len(owners) == len(paths), "目录所有者清单不完整")
    return dict(zip(paths, owners))


def run(work, args, cases, report, markers, processes):
    ns = report["run"]
    with ExitStack() as stack:
        desc = start_plane(stack, args.assets, work / "api", "forms", False)
        processes.update(etcd=psutil.Process(desc["etcdPid"]), kubeAPIServer=psutil.Process(desc["apiPid"]))
        plane = Plane(desc, work, work, 1, "envtest", ns)
        stack.callback(plane.http.close)
        require(plane.version == "v1.37.0", "目标 API Server 不是 v1.37.0")
        args_etcd = processes["etcd"].cmdline()
        address = args_etcd[args_etcd.index("--listen-client-urls") + 1]
        require(urlsplit(address).hostname == "127.0.0.1", "etcd 监听超出回环地址")
        with session() as http:
            etcd_version = request(http, "GET", address, "/version").json()["etcdserver"]
        require(Path(desc["kubeconfig"]).resolve().parent == work / "api" and (work / "api/etcd-data/member/snap/db").is_file(),
                "控制面凭据或 etcd 数据目录归属不匹配")
        require(all(Path(proc.cwd()).resolve() == work / "api" for proc in processes.values()), "控制面进程工作目录不符")
        report["controlPlane"] = {"kubernetes": plane.version, "etcd": etcd_version, "kubeSystemUID": plane.uid,
                                  "nodes": len(plane.nodes), "bind": "127.0.0.1", "etcdData": "api/etcd-data"}
        plane.create(object_for("Namespace", ns, ns))
        uids = {}
        stack.callback(clean_objects, plane, ns, cases, uids, report["cleanup"])
        for case in cases:
            row = {"variant": case["variant"], "kind": case["kind"], "passed": False}
            report["strictDryRun"]["cases"].append(row)
            try:
                strict_case(plane, case, row, markers)
            except CheckFailed as exc:
                row["error"] = safe_error(exc, markers)
                print(row["variant"], row["kind"], row["error"], flush=True)
        good = {(r["variant"], r["kind"]) for r in report["strictDryRun"]["cases"] if r["passed"]}
        sample = next(c for c in cases if c["variant"] == "minimal" and c["kind"] == "ConfigMap")
        report["strictDryRun"]["negativeControl"] = strict_control(plane, sample)
        print(f"Strict dry-run {len(good)}/28. Starting isolated Go platform.", flush=True)
        live = [c for c in cases if ("deep", c["kind"]) in good and c["variant"] == "deep"]
        platform = Platform(work / "platform", args.binary, [plane])
        stack.callback(platform.stop)
        platform.start()
        processes["platform"] = psutil.Process(platform.process.pid)
        require(Path(processes["platform"].cwd()).resolve() == platform.directory and (platform.directory / "data/kubeatlas.db").is_file(),
                "独立平台工作目录或数据库归属不匹配")
        report["directoryOwnership"] = {"temporaryDirectory": work.name, "owners": directory_owners(work),
                                        "controlPlaneCwd": "api", "platformCwd": "platform"}
        actor = publisher(stack, platform, plane)
        report["platform"] = {"database": "platform/data/kubeatlas.db", "publisherScope": "isolated whole cluster"}
        platform_release(actor, plane, ns, live, report["platform"], markers, uids)
        require(len(good) == 28, "严格验证存在未通过用例，见逐项结果")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--assets", type=Path, default=ROOT / ".artifacts/dlv-acceptance/assets/controller-tools/envtest")
    parser.add_argument("--binary", type=Path, default=ROOT / ("bin/kubeatlas-console" + SUFFIX))
    args = parser.parse_args()
    args.assets, args.binary = args.assets.resolve(), args.binary.resolve()
    for file in (BUNDLER, args.binary, args.assets / ("kube-apiserver" + SUFFIX), args.assets / ("etcd" + SUFFIX)):
        if not file.is_file():
            parser.error(f"缺少 {file}")
    if not shutil.which("node"):
        parser.error("需要本地 Node")
    require(OUT.resolve() == OUT, "报告目录重定向到工作区以外")
    OUT.mkdir(parents=True, exist_ok=True)
    ns = "cf-" + secrets.token_hex(6)
    output = OUT / f"kubernetes-{ns}.json"
    report = {"suite": "create-forms", "run": ns, "startedAt": utc(), "passed": False, "summary": {},
              "runnerSHA256": sha(Path(__file__)),
              "model": {}, "platformBinary": {"name": args.binary.name, "sha256": sha(args.binary)},
              "strictDryRun": {"method": "POST", "query": DRY, "cases": []}, "cleanup": {},
              "boundaries": ["API Server + etcd, zero nodes or workload controllers", "Go HTTPS release API",
                             "No browser, Pod execution, probe execution, traffic, TLS handshake, policy enforcement or volume binding"]}
    markers = {key: "cf-synthetic-" + secrets.token_hex(18) for key in ("text", "binary", "note")}
    markers["binary64"] = encoded(markers["binary"])
    processes = {}
    work = None
    try:
        with tempfile.TemporaryDirectory(prefix="kubeatlas-create-forms-") as tmp:
            work = Path(tmp).resolve()
            cases = model_cases(work, ns, markers, report["model"])
            run(work, args, cases, report, markers, processes)
        report["passed"] = True
    except Exception as exc:
        report["error"] = safe_error(exc, markers) if isinstance(exc, (CheckFailed, RuntimeError, OSError)) else type(exc).__name__
    finally:
        cleanup = report["cleanup"]
        cleanup["processesStopped"] = {name: not proc.is_running() for name, proc in processes.items()}
        cleanup["temporaryDirectoryRemoved"] = work is not None and not work.exists()
        report["passed"] &= cleanup["temporaryDirectoryRemoved"] and all(cleanup["processesStopped"].values())
        rows = report["strictDryRun"]["cases"]
        platform = report.get("platform", {})
        report["summary"] = {"expectedKinds": len(KINDS), "expectedCasesPerKind": 2,
                             "strictDryRunPassed": sum(r["passed"] for r in rows),
                             "absentAfterDryRun": sum(r.get("getAfterDryRunHTTP") == 404 for r in rows),
                             "goSubmitted": platform.get("batch", {}).get("submitted"),
                             "verifiedReadbacks": len(platform.get("readback", [])),
                             "nameConflictPreservedObject": platform.get("duplicate", {}).get("originalObjectUnchanged"),
                             "objectsConfirmedDeleted": len(cleanup.get("objects", []))}
        report["endedAt"] = utc()
        text = json.dumps(report, ensure_ascii=False, indent=2)
        need_no_markers(text, markers)
        with output.open("x", encoding="utf-8") as f:
            f.write(text + "\n")
        print("PASS" if report["passed"] else "FAIL", output, report.get("error", ""), flush=True)
    return 0 if report["passed"] else 1


if __name__ == "__main__":
    raise SystemExit(main())
