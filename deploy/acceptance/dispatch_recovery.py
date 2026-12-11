"""DLV-04 在 K3s-01 的真实撤权、丢回执及重启验收。

Windows、Python 3.10+，依赖 requests、PyYAML、cryptography、psutil。本机 journey
转发须可用。在仓库根目录执行 python -B deploy/acceptance/dispatch_recovery.py。
只使用 ready.json 中的集群 1、两个随机命名空间、临时数据库及回环端口。失败返回
非零并输出脱敏检查名，退出前核对标签与 UID 清理。成功后原子写入专项 JSON。
"""

from collections import Counter
from concurrent.futures import ThreadPoolExecutor, TimeoutError as FutureTimeout
from contextlib import ExitStack, closing
from hashlib import sha256
import json
from pathlib import Path
import secrets
import shutil
import sqlite3
import sys
import tempfile
import threading
import traceback
from urllib.parse import urlsplit

import psutil
import yaml

from dispatch_recovery_proxy import Proxy, identity, marker_hash
from journeys_fixture import (CheckFailed, Journey, Plane, Platform, RUN_LABEL, User,
                              cleanup_runtime, document, object_for, request, require, resource_path, until, utc)


ROOT = Path(__file__).resolve().parents[2]
LAB = ROOT / ".artifacts" / "dlv-acceptance"
BINARY = ROOT / "bin" / "kubeatlas-mvp.exe"
OUT = ROOT / "test-results" / "dlv-20261211" / "k3s-dispatch-recovery.json"
REVOCATION = ("in-flight", "queued-a", "queued-b", "independent-grant")
RECOVERY = ("field-drift", "lost-receipt", "after-restart")


def select_plane(work, token):
    ready = LAB / "k3s-01" / "ready.json"
    forwarding = LAB / "journeys-ready-win.json"
    def first(path):
        rows = json.loads(path.read_text(encoding="utf-8-sig"))
        selected = [r for r in rows if r["cluster"] == 1]
        require(len(rows) == 3 and len(selected) == 1, "专用清单中的集群 1 不唯一")
        return selected[0]
    source, windows = first(ready), first(forwarding)
    require(all(source[k] == windows[k] for k in ("cluster", "name", "kubeSystemUID", "version")) and
            source["version"].startswith("v1.37.3+k3s") and urlsplit(windows["endpoint"]).hostname == "127.0.0.1",
            "Windows 转发资料与 K3s-01 的就绪记录不一致")
    plane = Plane(windows, forwarding.parent, work, 1, "k3s", token)
    require(plane.endpoint == windows["endpoint"] and plane.version == source["version"], "真实版本或入口不符")
    return plane


