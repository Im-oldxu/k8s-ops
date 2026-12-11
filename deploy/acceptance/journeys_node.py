"""DLV-04 真实 worker 故障与恢复。仅在本轮专属 K3s Docker 主机、容量测量确认结束后使用。

python3 -B deploy/acceptance/journeys_node.py --ready <ready.json> --runtime <本轮 runtime.json>
--binary <Linux KubeAtlas> --capacity-complete。依赖同 journeys.py 及本机 Docker CLI。
以运行清单内的完整容器 ID、创建标签、主机名、Node UID 和角色核验唯一 worker。
只暂停该 worker，控制面和独立指标采集服务持续运行。异常和中断时也恢复 worker 并核实 Ready。
"""

import argparse
from contextlib import ExitStack
import json
from pathlib import Path
import re
import secrets
import subprocess
import sys
import time

from journeys_fixture import CheckFailed, Plane, Platform, Report, User, require, until, utc
from journeys_runtime import instant


def docker(*args):
    result = subprocess.run(["docker", *args], stdin=subprocess.DEVNULL, capture_output=True, timeout=30)
    require(result.returncode == 0, f"Docker {args[0]} 未成功")
    return result.stdout.decode().strip()


def bind_worker(planes, inventory):
    require(sorted(len(p.nodes) for p in planes) == [1, 1, 2], "未观察到本轮 2+1+1 节点拓扑")
    plane = next(p for p in planes if len(p.nodes) == 2)
    candidates = [n for n in plane.nodes if not any(k in n["metadata"].get("labels", {}) for k in
                  ("node-role.kubernetes.io/control-plane", "node-role.kubernetes.io/master"))]
    require(len(candidates) == 1, "专属双节点集群未找到唯一非控制面节点")
    worker = candidates[0]["metadata"]
    run = inventory["run"]
    require(re.fullmatch(r"dlv-[0-9a-f]+", run) and worker["name"] == run + "-1-agent", "worker 标识与创建清单不符")
    fmt = '{{.Id}} {{.Name}} {{.State.Running}} {{.State.Paused}} {{index .Config.Labels "dlv.run"}} {{.Config.Hostname}}'
    matched = []
    for cid in inventory["containers"]:
        require(re.fullmatch(r"[0-9a-f]{64}", cid), "运行清单中的容器 ID 无效")
        fields = docker("inspect", "--format", fmt, cid).split()
        if fields == [cid, "/" + worker["name"], "true", "false", run, worker["name"]]:
            matched.append(cid)
    require(len(matched) == 1, "找不到本轮标签、容器 ID、主机名均匹配的运行中 worker")
    return plane, worker, matched[0]


