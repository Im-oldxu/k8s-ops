"""DLV-04 三集群真实 HTTPS 业务验收。依赖 requests、cryptography，YAML kubeconfig 另需 PyYAML。

从项目根目录运行 python -B deploy/acceptance/journeys.py --ready <本轮 ready.json>
--binary <KubeAtlas 可执行文件> --environment envtest。无节点控制面的回执丢失测试另需 psutil。
kind/k3s 使用 --environment kind 或 k3s，另传 --runtime-file <JSON>，其中 image 是三集群已缓存且含 /bin/sh 的镜像。
--runtime-check 支持 rollout、pod-path、metrics-alerts、health、forms。--browser 使用已安装的 Playwright/Chromium。
每次创建独立 HTTPS 实例、账号及随机空间，按 UID 清理。结果保存在 .artifacts/dlv-acceptance/journeys-*。
"""

import argparse
import base64
import copy
from contextlib import ExitStack
import json
from pathlib import Path
import secrets
import sys
import uuid

from journeys_fixture import (CheckFailed, Journey, Platform, Report, RUN_LABEL, User, document,
                              object_for, request, require, resource_path, until, utc)
from journeys_runtime import (failed_job, memory_alert, memory_probe, runtime_mixed_result, runtime_search,
                              start_workloads, two_hour_trend, unlimited_usage)


def register(j):
    cfg = {"apiVersion": "v1", "kind": "Config", "current-context": "journey-1",
           "clusters": [], "users": [], "contexts": []}
    for i, p in enumerate(j.planes):
        ca = base64.b64encode(p.auth["ca"].encode()).decode()
        auth = ({"token": p.auth["token"]} if "token" in p.auth else
                {"client-certificate-data": base64.b64encode(p.auth["clientCert"].encode()).decode(),
                 "client-key-data": base64.b64encode(p.auth["clientKey"].encode()).decode()})
        cfg["clusters"].append({"name": p.name, "cluster": {"server": p.endpoint, "certificate-authority-data": ca}})
        cfg["contexts"].append({"name": p.name, "context": {"cluster": p.name, "user": p.name}})
        cfg["users"].append({"name": p.name, "user": auth if i < 2 else {"token": secrets.token_urlsafe(32)}})
    body = {"kubeconfig": json.dumps(cfg)}
    previews = j.admin.call("POST", "/api/clusters/import/preview", body)["contexts"]
    require([s["name"] for s in previews] == [p.name for p in j.planes], "批量预览上下文不匹配")
    before = []
    for p, option in zip(j.planes, previews):
        r = j.admin.call("POST", "/api/clusters/import/context",
                         {**body, "index": option["index"], "requestId": str(uuid.uuid4())}, 201)
        p.id = r["id"]
        before.append(r)
    states = [r["status"] for r in before]
    require(states == ["connected", "connected", "pending"], "批次未独立保留两个成功项和一个待接入项")
    p = j.planes[2]
    fixed = j.admin.call("PUT", f"/api/clusters/{p.id}/credentials", {**p.auth, "revision": before[2]["revision"]})
    require(fixed["id"] == p.id and fixed["status"] == "connected", "第三项凭据修正失败")
    after = {r["id"]: r for r in j.admin.call("GET", "/api/clusters")["clusters"]}
    require(all(after[r["id"]]["revision"] == r["revision"] for r in before[:2]), "单项补接更改了其他登记")
    # 手工接入在第二个独立平台实例验证，目标 API 与上面的第一台相同。
    manual = Platform(j.work / "manual-platform", j.platform.binary, j.planes)
    try:
        manual.start()
        admin = User(manual, "admin", secrets.token_urlsafe(27), bootstrap=True)
        try:
            first = j.planes[0]
            r = admin.call("POST", "/api/clusters", {"name": "manual", "endpoint": first.endpoint, **first.auth}, 201)
            displayed_version = first.version.split("+", 1)[0].split("-", 1)[0]
            require(r["status"] == "connected" and r["version"] == displayed_version, "手工接入未通过集群验证")
        finally:
            admin.http.close()
    finally:
        manual.stop()
    return {"initial": states, "after": [after[p.id]["status"] for p in j.planes],
            "unaffectedRevisions": [r["revision"] for r in before[:2]], "manual": r["status"],
            "versions": [p.version for p in j.planes], "distinctSystemUIDs": len({p.uid for p in j.planes}),
            "nodeCounts": [len(p.nodes) for p in j.planes]}


def runtime_connections(j):
    connected = []
    for plane in j.planes:
        result = j.admin.call("POST", "/api/clusters", {"name": plane.name, "endpoint": plane.endpoint, **plane.auth}, 201)
        attempts = 1
        def ready():
            nonlocal result, attempts
            if result["status"] != "connected":
                result = j.admin.call("PUT", f"/api/clusters/{result['id']}/credentials",
                                      {**plane.auth, "revision": result["revision"]})
                attempts += 1
            return result["status"] == "connected"
        until(ready, "运行路径所需的已认证测试集群 " + plane.name, 120, 4)
        plane.id = result["id"]
        connected.append({"clusterId": plane.id, "kubeSystemUID": plane.uid, "attempts": attempts})
    return {"targets": connected}