class DispatchJourney(Journey):
    """只初始化选中的一个 Plane，沿用 Journey 的账号、授权、计划、批次和恢复接口。"""

    def __init__(self, stack, work, plane, binary):
        self.stack, self.planes, self.token = stack, [plane], plane.token
        self.plane = plane
        self.revoked, self.kept = self.token + "-queue", self.token + "-keep"
        self.ns = [self.kept]
        self.resources = {n: self.revoked if n in REVOCATION[:3] else self.kept for n in (*REVOCATION, *RECOVERY)}
        self.seeds = {}
        self.proxy = Proxy(stack, work / "proxy", plane, self.resources)
        self.platform = Platform(work / "platform", binary, [plane])
        stack.callback(self.platform.stop)
        require(8443 not in (urlsplit(self.platform.origin).port, self.proxy.server_port), "需要独立的临时端口")
        self.platform.start()
        self.admin = User(self.platform, "admin", secrets.token_urlsafe(27), bootstrap=True)
        stack.callback(self.admin.http.close)
        cluster = self.admin.call("POST", "/api/clusters", {"name": "K3s-01", "endpoint": self.proxy.endpoint,
                                  "ca": self.proxy.ca, "token": self.proxy.secret}, 201)
        require(cluster["status"] == "connected", "独立平台通过代理接入真实集群失败")
        plane.id = cluster["id"]
        with self.db() as db:
            require(db.execute("SELECT cluster_uid FROM clusters").fetchall()[0][0] == plane.uid,
                    "平台登记的真实集群 UID 不符")
        self.writer, self.observer = self.actor("publisher"), self.actor("observer")
        self.revoked_group = self.group("queue-scope")
        kept_group = self.group("independent-scope")
        self.groups = [self.revoked_group, kept_group]
        for group, ns in zip(self.groups, (self.revoked, self.kept)):
            self.grant(group, plane, ns)
            for actor in (self.writer, self.observer):
                self.member(group, actor)

    def db(self):
        uri = (self.platform.directory / "data" / "kubeatlas.db").as_uri() + "?mode=ro"
        db = sqlite3.connect(uri, uri=True, timeout=5)
        db.row_factory = sqlite3.Row
        return closing(db)

    def stored(self, batch):
        with self.db() as db:
            rows = db.execute("""SELECT id,ordinal,namespace,name,status,reason,marker,prior_uid AS priorUID,
                uid,resource_version AS resourceVersion,history,next_check_ns AS nextCheckNS FROM release_items
                WHERE batch_id=? ORDER BY ordinal""", (batch,)).fetchall()
        result = {}
        for raw in rows:
            row = dict(raw)
            row["markerSHA256"] = marker_hash(row.pop("marker"))
            row["historySHA256"] = sha256(row.pop("history")).hexdigest()
            if row["nextCheckNS"] is not None:
                row["nextCheckNS"] = str(row["nextCheckNS"])
            result[row["name"]] = row
        return result

    def config(self, name):
        return object_for("ConfigMap", name, self.token, self.resources[name],
                          data={"revision": "declared-" + name, "component": "dispatch-acceptance"})

    def batch(self, names):
        docs, choices = [], []
        for ordinal, name in enumerate(names):
            doc = document(self.config(name))
            doc["createOnly"] = name != "lost-receipt"
            docs.append(doc)
            if self.resources[name] != self.ns[0]:
                choices.append({"clusterId": self.plane.id, "ordinal": ordinal, "namespace": self.resources[name]})
        plan = self.plan(self.planes, docs, choices=choices)
        receipt = self.submit(self.writer, plan)
        require(not receipt["skipped"], "批次入队时已有无权项")
        return receipt["id"], plan

    def direct(self, name, expected=200):
        path = resource_path("ConfigMap", self.resources[name], name)
        reply = request(self.plane.http, "GET", self.plane.endpoint, path, (expected,))
        if expected == 404:
            return {"http": 404, "at": utc()}
        obj = reply.json()
        require(obj["kind"] == "ConfigMap" and obj["apiVersion"] == "v1" and
                obj["metadata"]["name"] == name and obj["metadata"]["namespace"] == self.resources[name] and
                obj["metadata"]["labels"].get(RUN_LABEL) == self.token, "独立 GET 的对象或归属标签不符")
        return {"http": 200, "at": utc(), **identity(obj), "data": obj.get("data", {})}

    def scopes(self):
        scopes = self.writer.call("GET", "/api/me/scopes")["clusters"]
        require(len(scopes) == 1 and scopes[0]["clusterId"] == self.plane.id, "发布者集群范围不符")
        return sorted(scopes[0]["namespaces"])


