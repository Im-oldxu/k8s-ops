"""DLV-04 的节点、容器、事件、日志和真实指标验收。由 journeys.py 的运行节点模式调用。

使用节点已缓存的 shell 镜像。只在本轮命名空间运行短时作业及有资源上限的负载。
证据取自平台 HTTPS API。检查结束后由入口按本轮 UID 清理。
"""

import base64
from datetime import datetime
import json
import re
from statistics import median
import time

from journeys_fixture import document, object_for, request, require, resource_path, until


def details(actor, plane, kind, namespace, name, uid):
    return actor.call("GET", "/api/diagnostics/resource", params={"clusterId": plane.id, "kind": kind,
                      "namespace": namespace, "name": name, "uid": uid})


def start_workloads(j, build):
    first, second = j.planes[:2]
    name = j.token + "-orders-runtime"
    good = build(j, "Deployment", name, replicas=1)
    pod = good["spec"]["template"]["spec"]
    workers = [n for n in first.get("/api/v1/nodes")["items"] if "node-role.kubernetes.io/control-plane" not in n["metadata"]["labels"]]
    if len(workers) == 1:
        pod["nodeSelector"] = {"kubernetes.io/hostname": workers[0]["metadata"]["labels"]["kubernetes.io/hostname"]}
    pod["volumes"] = [{"name": "runs", "emptyDir": {}}]
    app = pod["containers"][0]
    app["volumeMounts"] = [{"name": "runs", "mountPath": "/journey"}]
    # 第一次运行确实退出，重启后 emptyDir 内的文件仍存在，当前和上次日志内容可独立核验。
    app["command"] = ["/bin/sh", "-c", f"""
        if [ ! -f /journey/started ]; then
            touch /journey/started
            echo previous-{j.token}
            exit 17
        fi
        echo current-{j.token}
        while :; do sleep 60; done
    """]
    bad = build(j, "Deployment", name, image=f"127.0.0.1:1/{j.token}/missing:v1", replicas=1)
    bad["spec"]["template"]["spec"]["containers"][0]["imagePullPolicy"] = "Always"
    result = j.accepted(j.writer, j.plan([first, second], [document(good, targets=[first]), document(bad, targets=[second])]))
    j.runtime_batch, j.runtime_name = result["id"], name
    return {"batch": result["id"], "submitted": result["submitted"], "targets": [first.id, second.id]}