def setup_scopes(j):
    first, second, third = j.planes
    for plane, namespace in zip(j.planes, j.ns):
        plane.create(object_for("Namespace", namespace, j.token))
    for plane in j.planes[:2]:
        plane.create(object_for("Namespace", j.other_ns, j.token))
    j.owner, j.writer, j.peer = [j.actor(name) for name in ("owner", "writer", "peer")]
    owner_group, j.orders, j.payments, j.third_group = [j.group(name) for name in ("owner", "orders", "payments", "third")]
    j.member(owner_group, j.owner)
    for p in j.planes:
        j.grant(owner_group, p)
    path = f"/api/delegations/{first.id}/groups/{j.orders}"
    j.owner.call("PUT", path + "/namespaces", {"namespace": j.ns[0]}, 204)
    for actor in (j.writer, j.peer):
        j.owner.call("PUT", path + "/members", {"username": actor.name}, 204)
    delegated = j.owner.call("GET", path)
    require(delegated["canManageMembers"] and sorted(delegated["members"]) == ["peer", "writer"],
            "负责人维护后的组成员不匹配")
    j.grant(j.payments, second, j.ns[1])
    for actor in (j.writer, j.peer):
        j.member(j.payments, actor)
    def scopes(actor):
        return {p["clusterId"]: p["namespaces"] for p in actor.call("GET", "/api/me/scopes")["clusters"]}
    require(scopes(j.writer) == {first.id: [j.ns[0]], second.id: [j.ns[1]]}, "两组授权并集不匹配")
    j.member(j.payments, j.writer, False)
    require(scopes(j.writer) == {first.id: [j.ns[0]]}, "退出一组后，剩余范围不匹配")
    j.member(j.payments, j.writer)
    j.grant(j.third_group, third, j.ns[2])
    j.member(j.third_group, j.writer)
    across = j.group("cross")
    j.grant(across, first, j.ns[0])
    j.grant(across, second, j.ns[1])
    for group in (across, owner_group):
        base = f"/api/delegations/{first.id}/groups/{group}"
        group_view = j.owner.call("GET", base)
        require(not group_view["canManageMembers"] and group_view["members"] is None, "受限组名册可被委派")
        j.owner.call("PUT", base + "/members", {"username": j.peer.name}, 403)
    require(j.peer.raw("GET", f"/api/delegations/{first.id}/groups", expected=(404,)).status_code == 404,
            "命名空间成员的集群委派边界错误")
    return {"delegatedMembers": len(delegated["members"]), "unionClusters": 2, "afterMembershipRemoval": 1,
            "crossGroupMemberWrite": 403, "wholeGroupMemberWrite": 403, "namespaceMemberDelegation": 404}


def workload(j, kind, name, image=None, release="1", replicas=0):
    label = {"app": name, RUN_LABEL: j.token}
    pod = {"metadata": {"labels": label, "annotations": {"acceptance.kubeatlas.io/version": release}},
           "spec": {"containers": [{"name": "app", "image": image or j.image, "imagePullPolicy": "Never"}]}}
    if kind in ("Job", "CronJob"):
        pod["spec"]["restartPolicy"] = "Never"
        spec = {"template": pod, "suspend": True}
        if kind == "CronJob":
            spec = {"schedule": "0 0 * * *", "suspend": True, "jobTemplate": {"spec": {"template": pod}}}
    else:
        spec = {"selector": {"matchLabels": {"app": name}}, "template": pod}
        if kind != "DaemonSet":
            spec["replicas"] = replicas
        if kind == "StatefulSet":
            spec["serviceName"] = name
        if kind == "DaemonSet":
            pod["spec"]["nodeSelector"] = {"acceptance.kubeatlas.io/unused": j.token}
    return object_for(kind, name, j.token, spec=spec)