def check_revocation(j):
    first, left, right, independent = REVOCATION
    before = j.scopes()
    require(before == sorted((j.revoked, j.kept)), "撤权前缺少独立的两组授权")
    gate = j.proxy.hold(first, drop=False)
    batch, _ = j.batch(REVOCATION)
    require(gate.committed.wait(25), "首项未取得真实写入响应")
    try:
        committed = j.direct(first)
        pending = j.stored(batch)
        require([v["status"] for v in pending.values()] == ["sending", "pending", "pending", "pending"] and
                pending[first]["markerSHA256"] == committed["markerSHA256"], "撤权前数据库的在途项和三个排队项不符")
        started = threading.Event()
        timing = {}
        def revoke():
            timing["requestedAt"] = utc()
            started.set()
            reply = j.admin.raw("DELETE", f"/api/groups/{j.revoked_group}/members/{j.writer.id}", {}, (204,))
            timing.update(http=reply.status_code, returnedAt=utc())
        with ThreadPoolExecutor(max_workers=1) as pool:
            revoke_call = pool.submit(revoke)
            try:
                require(started.wait(2), "撤权请求没有启动")
                try:
                    revoke_call.result(timeout=.3)
                except FutureTimeout:
                    pass
            finally:
                gate.release.set()
            revoke_call.result(timeout=12)
    finally:
        gate.release.set()
    detail = j.settled(j.observer, batch)
    rows = detail["items"]
    expected = ["submitted", "denied", "denied", "submitted"]
    require([(r["name"], r["status"]) for r in rows] == list(zip(REVOCATION, expected)), "撤权后四项状态不符")
    after = j.scopes()
    visible = j.detail(j.writer, batch)["items"]
    require(after == [j.kept] and [r["name"] for r in visible] == [independent], "撤权后的有效范围或发布历史不符")
    direct = {name: j.direct(name, 404 if name in (left, right) else 200) for name in REVOCATION}
    counts = Counter(w["name"] for w in j.proxy.writes)
    for row in rows:
        name = row["name"]
        if name in (left, right):
            require(row["reason"] == "无权发布" and not row["uid"] and not counts[name], "无权项仍有请求或回执")
        else:
            require(counts[name] == 1 and row["uid"] == direct[name]["uid"] and
                    direct[name]["data"] == j.config(name)["data"] and
                    direct[name]["markerSHA256"] == pending[name]["markerSHA256"], "已授权项的回执或实物不符")
    with j.db() as db:
        audits = [dict(r) for r in db.execute("""SELECT e.id,e.actor_id AS actorID,e.action,e.target_id AS targetID,
            m.account_id AS memberID,e.outcome FROM audit_events e LEFT JOIN member_audit_accounts m ON e.id=m.event_id
            WHERE (e.action='release_dispatch' AND e.target_id IN (SELECT id FROM release_items WHERE batch_id=?))
            OR (e.action='member_remove' AND e.target_id=? AND m.account_id=?) ORDER BY e.id""",
            (batch, j.revoked_group, j.writer.id))]
    order = [("release_dispatch", r["id"], j.writer.id, "denied" if r["status"] == "denied" else "success") for r in rows]
    order.insert(1, ("member_remove", j.revoked_group, j.admin.id, "success"))
    require([(a["action"], a["targetID"], a["actorID"], a["outcome"]) for a in audits] == order,
            "提交、撤销成员资格和后续派发的持久化审计次序不符")
    return {"outcome": "passed", "batchID": batch, "publisherID": j.writer.id, "scopeBefore": before,
            "scopeAfter": after, "revokedGroupID": j.revoked_group, "revocation": timing, "firstCommitGET": committed,
            "sqliteWhileFirstReceiptHeld": {n: r["status"] for n, r in pending.items()},
            "auditInCommitOrder": audits, "publisherVisibleItemsAfterRemoval": [r["name"] for r in visible],
            "items": [{"name": r["name"], "namespace": r["namespace"], "itemID": r["id"], "status": r["status"],
                       "reason": r["reason"], "receiptUID": r["uid"], "platformWriteAttempts": counts[r["name"]],
                       "directGET": direct[r["name"]]} for r in rows]}