def runtime_search(j):
    first, second = j.planes[:2]
    path = "/api/diagnostics/search"
    query = {"kind": "Deployment", "q": j.runtime_name}
    def same_name():
        rows = j.writer.call("GET", path, params=query)
        return rows["items"] if rows["total"] == 2 else None
    rows = until(same_name, "两集群的同名实际工作负载进入搜索结果")
    require({r["clusterId"] for r in rows} == {first.id, second.id} and
            j.peer.call("GET", path, params=query)["total"] == 1, "实际工作负载搜索权限错误")
    selected = next(r for r in rows if r["clusterId"] == first.id)
    def restarted():
        dep = details(j.writer, first, "Deployment", j.ns[0], j.runtime_name, selected["uid"])
        return next((p for p in dep["pods"] if (p.get("restarts") or 0) >= 1 and p["status"]["phase"] == "Running"), None)
    pod = until(restarted, "真实 Pod 完成首次退出并由 kubelet 重启", 540, 2)
    def events():
        value = details(j.writer, first, "Pod", j.ns[0], pod["name"], pod["uid"])
        return value if value["events"] and any(c["name"] == "app" and c.get("ready") for c in value["containers"]) else None
    observed = until(events, "目标 Pod 的真实事件与就绪容器", 90)
    event_uids = {e["metadata"]["uid"] for e in first.get(f"/api/v1/namespaces/{j.ns[0]}/events",
                  params={"fieldSelector": "involvedObject.uid=" + pod["uid"]})["items"]}
    require(set(e["uid"] for e in observed["events"]).issubset(event_uids), "页面事件不属于所选 Pod 实例")
    j.runtime_pod = pod
    evidence = {"selectedCluster": first.id, "podUID": pod["uid"], "restarts": pod["restarts"],
                "verifiedEvents": len(observed["events"]), "logs": {}}
    j.report.data["runtimePod"] = evidence
    j.report.save()
    for previous, expected, excluded in ((False, "current-", "previous-"), (True, "previous-", "current-")):
        key = "previous" if previous else "current"
        params = {"container": "app", "previous": str(previous).lower()}
        upstream = first.http.get(first.endpoint + f"/api/v1/namespaces/{j.ns[0]}/pods/{pod['name']}/log",
                                  params={**params, "tailLines": 20}, timeout=15, allow_redirects=False)
        evidence["logs"][key] = {"upstreamHTTP": upstream.status_code,
                                 "upstreamMarkerMatched": (expected + j.token).encode() in upstream.content}
        def log_read():
            response = j.writer.raw("GET", f"/api/inspection/clusters/{first.id}/namespaces/{j.ns[0]}/pods/{pod['name']}/logs",
                                    expected=(200, 409, 410, 502, 503), params={**params, "uid": pod["uid"]})
            evidence["logs"][key]["platformHTTP"] = response.status_code
            j.report.save()
            return response if response.status_code == 200 else None
        stream = until(log_read, f"真实 {key} 容器日志", 75, 3)
        frames = [json.loads(line) for line in stream.iter_lines() if line]
        data = b"".join(base64.b64decode(f["data"], validate=True) for f in frames if f["type"] == "data")
        require(frames[0]["type"] == "open" and frames[-1].get("reason") == "eof" and
                (expected + j.token).encode() in data and (excluded + j.token).encode() not in data,
                "当前与上次日志流的内容或结束原因不匹配")
        evidence["logs"][key]["platformMarkerMatched"] = True
        j.report.save()
    return evidence


def runtime_mixed_result(j):
    first, second = j.planes[:2]
    def images():
        rows = {r["clusterId"]: r for r in j.detail(j.writer, j.runtime_batch)["items"]}
        bad = details(j.writer, second, "Deployment", j.ns[1], j.runtime_name, rows[second.id]["uid"])
        if "新版副本就绪 1/1" not in rows[first.id]["progress"] or "新版副本就绪 0/1" not in rows[second.id]["progress"]:
            return None
        for p in bad["pods"]:
            pod = details(j.writer, second, "Pod", j.ns[1], p["name"], p["uid"])
            reasons = [c.get("reason") for c in pod["containers"]]
            if pod["events"] and any(r in ("ErrImagePull", "ImagePullBackOff") for r in reasons):
                return rows, pod, [r for r in reasons if r]
    rows, pod, reasons = until(images, "同一结果页的新副本就绪与真实镜像拉取失败", 240, 2)
    j.peer.call("GET", "/api/diagnostics/resource", params={"clusterId": second.id, "namespace": j.ns[1],
                "name": pod["name"], "uid": pod["uid"], "kind": "Pod"}, code=404)
    return {"batch": j.runtime_batch, "progress": [rows[p.id]["progress"] for p in (first, second)],
            "containerReasons": reasons, "failedPodEvents": len(pod["events"]), "restrictedPodHTTP": 404}