def form_and_access(j):
    p = j.planes[0]
    kinds = ["Deployment", "StatefulSet", "DaemonSet", "Job", "CronJob"]
    docs = [document(workload(j, k, j.token + "-" + k.lower()), True) for k in kinds]
    batch = j.accepted(j.writer, j.plan([p], docs))
    require(sorted(i["kind"] for i in batch["items"]) == sorted(kinds), "五类表单默认项有遗漏或额外资源")
    require(all(not p.get(resource_path(k, j.ns[0]))["items"] for k in ("Service", "Ingress")),
            "默认发布意外生成访问资源")
    name = j.token + "-access"
    service = object_for("Service", name, j.token, spec={"ports": [{"port": 80}]})
    ingress = object_for("Ingress", name, j.token, spec={"rules": [{"host": name + ".invalid", "http": {"paths": [
        {"path": "/orders", "pathType": "Prefix", "backend": {"service": {"name": name, "port": {"number": 80}}}}]}}]})
    missing = j.plan([p], [document(ingress)])
    preview = j.writer.call("POST", "/api/releases/preview", missing)["items"][0]
    require(preview["issue"] and preview["name"] == name, "未提示缺失的 Ingress 后端")
    only_service = j.accepted(j.writer, j.plan([p], [document(service, True)]))
    only_ingress = j.accepted(j.writer, j.plan([p], [document(ingress, True)]))
    live = p.obj("Ingress", j.ns[0], name)["spec"]["rules"][0]
    require(live["host"] == name + ".invalid" and live["http"]["paths"][0]["path"] == "/orders",
            "补齐后端后域名或路径变化")
    mixed_service, mixed_ingress = copy.deepcopy(service), copy.deepcopy(ingress)
    mixed_name = name + "-mixed"
    mixed_service["metadata"]["name"] = mixed_ingress["metadata"]["name"] = mixed_name
    mixed_ingress["spec"]["rules"][0]["http"]["paths"][0]["backend"]["service"]["name"] = mixed_name
    mixed = j.accepted(j.writer, j.plan([p], [document(mixed_ingress), document(mixed_service, True)]))
    require(p.obj("Ingress", j.ns[0], mixed_name)["spec"]["rules"][0]["http"]["paths"][0]["backend"]["service"]["name"]
            == mixed_service["metadata"]["name"], "混合配置未指向同批新建的 Service")
    # 额外记下对同一具名表单对象改用 SSA 时目标集群的真实响应。
    switch = j.settled(j.writer, j.submit(j.writer, j.plan([p], [document(ingress)]))["id"])["items"][0]
    return {"workloads": kinds, "defaultAccessResources": 0, "missingBackendIdentified": True,
            "singleServiceBatch": only_service["id"], "singleIngressBatch": only_ingress["id"],
            "mixedServiceFormIngressYamlBatch": mixed["id"], "backendHostAndPathPreserved": True,
            "optionalSameObjectFormToYaml": {"status": switch["status"], "reason": switch["reason"]}}


def namespace_choices(j):
    first, second = j.planes[:2]
    name = j.token + "-scope"
    docs = [document(object_for("ConfigMap", name, j.token, data={"target": "default"})),
            document(object_for("ConfigMap", name + "-explicit", j.token, j.other_ns, data={"target": "explicit"}))]
    plan = j.plan([first, second], docs)
    previews = j.owner.call("POST", "/api/releases/preview", plan)["items"]
    conflicts = {(i["clusterId"], i["ordinal"], i["defaultNamespace"], i["explicitNamespace"]) for i in previews if i["conflict"]}
    require(conflicts == {(p.id, 1, j.ns[n], j.other_ns) for n, p in enumerate([first, second])},
            "两个集群未分别返回显式命名空间冲突")
    j.owner.call("POST", "/api/releases", plan, 409)
    plan["choices"] = [{"clusterId": first.id, "ordinal": 1, "namespace": j.other_ns},
                       {"clusterId": second.id, "ordinal": 1, "namespace": j.ns[1]}]
    batch = j.accepted(j.owner, plan)
    for p, ns in zip([first, second], j.ns):
        require(p.obj("ConfigMap", ns, name)["data"]["target"] == "default", "省略命名空间未落入目标默认值")
    for p, ns in ((first, j.other_ns), (second, j.ns[1])):
        require(p.obj("ConfigMap", ns, name + "-explicit")["data"]["target"] == "explicit", "实际作用域与选定项不符")
    return {"batch": batch["id"], "conflicts": len(conflicts), "unresolvedHTTP": 409,
            "distinctChosenScopes": [j.other_ns, j.ns[1]], "verifiedObjects": 4}