def check_recovery(j):
    unknown, confirmed, last = RECOVERY
    seed = j.plane.create(object_for("ConfigMap", confirmed, j.token, j.kept))
    j.seeds[confirmed] = seed["metadata"]["uid"]
    baseline = j.direct(confirmed)
    require(not baseline["markerSHA256"] and not baseline["data"], "用于验证已知 UID 的初始对象不为空")
    drift_gate = j.proxy.hold(unknown, drop=True)
    lost_gate = j.proxy.hold(confirmed, drop=True)
    batch, plan = j.batch(RECOVERY)
    old = j.platform.process
    try:
        require(drift_gate.committed.wait(25), "字段分歧项未落地")
        original = j.direct(unknown)
        require(original["data"] == j.config(unknown)["data"] and original["markerSHA256"], "分歧项初次提交内容不符")
        # 独立夹具仅在实物 UID、版本和旧字段全相符时改一个字段，保留原操作标记。
        patch = [{"op": "test", "path": "/metadata/uid", "value": original["uid"]},
                 {"op": "test", "path": "/metadata/resourceVersion", "value": original["resourceVersion"]},
                 {"op": "test", "path": "/data/revision", "value": original["data"]["revision"]},
                 {"op": "replace", "path": "/data/revision", "value": "changed-by-acceptance-fixture"}]
        request(j.plane.http, "PATCH", j.plane.endpoint, resource_path("ConfigMap", j.kept, unknown),
                json=patch, headers={"Content-Type": "application/json-patch+json"})
        changed = j.direct(unknown)
        require(original["uid"] == changed["uid"] and original["markerSHA256"] == changed["markerSHA256"] and
                original["resourceVersion"] != changed["resourceVersion"] and
                changed["data"] == {**original["data"], "revision": patch[-1]["value"]}, "未形成预期的单字段分歧")
        drift_gate.release.set()
        require(drift_gate.finished.wait(3) and lost_gate.committed.wait(25), "首个回执未丢弃或第二项未实际提交")

        # 仅冻结由 Platform.start 启动的这个子进程，确保原进程不能抢先自行核对。
        # 代理在已收到 K3s 的成功响应后关闭下游 TLS，随后读取原库并终止旧进程。
        require(old.poll() is None, "独立平台意外退出")
        psutil.Process(old.pid).suspend()
        lost_gate.release.set()
        require(lost_gate.finished.wait(3), "代理未在重启前关闭成功回执连接")
        live = j.direct(confirmed)
        before = j.stored(batch)
        require([r["status"] for r in before.values()] == ["uncertain", "sending", "pending"], "重启前持久化状态不符")
        sending = before[confirmed]
        require(sending["priorUID"] == baseline["uid"] == live["uid"] and
                sending["markerSHA256"] == live["markerSHA256"] and live["data"] == j.config(confirmed)["data"] and
                live["resourceVersion"] != baseline["resourceVersion"] and not sending["uid"] and
                not sending["resourceVersion"], "回执缺失时的原 UID、操作标记、已写入字段或原记录不符")
        require(before[unknown]["markerSHA256"] == changed["markerSHA256"] and
                before[unknown]["nextCheckNS"] and not before[unknown]["uid"], "证据不足项缺少延迟核对状态")
        last_before_restart = j.direct(last, 404)
        j.platform.stop()
        stopped = utc()
        require(j.stored(batch) == before, "旧进程退出后的数据库快照发生变化")
    finally:
        drift_gate.release.set()
        lost_gate.release.set()
    j.proxy.generation = 2
    j.platform.start()
    restarted = utc()
    require(old.pid != j.platform.process.pid and old.poll() is not None, "未观察到原进程退出及新进程启动")
    def recovered_and_rechecked():
        stored = j.stored(batch)
        if [v["status"] for v in stored.values()] == ["uncertain", "submitted", "submitted"]:
            if int(stored[unknown]["nextCheckNS"]) > int(before[unknown]["nextCheckNS"]):
                return stored
    after = until(recovered_and_rechecked, "重启后已核对原回执、提交独立项，且不确定项完成一次延迟复核", 100, .5)
    # 在调用发布详情前取只读请求证据，避免把结果页的主动查询算作后台恢复。
    recovery_reads = [r for r in j.proxy.reads if r["platformGeneration"] == 2 and r["upstreamHTTP"] == 200]
    for name, source in ((unknown, changed), (confirmed, live)):
        require(any(r["name"] == name and all(r[k] == source[k] for k in ("uid", "resourceVersion", "markerSHA256"))
                    for r in recovery_reads), "缺少新平台对原 UID 和版本的真实只读复核")
    result = j.detail(j.writer, batch)
    require(result["total"] == 3 and result["submitted"] == 2 and result["pending"] == 1 and result["failed"] == 0,
            "发布结果汇总不符")
    duplicate = j.submit(j.writer, plan)
    require(duplicate["id"] == batch and not duplicate["skipped"], "相同请求未返回已有批次")
    final = {name: j.direct(name) for name in RECOVERY}
    for row in result["items"]:
        name = row["name"]
        require(row["status"] == after[name]["status"] and row["uid"] == after[name]["uid"] and
                yaml.safe_load(row["manifest"]) == j.config(name) and
                all(before[name][k] == after[name][k] for k in ("id", "ordinal", "namespace", "historySHA256", "markerSHA256")),
                "原始发布清单、记录或状态与恢复后的详情不符")
        if name != unknown:
            require(after[name]["uid"] == final[name]["uid"] and after[name]["resourceVersion"] == final[name]["resourceVersion"]
                    and after[name]["markerSHA256"] == final[name]["markerSHA256"] and
                    final[name]["data"] == j.config(name)["data"], "成功回执与线上身份、版本、标记或原字段不符")
    require(after[confirmed]["priorUID"] == baseline["uid"] and
            all(final[confirmed][k] == live[k] and final[unknown][k] == changed[k]
                for k in ("uid", "resourceVersion", "markerSHA256", "data")) and
            not after[unknown]["uid"] and not after[unknown]["resourceVersion"], "恢复后实物被重写或分歧项误得成功回执")
    writes = [w for w in j.proxy.writes if w["name"] in RECOVERY]
    require([(w["name"], w["method"], w["upstreamHTTP"], w["platformGeneration"], w["receipt"]) for w in writes] ==
            [(unknown, "POST", 201, 1, "dropped"), (confirmed, "PATCH", 200, 1, "dropped"),
             (last, "POST", 201, 2, "forwarded")] and
            all(w["requestMarkerSHA256"] == w["markerSHA256"] == after[w["name"]]["markerSHA256"] for w in writes),
            "上游实写次数、丢回执时机或操作标记不符")
    return {"outcome": "passed", "batchID": batch, "originalPID": old.pid, "stoppedAt": stopped,
            "restartedPID": j.platform.process.pid, "restartedAt": restarted, "unchangedDatabaseAfterStop": True,
            "sqliteBeforeRestart": before, "sqliteAfterDelayedRecheck": after,
            "independentGETBeforeRestart": {confirmed: live, unknown: changed, last: last_before_restart},
            "confirmedUpdateBaseline": baseline, "uncertainFixture": {"initialCommitGET": original,
                "directFixturePatchCount": 1, "changedField": "data.revision", "afterFixturePatchGET": changed},
            "backgroundGETsAfterRestart": recovery_reads, "originalManifestsVerifiedViaHTTPS": list(RECOVERY),
            "duplicateSubmitBatchID": duplicate["id"], "independentFinalGET": final,
            "releaseWriteAttempts": dict(Counter(w["name"] for w in writes)),
            "result": {r["name"]: {"status": r["status"], "reason": r["reason"], "receiptUID": r["uid"]}
                       for r in result["items"]}}