def node_fault(plane, node, cid, owner, member, set_whole, report):
    timeline = []
    def record(event, **extra):
        timeline.append({"event": event, "at": utc(), **extra})
        report.data["observations"] = timeline
        report.save()
    def ready():
        obj = plane.get("/api/v1/nodes/" + node["name"])
        require(obj["metadata"]["uid"] == node["uid"], "同名 Node UID 已变化")
        c = next(c for c in obj["status"]["conditions"] if c["type"] == "Ready")
        return c["status"], c["lastTransitionTime"]
    def alerts(actor, status):
        cursor = 0
        while True:
            response = actor.call("GET", "/api/alerts", params={"clusterId": plane.id, "status": status, "limit": 100, "offset": cursor})
            rows = response["items"]
            match = next((x for x in rows if x["uid"] == node["uid"] and x["rule"] == "node-not-ready"), None)
            if match or not rows or cursor + len(rows) >= response["total"]:
                return match
            cursor += len(rows)
    require(ready()[0] == "True" and not alerts(owner, "active"), "故障前 worker 未就绪或已有活动节点告警")
    # 等待产品完成首次真实节点快照，原 UID 需在故障前已可见。
    until(lambda: any(a["kind"] == "Node" and a["state"] == "current" for a in
          owner.call("GET", "/api/overview", params={"clusterId": plane.id})["clusters"][0]["resources"]),
          "负责人平台节点快照")
    record("healthy", nodeUID=node["uid"], nodeName=node["name"], containerID=cid)
    alarm = None
    try:
        docker("pause", cid)
        record("worker-paused")
        def changed():
            status, at = ready()
            return (status, at) if status in ("False", "Unknown") else None
        state, change = until(changed, "真实 Node Ready 转为 False 或 Unknown", 170, 2)
        record("node-not-ready", ready=state, kubernetesTransitionTime=change)
        require(not alerts(owner, "active"), "首次未就绪观测时已出现告警，无法核实五分钟窗口")
        alarm = until(lambda: alerts(owner, "active"), "负责人告警中心出现同 UID 节点活动告警", 400, 4)
        duration = (instant(alarm["triggeredAt"]) - instant(alarm["startedAt"])).total_seconds()
        require(duration >= 300 and alarm["kind"] == "Node", "触发时窗不足五分钟或告警身份不符")
        require(not alerts(member, "active"), "命名空间成员收到集群节点告警")
        overview = owner.call("GET", "/api/overview", params={"clusterId": plane.id})["clusters"][0]
        limited = member.call("GET", "/api/overview", params={"clusterId": plane.id})["clusters"][0]
        require(node["name"] in overview.get("unreadyNodes", []) and "unreadyNodes" not in limited,
                "首页节点可见范围与负责人及命名空间角色不符")
        target = {"clusterId": plane.id, "kind": "Node", "name": alarm["name"], "uid": alarm["uid"]}
        detail = owner.call("GET", "/api/diagnostics/resource", params=target)
        require(detail["uid"] == node["uid"] and detail["instance"] == "observed", "负责人未能从告警定位原 Node")
        member.call("GET", "/api/diagnostics/resource", params=target, code=404)
        member.call("POST", f"/api/alerts/{alarm['id']}/ack", {}, 404)
        owner.call("POST", f"/api/alerts/{alarm['id']}/ack", {}, 204)
        record("alert-visible", alertID=alarm["id"], sourceStartedAt=alarm["startedAt"], triggeredAt=alarm["triggeredAt"],
               triggerDelaySeconds=duration, ownerActive=True, ownerNodeDetailUID=detail["uid"],
               namespaceMemberActive=False, namespaceMemberAckHTTP=404, namespaceMemberNodeDetailHTTP=404)
        set_whole(False)
        require(not alerts(owner, "active"), "撤销整集群授权后原会话仍可见节点告警")
        owner.call("GET", "/api/diagnostics/resource", params=target, code=404)
        owner.call("POST", f"/api/alerts/{alarm['id']}/ack", {}, 404)
        view = owner.call("GET", "/api/overview", params={"clusterId": plane.id})["clusters"][0]
        require("unreadyNodes" not in view and all(r["kind"] != "Node" for r in view["resources"]),
                "撤销整集群授权后首页仍显示节点")
        record("whole-scope-revoked", sameSession=True, namespaceScopeRetained=True, alertVisible=False,
               overviewNodeVisible=False, nodeDetailHTTP=404, ackHTTP=404)
        set_whole(True)
        visible = alerts(owner, "active")
        require(visible and visible["id"] == alarm["id"] and visible.get("acknowledgedAt"), "重新授权后未见原已确认告警")
        record("whole-scope-restored", alertID=visible["id"], acknowledged=True)
    finally:
        # 包括 pause 已由 Docker 接受、但客户端未收到回执的情况。
        paused = docker("inspect", "--format", "{{.State.Paused}}", cid)
        if paused == "true":
            docker("unpause", cid)
        record("worker-resumed", dockerPaused=docker("inspect", "--format", "{{.State.Paused}}", cid))
        final = until(lambda: (s if (s := ready())[0] == "True" else None), "恢复后原 worker UID Ready", 180, 2)
        record("node-ready", kubernetesTransitionTime=final[1], ready=final[0])
    recovered = until(lambda: alerts(owner, "recovered"), "同一告警实例在 worker 恢复后结束", 90, 2)
    require(recovered["id"] == alarm["id"] and recovered.get("acknowledgedAt") and recovered.get("recoveredAt"),
            "恢复的告警实例或确认结果不匹配")
    record("alert-recovered", alertID=alarm["id"], recoveredAt=recovered["recoveredAt"])
    return {"nodeUID": node["uid"], "alertID": alarm["id"], "events": len(timeline), "workerReadyAfter": True}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ("ready", "runtime", "binary"):
        parser.add_argument("--" + name, type=Path, required=True)
    parser.add_argument("--capacity-complete", action="store_true", required=True, help="已与本轮容量测量负责人协调结束")
    args = parser.parse_args()
    ready, runtime, binary = (p.resolve(strict=True) for p in (args.ready, args.runtime, args.binary))
    require(ready.parent == runtime.parent, "节点创建清单与控制面清单须来自同一轮环境")
    token = "jr-" + secrets.token_hex(5)
    work = Path(__file__).resolve().parents[2] / ".artifacts" / "dlv-acceptance" / ("journeys-node-" + token)
    work.mkdir(mode=0o700, parents=True)
    report = Report(work, token, "k3s-worker", binary)
    print(report.path, flush=True)
    try:
        with ExitStack() as stack:
            planes = [Plane(row, ready.parent, work, i, "k3s", token)
                      for i, row in enumerate(json.loads(ready.read_text()), 1)]
            require(len({p.uid for p in planes}) == 3, "清单未标识三个独立集群")
            for p in planes:
                stack.callback(p.http.close)
            plane, node, cid = bind_worker(planes, json.loads(runtime.read_text()))
            platform = Platform(work / "platform", binary, [plane])
            stack.callback(platform.stop)
            platform.start()
            admin = User(platform, "admin", secrets.token_urlsafe(27), bootstrap=True)
            stack.callback(admin.http.close)
            added = admin.call("POST", "/api/clusters", {"name": "node-test", "endpoint": plane.endpoint, **plane.auth}, 201)
            require(added["status"] == "connected", "独立告警实例无法连接双节点集群")
            plane.id = added["id"]
            actors, groups = [], []
            for name, scope in (("owner", {"scope": "cluster"}), ("limited", {"scope": "namespace", "namespace": token})):
                password = secrets.token_urlsafe(27)
                admin.call("POST", "/api/accounts", {"username": name, "password": password}, 201)
                actor = User(platform, name, password)
                stack.callback(actor.http.close)
                actors.append(actor)
                group = admin.call("POST", "/api/groups", {"name": name}, 201)["id"]
                groups.append(group)
                admin.call("PUT", f"/api/groups/{group}/scopes/{plane.id}", scope, 204)
                admin.call("PUT", f"/api/groups/{group}/members/{actor.id}", {}, 204)
            owner, member = actors
            admin.call("PUT", f"/api/groups/{groups[1]}/members/{owner.id}", {}, 204)
            def set_whole(grant):
                admin.call("PUT" if grant else "DELETE", f"/api/groups/{groups[0]}/members/{owner.id}", {}, 204)
            report.run("8.5-real-worker-notready-alert-visibility-and-recovery",
                       lambda: node_fault(plane, node, cid, owner, member, set_whole, report))
    except Exception as exc:
        report.data["runError"] = str(exc) if isinstance(exc, CheckFailed) else type(exc).__name__
        return 1
    finally:
        report.data["finishedAt"] = utc()
        report.save()
    return 0


if __name__ == "__main__":
    sys.exit(main())