def failed_job(j, build):
    p = j.planes[0]
    ns = j.ns[0]
    name = j.token + "-failed"
    job = build(j, "Job", name)
    job["spec"].update(suspend=False, backoffLimit=0)
    job["spec"]["template"]["spec"]["containers"][0]["command"] = ["/bin/sh", "-c", "exit 23"]
    result = j.accepted(j.writer, j.plan([p], [document(job)]))
    uid = result["items"][0]["uid"]
    def failed():
        detail = details(j.writer, p, "Job", ns, name, uid)
        return detail if detail["status"]["phase"] == "Failed" and detail["pods"] else None
    job_status = until(failed, "控制器确认 Job 终态", 360, 2)
    def alert():
        rows = j.writer.call("GET", "/api/alerts", params={"clusterId": p.id, "status": "active", "limit": 100})
        return next((a for a in rows["items"] if a["rule"] == "job-failed" and a["uid"] == uid), None)
    alarm = until(alert, "原 Job UID 的失败告警", 90, 2)
    home = j.peer.call("GET", "/api/alerts", params={"clusterId": p.id, "status": "all", "limit": 3})
    require(any(a["id"] == alarm["id"] for a in home["items"]), "命名空间成员的首页告警摘要未显示本轮失败 Job")
    linked = details(j.peer, p, alarm["kind"], alarm["namespace"], alarm["name"], alarm["uid"])
    event_uids = {e["metadata"]["uid"] for e in p.get(f"/api/v1/namespaces/{ns}/events",
                  params={"fieldSelector": "involvedObject.uid=" + uid})["items"]}
    linked_events = [e["uid"] for e in linked["events"]]
    require(linked_events and set(linked_events).issubset(event_uids), "从成员告警定位的 Job 缺少同 UID 关联事件")
    j.writer.call("POST", f"/api/alerts/{alarm['id']}/ack", {}, 204)
    require(alert().get("acknowledgedAt"), "站内告警未保存个人确认")
    return {"batch": result["id"], "jobUID": uid, "jobPhase": job_status["status"]["phase"],
            "ownedPods": len(job_status["pods"]), "alertID": alarm["id"], "rule": alarm["rule"],
            "triggerDelaySeconds": (instant(alarm["triggeredAt"])-instant(alarm["startedAt"])).total_seconds(),
            "namespaceMemberHomeAlertID": alarm["id"], "verifiedJobEventUIDs": linked_events, "acknowledged": True}


def instant(value):
    value = re.sub(r"\.(\d+)", lambda match: "." + match[1][:6].ljust(6, "0"), value)
    return datetime.fromisoformat(value.replace("Z", "+00:00"))


def metric_source_times(points):
    return [instant(p["at"]) for p in points]


def sample_evidence(points):
    times = metric_source_times(points)
    require(times and all(a < b for a, b in zip(times, times[1:])), "趋势样本时间重复或乱序")
    intervals = [(b - a).total_seconds() for a, b in zip(times, times[1:])]
    gaps = [i for i, diff in enumerate(intervals, start=1) if diff > 90]
    # 单节点 UID、单来源序列的每处缺测应与平台绘制的断点一致。
    require(gaps == [i for i, v in enumerate(points) if i and v.get("breakBefore")], "90 秒缺测与趋势断点不一致")
    span = (times[-1] - times[0]).total_seconds()
    return {"samples": len(points), "firstAt": points[0]["at"], "lastAt": points[-1]["at"], "gaps": len(gaps),
            "spanSeconds": span, "samplesPerHour": len(points) * 3600 / span if span else None,
            "expectedAt60Seconds": 1 + round(span / 60),
            "gapIntervals": [{"from": points[i-1]["at"], "to": points[i]["at"], "seconds": intervals[i-1]} for i in gaps],
            "medianIntervalSeconds": median(intervals) if intervals else None}