def clean(j):
    p = j.plane
    require(p.obj("Namespace", None, "kube-system")["metadata"]["uid"] == p.uid, "清理前集群 UID 变化")
    known = dict(j.seeds)
    for w in j.proxy.writes:
        if w.get("uid"):
            require(known.setdefault(w["name"], w["uid"]) == w["uid"], "同名资源曾出现不同 UID，停止清理")
    removed = []
    for ns, uid in p.namespaces.items():
        meta = p.obj("Namespace", None, ns)["metadata"]
        require(meta["uid"] == uid and meta["labels"].get(RUN_LABEL) == j.token, "命名空间身份变化")
        for name, namespace in j.resources.items():
            if namespace != ns:
                continue
            reply = request(p.http, "GET", p.endpoint, resource_path("ConfigMap", ns, name), (200, 404))
            if reply.status_code == 404:
                continue
            meta = reply.json()["metadata"]
            require(meta["labels"].get(RUN_LABEL) == j.token and meta["uid"] == known.get(name),
                    "ConfigMap 标签或 UID 与原记录不符，保留现场")
            p.remove("ConfigMap", ns, name, meta["uid"])
            j.direct(name, 404)
            removed.append({"namespace": ns, "name": name, "uidPrecondition": meta["uid"], "getAfterDelete": 404})
    cleanup_runtime([p], timeout=180)
    return {"runLabel": {RUN_LABEL: j.token}, "configMaps": removed,
            "namespaces": [{"name": ns, "uidPrecondition": uid, "getAfterDelete": 404} for ns, uid in p.namespaces.items()]}