def mixed_scope(j):
    p = j.planes[0]
    name = j.token + "-mix"
    storage = object_for("StorageClass", name, j.token, provisioner="kubernetes.io/no-provisioner",
                         volumeBindingMode="WaitForFirstConsumer")
    claim = object_for("PersistentVolumeClaim", name, j.token, spec={"accessModes": ["ReadWriteOnce"],
                       "storageClassName": name, "resources": {"requests": {"storage": "1Mi"}}})
    net = object_for("NetworkPolicy", name, j.token, spec={"podSelector": {"matchLabels": {"app": name}}})
    dep = workload(j, "Deployment", name)
    dep["spec"]["template"]["spec"]["volumes"] = [{"name": "work", "persistentVolumeClaim": {"claimName": name}}]
    plan = j.plan([p], [document(x) for x in (dep, claim, net, storage)])
    reply = j.submit(j.writer, plan)
    detail = j.settled(j.writer, reply["id"])
    require([(s["kind"], s["reason"]) for s in reply["skipped"]] == [("StorageClass", "无权发布")] and
            detail["submitted"] == 3 and detail["total"] == 3, "混合范围的接纳与越权反馈不匹配")
    require(request(p.http, "GET", p.endpoint, resource_path("StorageClass", None, name), (404,)).status_code == 404,
            "命名空间成员写入了集群级资源")
    vol = object_for("PersistentVolume", name, j.token, spec={"capacity": {"storage": "1Mi"},
        "accessModes": ["ReadWriteOnce"], "persistentVolumeReclaimPolicy": "Retain", "storageClassName": name + "-unused",
        "csi": {"driver": "acceptance.kubeatlas.invalid", "volumeHandle": j.token}})
    ing = object_for("IngressClass", name, j.token, spec={"controller": "acceptance.kubeatlas.invalid/" + j.token})
    try:
        global_batch = j.accepted(j.owner, j.plan([p], [document(x) for x in (storage, vol, ing)]))
    finally:
        for obj in (storage, vol, ing):
            path = resource_path(obj["kind"], None, name)
            if request(p.http, "GET", p.endpoint, path, (200, 404)).status_code == 200:
                p.remember(obj["kind"], name)
    return {"namespaceBatch": detail["id"], "visibleSubmitted": detail["submitted"], "deniedKinds": ["StorageClass"],
            "clusterBatch": global_batch["id"], "clusterKinds": sorted(i["kind"] for i in global_batch["items"]),
            "pvcProgress": next(i["progress"] for i in detail["items"] if i["kind"] == "PersistentVolumeClaim")}


def rejection_and_resend(j):
    first, second = j.planes[:2]
    name = j.token + "-retry"
    good = object_for("ConfigMap", name, j.token, data={"v": "good"})
    bad = object_for("ConfigMap", name, j.token, data={"invalid/key": "invalid-key-fixture"})
    later = object_for("ConfigMap", name + "-later", j.token, data={"v": "independent"})
    plan = j.plan([first, second], [document(good, targets=[first]), document(bad, targets=[second]),
                                    document(later, targets=[second])])
    batch = j.settled(j.writer, j.submit(j.writer, plan)["id"])
    failed = [i for i in batch["items"] if i["status"] == "failed"]
    require(batch["submitted"] == 2 and len(failed) == 1 and failed[0]["clusterId"] == second.id and failed[0]["reason"],
            "真实 API 拒绝未与独立成功项一同记录")
    require(second.obj("ConfigMap", j.ns[1], later["metadata"]["name"])["data"]["v"] == "independent",
            "拒绝后独立项未落地")
    retried = j.accepted(j.writer, j.plan([second], [document(good)]))
    original = j.detail(j.writer, batch["id"])
    require(retried["id"] != batch["id"] and retried["total"] == 1 and original["failed"] == 1 and
            [i["reason"] for i in original["items"] if i["status"] == "failed"] == [failed[0]["reason"]],
            "重发改写了原始历史或扩大了目标范围")
    return {"originalBatch": batch["id"], "originalSubmitted": 2, "originalFailed": 1, "reasonPreserved": True,
            "resendBatch": retried["id"], "resendTargets": [second.id]}


def history(j):
    a, b = j.planes[:2]
    name = j.token + "-secret"
    sensitive = secrets.token_urlsafe(31)
    encoded = base64.b64encode(sensitive.encode()).decode()
    secret = object_for("Secret", name, j.token, type="Opaque", stringData={"sample-key": sensitive})
    detail = j.accepted(j.writer, j.plan([a, b], [document(secret)]))
    j.secret_batch = detail["id"]
    peer = j.detail(j.peer, detail["id"])
    require(peer["total"] == 2 and peer["submitted"] == 2 and all("sample-key" in i["manifest"] for i in peer["items"]),
            "同事的共享历史或 Secret 键名不匹配")
    wire = json.dumps(peer)
    require(sensitive not in wire and encoded not in wire, "共享历史包含明文或 Base64 Secret 值")
    path = f"/api/inspection/clusters/{b.id}/namespaces/{j.ns[1]}/secrets/{name}"
    keys = j.peer.call("GET", path)
    require(keys == {"keys": ["sample-key"]}, "Secret 默认回复未只展示键名")
    j.peer.call("POST", path + "/reveal", {"key": "sample-key", "confirm": False}, 400)
    value = j.peer.raw("POST", path + "/reveal", {"key": "sample-key", "confirm": True})
    require(value.content == sensitive.encode(), "经确认读取的当前单键值不匹配")
    j.member(j.payments, j.peer, False)
    filtered = j.detail(j.peer, detail["id"])
    list_item = next(i for i in j.peer.call("GET", "/api/releases")["batches"] if i["id"] == detail["id"])
    require(filtered["total"] == filtered["submitted"] == list_item["total"] == list_item["submitted"] == 1 and
            [i["clusterId"] for i in filtered["items"]] == [a.id], "撤权后共享条目及计数未同步裁剪")
    j.peer.call("GET", path, code=404)
    j.peer.call("POST", path + "/reveal", {"key": "sample-key", "confirm": True}, 404)
    return {"batch": detail["id"], "sharedItemsBefore": 2, "afterRevocation": filtered["total"],
            "afterListCount": list_item["total"], "redactionVerified": True, "confirmedSingleKeyMatched": True,
            "removedTargetReadHTTP": 404}