def collect_trend(actor, p, on_sample=None):
    """按同一节点首末样本的真实跨度验收两小时趋势，同时核对 90 秒缺样断点。"""
    node = next(n for n in p.nodes if any(k in n["metadata"].get("labels", {}) for k in
                ("node-role.kubernetes.io/control-plane", "node-role.kubernetes.io/master"))
                and any(c["type"] == "Ready" and c["status"] == "True" for c in n.get("status", {}).get("conditions", [])))
    query = {"kind": "Node", "targetClusterId": p.id, "uid": node["metadata"]["uid"]}
    def samples():
        reply = actor.raw("GET", "/api/inspection/metrics", expected=(200, 404), params=query)
        if reply.status_code == 404:
            return None
        value = reply.json()
        if not all(value[k]["current"] and value[k]["points"] for k in ("cpu", "memory")):
            return None
        evidence = {k: sample_evidence(value[k]["points"]) for k in ("cpu", "memory")}
        evidence["nodeUID"] = node["metadata"]["uid"]
        if on_sample:
            on_sample(evidence)
        return evidence
    # 指标服务可能在平台接入后才就绪。持续使用同一个平台实例，保留已采到的来源时间。
    while not samples():
        time.sleep(15)
    def spanning():
        value = samples()
        if value and all(value[k]["spanSeconds"] >= 7200 and value[k]["medianIntervalSeconds"] <= 90
                         for k in ("cpu", "memory")):
            return value
    return until(spanning, "同一节点 CPU 和内存的完整两小时来源时间窗口", 7950, 20)


def two_hour_trend(j):
    return collect_trend(j.owner, j.planes[0])


def memory_probe(j):
    plane, ns = j.planes[0], j.ns[0]
    name = j.token + "-memory"
    switch = plane.create(object_for("ConfigMap", name, j.token, ns, data={"mode": "hold"}))
    base = {"image": j.image, "imagePullPolicy": "Never"}
    hold = """set -eu
dd if=/dev/zero of=/usage/sample bs=65536 count=448 status=none
i=0
while [ "$(cat /control/mode)" = hold ] && [ "$i" -lt 360 ]; do sleep 5; i=$((i+1)); done
: > /usage/sample
exec sleep 3600"""
    bounded = {**base, "name": "bounded", "resources": {"limits": {"memory": "32Mi"}},
               "command": ["/bin/sh", "-c", hold],
               "volumeMounts": [{"name": "usage", "mountPath": "/usage"},
                                {"name": "control", "mountPath": "/control", "readOnly": True}]}
    unlimited = {**base, "name": "unlimited", "command": ["/bin/sh", "-c", "exec sleep 3600"]}
    pod = plane.create(object_for("Pod", name, j.token, ns, spec={"restartPolicy": "Never",
        "containers": [bounded, unlimited], "automountServiceAccountToken": False,
        "volumes": [{"name": "usage", "emptyDir": {"medium": "Memory", "sizeLimit": "30Mi"}},
                    {"name": "control", "configMap": {"name": name}}]}))
    j.metric_pod, j.metric_switch = pod["metadata"], switch["metadata"]
    return {"podUID": j.metric_pod["uid"], "namespace": ns, "memoryLimitBytes": 32 * 1024**2,
            "kubeSystemUID": plane.uid, "containers": ["bounded", "unlimited"]}


def container_metrics(j, container):
    plane = j.planes[0]
    query = {"kind": "Pod", "targetClusterId": plane.id, "namespace": j.ns[0],
             "uid": j.metric_pod["uid"], "container": container}
    reply = j.writer.raw("GET", "/api/inspection/metrics", expected=(200, 404), params=query)
    return reply.json() if reply.status_code == 200 else None