def main():
    token = "dr-" + secrets.token_hex(6)
    report = {"task": "DLV-04", "run": token, "startedAt": utc(), "binary": "bin/kubeatlas-mvp.exe"}
    with tempfile.TemporaryDirectory(prefix="kubeatlas-dispatch-") as tmp, ExitStack() as stack:
        work = Path(tmp).resolve()
        binary = Path(shutil.copy2(BINARY, work / BINARY.name))
        report["binarySHA256"] = sha256(binary.read_bytes()).hexdigest()
        plane = select_plane(work, token)
        stack.callback(plane.http.close)
        nodes = [{"name": n["metadata"]["name"], "uid": n["metadata"]["uid"],
                  "ready": next(c["status"] for c in n["status"]["conditions"] if c["type"] == "Ready")} for n in plane.nodes]
        require(any(n["ready"] == "True" for n in nodes), "未观察到运行节点")
        report["cluster"] = {"manifest": ".artifacts/dlv-acceptance/k3s-01/ready.json", "cluster": 1,
                             "kubeSystemUID": plane.uid, "gitVersion": plane.version, "nodesAtStart": nodes}
        j = DispatchJourney(stack, work, plane, binary)
        report["ports"] = {"platformLoopback": urlsplit(j.platform.origin).port, "proxyLoopback": j.proxy.server_port}
        try:
            for ns in (j.revoked, j.kept):
                plane.create(object_for("Namespace", ns, token))
            print("K3s-01 and isolated platform ready", token, flush=True)
            report["queuedRevocation"] = check_revocation(j)
            print("Queued revocation passed", flush=True)
            report["receiptRecovery"] = check_recovery(j)
            print("Lost receipt, restart and delayed recheck passed", flush=True)
        finally:
            j.platform.stop()
            j.proxy.close()
            report["cleanup"] = clean(j)
        require(not j.proxy.errors, f"测试代理错误 {dict(Counter(j.proxy.errors))}")
        expected_writes = {n: 1 for n in (REVOCATION[0], REVOCATION[-1], *RECOVERY)}
        require(Counter(w["name"] for w in j.proxy.writes) == expected_writes, "全过程记录到额外写请求")
        require(sha256(BINARY.read_bytes()).hexdigest() == report["binarySHA256"], "最终程序在验收期间已变化")
        report["platformConfigMapWrites"] = j.proxy.writes
        report["unexpectedProxyErrors"] = len(j.proxy.errors)
        report["cleanup"]["platformStopped"] = j.platform.process.poll() is not None
        serialized = json.dumps(report, ensure_ascii=False)
        sensitive = [j.proxy.secret, *plane.auth.values(), j.platform.bootstrap.read_text(encoding="ascii").strip()]
        for actor in (j.admin, j.writer, j.observer):
            sensitive.extend([actor.csrf, *actor.http.cookies.get_dict().values()])
        require(all(v not in serialized for v in sensitive if v) and "-----BEGIN" not in serialized,
                "报告包含凭据材料")
    require(not work.exists(), "临时数据库或凭据目录仍存在")
    report["cleanup"]["privateDirectoryRemoved"] = True
    report.update(outcome="passed", finishedAt=utc())
    with tempfile.NamedTemporaryFile(mode="w", dir=OUT.parent, encoding="utf-8", delete=False) as staged:
        json.dump(report, staged, ensure_ascii=False, indent=2)
        staged.write("\n")
    path = Path(staged.name)
    try:
        path.replace(OUT)
    finally:
        path.unlink(missing_ok=True)
    print(OUT.relative_to(ROOT), flush=True)


if __name__ == "__main__":
    try:
        main()
    except Exception as exc:
        where = [f"{Path(f.filename).name}:{f.lineno}" for f in traceback.extract_tb(exc.__traceback__)
                 if Path(f.filename).parent == Path(__file__).parent]
        print("FAIL", str(exc) if isinstance(exc, CheckFailed) else type(exc).__name__, *where[-4:], flush=True)
        sys.exit(1)