def search(j):
    name = j.token + "-orders-api"
    d = workload(j, "Deployment", name)
    batch = j.accepted(j.writer, j.plan(j.planes[:2], [document(d)]))
    params = {"q": name, "kind": "Deployment"}
    path = "/api/diagnostics/search"
    rows = until(lambda: (v if (v := j.writer.call("GET", path, params=params))["total"] == 2 else None),
                 "两个同名 Deployment 出现在真实监听索引")
    ids = {i["clusterId"]: i for i in rows["items"]}
    require(set(ids) == {p.id for p in j.planes[:2]} and len({i["uid"] for i in ids.values()}) == 2,
            "跨集群同名对象的身份不独立")
    require(j.writer.call("GET", path, params={**params, "clusterId": j.planes[1].id})["total"] == 1 and
            j.peer.call("GET", path, params=params)["total"] == 1, "集群筛选或命名空间访问范围错误")
    overview = j.peer.call("GET", "/api/overview")
    require([c["id"] for c in overview["choices"]] == [j.planes[0].id], "首页包含未获授权的集群")
    target = {k: ids[j.planes[1].id][k] for k in ("clusterId", "namespace", "kind", "name", "uid")}
    require(j.writer.call("GET", "/api/diagnostics/resource", params=target)["instance"] == "observed",
            "同名对象无法按目标 UID 进入详情")
    j.peer.call("GET", "/api/diagnostics/resource", params=target, code=404)
    return {"batch": batch["id"], "multiClusterTotal": 2, "singleClusterTotal": 1,
            "restrictedUserTotal": 1, "otherClusterDirectHTTP": 404}


def before_rollout(j, name, selected):
    return {p.id: p.get(resource_path("Deployment", j.ns[j.planes.index(p)]),
            params={"fieldSelector": "metadata.name=" + name})["metadata"]["resourceVersion"] for p in selected}


def rollout_evidence(j, batch, name, selected, phase, before, expected_replicas=1):
    # 回放具名 WATCH：以写入前的 RV 为起点，取首次带本次操作标记的对象版本。
    # 控制器随后写修订注解和 status 不会覆盖这份服务器接纳证据。
    saved = {}
    for p in selected:
        ns = j.ns[j.planes.index(p)]
        marker = p.obj("Deployment", ns, name)["metadata"]["annotations"]["ops.kubeatlas.io/operation"]
        path = resource_path("Deployment", ns)
        params = {"fieldSelector": "metadata.name=" + name, "resourceVersion": before[p.id],
                  "watch": "true", "timeoutSeconds": 8}
        with request(p.http, "GET", p.endpoint, path, params=params, stream=True, timeout=(4, 12)) as feed:
            for line in feed.iter_lines(chunk_size=128):
                if not line:
                    continue
                event = json.loads(line)
                if event["type"] not in ("ADDED", "MODIFIED"):
                    continue
                meta = event["object"]["metadata"]
                if meta.get("annotations", {}).get("ops.kubeatlas.io/operation") == marker:
                    saved[p.id] = meta["uid"], meta["resourceVersion"], meta["generation"]
                    break
        require(p.id in saved, "具名 WATCH 未取得本次写入产生的首个对象版本")
    trace = j.report.data.setdefault("rollouts", [])
    last = {}
    def normalize(template):
        result = copy.deepcopy(template)
        meta = result.get("metadata", {})
        labels = meta.get("labels", {})
        labels.pop("pod-template-hash", None)
        if not labels:
            meta.pop("labels", None)
        if not meta:
            result.pop("metadata", None)
        return result
    def observe():
        rows = {i["clusterId"]: i for i in j.detail(j.writer, batch)["items"]}
        complete = True
        for p in selected:
            ns = j.ns[j.planes.index(p)]
            receipt_uid, rv, generation = saved[p.id]
            dep = p.obj("Deployment", ns, name)
            meta, status = dep["metadata"], dep.get("status", {})
            require(meta["uid"] == receipt_uid == rows[p.id]["uid"], "回执与线上 Deployment UID 不一致")
            sets = p.get(resource_path("ReplicaSet", ns), params={"labelSelector": "app=" + name})["items"]
            candidates = [rs for rs in sets if any(ref.get("controller") is True and ref["kind"] == "Deployment" and
                          ref["uid"] == receipt_uid for ref in rs["metadata"].get("ownerReferences", [])) and
                          normalize(rs["spec"]["template"]) == normalize(dep["spec"]["template"])]
            rs = min(candidates, key=lambda v: (v["metadata"]["creationTimestamp"], v["metadata"]["name"])) if candidates else None
            observed = status.get("observedGeneration", 0)
            desired = dep["spec"]["replicas"]
            ready = rs.get("status", {}).get("readyReplicas", 0) if rs else None
            progress = rows[p.id]["progress"]
            snap = {"phase": phase, "batch": batch, "clusterId": p.id, "uid": receipt_uid, "receiptResourceVersion": rv,
                    "receiptGeneration": generation, "currentGeneration": meta["generation"], "observedGeneration": observed,
                    "controlledReplicaSetUID": rs["metadata"]["uid"] if rs else None, "readyReplicas": ready,
                    "desiredReplicas": desired, "platformProgress": progress}
            if snap != last.get(p.id):
                last[p.id] = snap
                trace.append({"at": utc(), **snap})
                j.report.save()
            complete &= bool(rs and observed == meta["generation"] >= generation and desired == ready == expected_replicas and
                             f"新版副本就绪 {ready}/{desired}" in progress)
        return complete
    until(observe, f"{phase} 的控制器观察当前代次，平台与对应 RS 均显示 {expected_replicas}/{expected_replicas}", 300, 2)