def memory_alert(j):
    plane, ns = j.planes[0], j.ns[0]
    uid = j.metric_pod["uid"]
    def matches(item):
        return (item["uid"] == uid and item["rule"] == "memory" and item.get("container") == "bounded"
                and item["namespace"] == ns and item["kind"] == "Pod")
    def alerts(actor, status, limit=100):
        data = actor.call("GET", "/api/alerts", params={"clusterId": plane.id, "status": status, "limit": limit})
        return [a for a in data["items"] if matches(a)]
    def update():
        result = container_metrics(j, "bounded")
        if result and result["memory"]["points"]:
            j.report.data["boundedMemory"] = {"podUID": uid, "points": result["memory"]["points"]}
            j.report.save()
        return alerts(j.writer, "active")
    rows = until(update, "有内存上限的容器连续五分钟超限，告警中心出现一条活动告警", 1020, 6)
    require(len(rows) == 1, "同一容器本次内存超限产生多条活动告警")
    active = rows[0]
    first, fired = instant(active["startedAt"]), instant(active["triggeredAt"])
    series = [v for v in j.report.data["boundedMemory"]["points"] if first <= instant(v["at"]) <= fired]
    require(series and instant(series[0]["at"]) == first and instant(series[-1]["at"]) == fired and
            (fired - first).total_seconds() >= 300 and all(
                v.get("capacity") == 32 * 1024**2 and v["value"] >= .85 * v["capacity"] for v in series) and
            sample_evidence(series)["gaps"] == 0, "超限持续时间、实际用量、容器上限或采样连续性不匹配")
    home = alerts(j.writer, "all", 3)
    require(any(a["id"] == active["id"] for a in home), "首页告警摘要未展示相同告警")
    j.writer.call("POST", f"/api/alerts/{active['id']}/ack", {}, 204)
    acknowledged = alerts(j.writer, "active")
    peer = alerts(j.peer, "active")
    require(len(acknowledged) == len(peer) == 1 and acknowledged[0]["id"] == peer[0]["id"] == active["id"] and
            acknowledged[0].get("acknowledgedAt") and not peer[0].get("acknowledgedAt"),
            "个人确认后活动状态或同事确认状态不符")
    switch = j.metric_switch
    patch = [{"op": "test", "path": "/metadata/uid", "value": switch["uid"]},
             {"op": "test", "path": "/metadata/resourceVersion", "value": switch["resourceVersion"]},
             {"op": "replace", "path": "/data/mode", "value": "release"}]
    request(plane.http, "PATCH", plane.endpoint, resource_path("ConfigMap", ns, switch["name"]),
            json=patch, headers={"Content-Type": "application/json-patch+json"})
    recovered = until(lambda: next((a for a in alerts(j.writer, "recovered") if a["id"] == active["id"]), None),
                      "释放内存后同一告警实例已恢复", 360, 5)
    require(recovered.get("acknowledgedAt") and recovered.get("recoveredAt"), "确认或恢复时间缺失")
    points = container_metrics(j, "bounded")["memory"]["points"]
    low = next((v for v in points if instant(v["at"]) == instant(recovered["recoveredAt"])), None)
    require(low and low["value"] < .85 * low["capacity"], "恢复时刻没有实际低于阈值的样本")
    j.report.data["boundedMemory"]["points"] = points
    return {"podUID": uid, "container": "bounded", "alertID": active["id"], "homeAlertID": home[0]["id"],
            "sameAlertActiveAfterAck": True, "otherMemberAcknowledged": False, "triggerDelaySeconds": (fired-first).total_seconds(),
            "highSamples": len(series), "highMinimumRatio": min(v["value"]/v["capacity"] for v in series),
            "lowRatio": low["value"]/low["capacity"], "acknowledgedAt": recovered["acknowledgedAt"],
            "recoveredAt": recovered["recoveredAt"]}


def unlimited_usage(j):
    def source():
        result = container_metrics(j, "unlimited")
        return result if result and all(result[k]["current"] and result[k]["points"] for k in ("cpu", "memory")) else None
    result = until(source, "无上限容器的真实用量", 300, 5)
    for kind in ("cpu", "memory"):
        require(all("capacity" not in pt for pt in [result[kind]["current"], *result[kind]["points"]]),
                "无上限容器指标含配额分母")
    alerts = j.writer.call("GET", "/api/alerts", params={"clusterId": j.planes[0].id, "limit": 100})
    uid = j.metric_pod["uid"]
    require(not any(a["source"] == "metric" and a["uid"] == uid and a.get("container") == "unlimited"
                    for a in alerts["items"]), "无上限容器产生阈值告警")
    return {"podUID": uid, "container": "unlimited", "memory": result["memory"]["current"],
            "cpu": result["cpu"]["current"], "memoryTrendSamples": len(result["memory"]["points"])}