def revisions(j):
    name = j.token + "-revisions"
    def build(version):
        image = "localhost/journey-fixture:v" + version if j.mode == "envtest" else j.image
        obj = workload(j, "Deployment", name, image, version, replicas=0 if j.mode == "envtest" else 1)
        if j.mode != "envtest":
            obj["spec"]["template"]["spec"]["containers"][0]["command"] = ["/bin/sh", "-c", "while :; do sleep 60; done"]
        return obj
    targets = []
    initial, matches = {}, {}
    def listing(p):
        i = j.planes.index(p)
        dep = p.obj("Deployment", j.ns[i], name)
        params = {"clusterId": p.id, "namespace": j.ns[i], "name": name, "uid": dep["metadata"]["uid"]}
        return j.writer.call("GET", "/api/releases/revisions", params=params)
    for version in ("1", "2", "3"):
        if j.mode != "envtest" or version == "3":
            docs = []
            for p in j.planes:
                obj = build(version)
                if j.mode != "envtest" and p == j.planes[0]:
                    workers = [n for n in p.get("/api/v1/nodes")["items"]
                               if "node-role.kubernetes.io/control-plane" not in n["metadata"]["labels"]]
                    if len(workers) == 1:
                        obj["spec"]["template"]["spec"]["nodeSelector"] = {
                            "kubernetes.io/hostname": workers[0]["metadata"]["labels"]["kubernetes.io/hostname"]}
                docs.append(document(obj, targets=[p]))
            before = before_rollout(j, name, j.planes[:2]) if j.mode != "envtest" else None
            batch = j.accepted(j.writer, j.plan(j.planes, docs))
            j.revision_batch = batch["id"]
            if j.mode != "envtest":
                rollout_evidence(j, batch["id"], name, j.planes[:2], "release-" + version, before)
    for i, p in enumerate(j.planes):
        ns = j.ns[i]
        parent = p.obj("Deployment", ns, name)
        if j.mode == "envtest":
            # 仅作为选版接口输入。通过正常 CREATE 写入，绝不写控制器的 status。
            for version in ("1", "2", "3"):
                template = copy.deepcopy(build(version)["spec"]["template"])
                template["metadata"]["labels"]["pod-template-hash"] = "fixture-" + version
                rs = object_for("ReplicaSet", name + "-rs-" + version, j.token, ns, spec={
                    "replicas": 0, "selector": {"matchLabels": {"app": name, "pod-template-hash": "fixture-" + version}},
                    "template": template})
                rs["metadata"].update(annotations={"deployment.kubernetes.io/revision": version},
                    ownerReferences=[{"apiVersion": "apps/v1", "kind": "Deployment", "name": name,
                                      "uid": parent["metadata"]["uid"], "controller": True}])
                p.create(rs)
        initial[p.id] = parent
        if i < 2:
            listing_before = listing(p)
            matches[p.id] = [r["revision"] for r in listing_before["revisions"]]
            require(all(r in matches[p.id] for r in ("1", "2", "3")), "待回滚目标未提供三个本实例的修订对象")
            targets.append({"clusterId": p.id, "namespace": ns, "name": name, "uid": listing_before["uid"],
                            "resourceVersion": listing_before["resourceVersion"], "revision": str(i + 1)})
    baseline = before_rollout(j, name, j.planes[:2]) if j.mode != "envtest" else None
    def submit(selections):
        if j.browser_rollout:
            from journeys_browser import rollback_browser
            return rollback_browser(j, selections)
        return j.accepted(j.writer, {"requestId": str(uuid.uuid4()), "rollbacks": selections})
    result = submit(targets)
    require(result["total"] == 2, "批量回滚目标数错误")
    for i, p in enumerate(j.planes):
        now = p.obj("Deployment", j.ns[i], name)
        before = initial[p.id]
        require(now["metadata"]["uid"] == before["metadata"]["uid"] and
                now["spec"]["template"]["metadata"]["annotations"]["acceptance.kubeatlas.io/version"] == str(i + 1),
                "回滚后模板不对应独立选择的修订")
        require("pod-template-hash" not in now["spec"]["template"]["metadata"]["labels"] and
                {k: v for k, v in now["spec"].items() if k != "template"} ==
                {k: v for k, v in before["spec"].items() if k != "template"}, "回滚影响其他 spec 字段")
        if i == 2:
            require(now["spec"] == before["spec"] and
                    now["metadata"]["annotations"].get("ops.kubeatlas.io/operation") ==
                    before["metadata"]["annotations"].get("ops.kubeatlas.io/operation"), "未勾选目标发生回滚")
    if j.mode != "envtest":
        rollout_evidence(j, result["id"], name, j.planes[:2], "batch-rollback", baseline)
    if j.browser_rollout:
        from journeys_browser import result_browser
        j.report.data["browserRollouts"] = [result_browser(j, result["id"], 2, 1)]
        j.report.save()
    latest = listing(j.planes[0])
    single = dict(targets[0], resourceVersion=latest["resourceVersion"], revision="2")
    baseline = before_rollout(j, name, j.planes[:1]) if j.mode != "envtest" else None
    single_result = submit([single])
    live = j.planes[0].obj("Deployment", j.ns[0], name)
    require(live["spec"]["template"]["metadata"]["annotations"]["acceptance.kubeatlas.io/version"] == "2",
            "单目标回滚未恢复选定模板")
    if j.mode != "envtest":
        rollout_evidence(j, single_result["id"], name, [j.planes[0]], "single-rollback", baseline)
        j.last_rollback = (name, single_result["id"], baseline)
    if j.browser_rollout:
        j.report.data["browserRollouts"].append(result_browser(j, single_result["id"], 1, 1))
    return {"source": "owned ReplicaSet API fixtures, zero replicas" if j.mode == "envtest" else "Deployment controller",
            "batch": result["id"], "selectedRevisions": ["1", "2"], "thirdTemplatePreserved": True,
            "singleBatch": single_result["id"], "singleRevision": "2", "nodeRolloutObserved": j.mode != "envtest",
            "selectionChannel": "Chromium" if j.browser_rollout else "HTTPS API"}


def scale_rollback(j):
    name, batch, before = j.last_rollback
    p, ns = j.planes[0], j.ns[0]
    original = p.obj("Deployment", ns, name)
    meta = original["metadata"]
    patch = [{"op": "test", "path": "/metadata/uid", "value": meta["uid"]},
             {"op": "test", "path": "/metadata/resourceVersion", "value": meta["resourceVersion"]},
             {"op": "test", "path": "/spec/replicas", "value": 1},
             {"op": "replace", "path": "/spec/replicas", "value": 2}]
    changed = request(p.http, "PATCH", p.endpoint, resource_path("Deployment", ns, name),
                      json=patch, headers={"Content-Type": "application/json-patch+json"}).json()
    require(changed["spec"]["template"] == original["spec"]["template"] and
            changed["metadata"]["generation"] > meta["generation"], "扩容未产生保持原模板的后续代次")
    rollout_evidence(j, batch, name, [p], "after-scale", before, expected_replicas=2)
    last = j.report.data["rollouts"][-1]
    require(last["observedGeneration"] > last["receiptGeneration"], "控制器观察到的代次没有超过原回执")
    if j.browser_rollout:
        from journeys_browser import result_browser
        j.report.data["browserRollouts"].append(result_browser(j, batch, 1, 2))
    return last


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--ready", required=True, type=Path)
    parser.add_argument("--binary", required=True, type=Path)
    parser.add_argument("--environment", required=True, choices=("envtest", "kind", "k3s"))
    parser.add_argument("--runtime-file", type=Path)
    parser.add_argument("--browser", action="store_true", help="使用本机已安装的 Playwright Chromium 验证真实浏览器路径")
    parser.add_argument("--runtime-check", choices=("rollout", "pod-path", "metrics-alerts", "forms", "health"),
                        help="用新验收实例单独复测本项，既有趋势采集服务继续运行")
    args = parser.parse_args()
    args.ready, args.binary = args.ready.resolve(strict=True), args.binary.resolve(strict=True)
    if args.environment != "envtest" and not args.runtime_file:
        parser.error("运行节点需要提供已预载运行镜像的 --runtime-file")
    if args.runtime_check and args.environment == "envtest":
        parser.error("--runtime-check 需要含运行节点的环境")
    if args.runtime_check == "forms" and not args.browser:
        parser.error("forms 路径需要 --browser")
    root = Path(__file__).resolve().parents[2] / ".artifacts" / "dlv-acceptance"
    token = "jr-" + secrets.token_hex(5)
    work = root / ("journeys-" + token)
    work.mkdir(mode=0o700, parents=True, exist_ok=False)
    report = Report(work, token, args.environment, args.binary)
    requirements = ["受控工作节点出现真实 NotReady，负责人可见该节点告警"]
    if args.environment == "envtest":
        requirements += ["2+1+1 个运行节点、真实控制器修订与回滚就绪",
                         "Pod 创建和重启、事件、当前及上次日志、镜像失败及 Job 告警",
                         "真实 Metrics 首样本起两小时趋势、持续阈值触发恢复和无上限对象实测"]
    report.data["externalRequirements"] = requirements
    report.save()
    print(report.path, flush=True)
    rc = 0
    try:
        with ExitStack() as stack:
            j = Journey(stack, args, work, token, report)
            j.browser_rollout = args.browser and args.runtime_check == "rollout"
            try:
                if args.runtime_check:
                    report.run("runtime-cluster-registration", lambda: runtime_connections(j))
                else:
                    report.run("8.1-bulk-import-repair-and-manual", lambda: register(j))
                report.run("8.2-multi-group-and-delegation", lambda: setup_scopes(j))
                common = [
                    ("8.6-form-and-access-api", form_and_access), ("8.7-target-conflicts", namespace_choices),
                    ("8.8-mixed-scope", mixed_scope), ("8.9-rejected-item-and-resend", rejection_and_resend),
                    ("8.10-redaction-and-revocation", history), ("8.3-search-and-diagnostic-scope", search),
                    ("8.11-revision-selection", revisions),
                ]
                if args.runtime_check:
                    common = [("8.11-revision-selection", revisions)] if args.runtime_check == "rollout" else []
                    j.member(j.payments, j.peer, False)
                for case, action in common:
                    try:
                        report.run(case, lambda: action(j))
                    except Exception:
                        rc = 1
                if args.runtime_check == "rollout" and hasattr(j, "last_rollback"):
                    try:
                        report.run("8.11-later-generation-same-template", lambda: scale_rollback(j))
                    except Exception:
                        rc = 1
                if args.browser and args.runtime_check is None:
                    from journeys_browser import browser_paths
                    try:
                        report.run("8.6-8.10-8.11-real-browser", lambda: browser_paths(j))
                    except Exception:
                        rc = 1
                if args.environment == "envtest":
                    from journeys_recovery import lost_receipt
                    report.run("DLV-04-lost-receipt-and-restart", lambda: lost_receipt(j))
                elif args.runtime_check == "forms":
                    from journeys_browser import workload_forms_browser
                    report.run("8.6-five-workloads-real-browser", lambda: workload_forms_browser(j))
                elif args.runtime_check == "health":
                    from journeys_health import health_conditions
                    report.run("8.5-pull-replicas-restarts-and-recovery", lambda: health_conditions(j, workload))
                elif args.runtime_check != "rollout":
                    runtime_checks = []
                    if args.runtime_check != "metrics-alerts":
                        report.run("8.9-real-workloads-start", lambda: start_workloads(j, workload))
                        runtime_checks.extend([
                            ("8.3-runtime-pod-events-current-previous-logs", lambda: runtime_search(j)),
                            ("8.9-ready-and-image-pull-failure", lambda: runtime_mixed_result(j)),
                            ("8.5-job-alert-and-ack", lambda: failed_job(j, workload)),
                        ])
                        if args.browser:
                            from journeys_browser import pod_browser
                            runtime_checks.insert(1, ("8.3-real-browser-home-to-previous-log", lambda: pod_browser(j)))
                    if args.runtime_check != "pod-path":
                        report.run("8.4-memory-probe-start", lambda: memory_probe(j))
                        runtime_checks.extend([
                            ("8.4-unlimited-usage", lambda: unlimited_usage(j)),
                            ("8.4-bounded-memory-trigger-and-recovery", lambda: memory_alert(j)),
                        ])
                    if args.runtime_check is None:
                        runtime_checks.append(("8.4-two-hours-actual-samples", lambda: two_hour_trend(j)))
                    for case, action in runtime_checks:
                        try:
                            report.run(case, action)
                        except Exception:
                            rc = 1
            finally:
                report.run("cleanup-run-owned-resources", j.cleanup)
    except Exception as exc:
        rc = 1
        report.data["runError"] = str(exc) if isinstance(exc, CheckFailed) else type(exc).__name__
    report.data["finishedAt"] = utc()
    report.save()
    return rc


if __name__ == "__main__":
    sys.exit(main())
