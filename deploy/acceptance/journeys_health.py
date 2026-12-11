"""在本轮命名空间实际制造镜像拉取失败、副本不足、容器重启，再核对同一告警实例的恢复。"""

from journeys_fixture import document, object_for, require, until, utc
from journeys_runtime import details, instant


def health_conditions(j, workload):
    p, ns = j.planes[0], j.ns[0]
    bad, bouncing = j.token + "-pull", j.token + "-restarts"
    dep = workload(j, "Deployment", bad, image=f"127.0.0.1:1/{j.token}/unavailable:v1", replicas=1)
    dep["spec"]["template"]["spec"]["containers"][0]["imagePullPolicy"] = "Always"
    batch = j.accepted(j.writer, j.plan([p], [document(dep)]))
    dep_uid = batch["items"][0]["uid"]
    command = """set -eu
n=0
if [ -f /runs/count ]; then read n </runs/count; fi
if [ "$n" -lt 3 ]; then echo "$((n+1))" >/runs/count; sleep 18; exit 19; fi
exec sleep 1200"""
    probe = p.create(object_for("Pod", bouncing, j.token, ns, spec={"restartPolicy": "Always",
        "automountServiceAccountToken": False, "volumes": [{"name": "runs", "emptyDir": {}}],
        "containers": [{"name": "probe", "image": j.image, "imagePullPolicy": "Never", "command": ["/bin/sh", "-c", command],
                        "volumeMounts": [{"name": "runs", "mountPath": "/runs"}]}]}))
    pod_uid = probe["metadata"]["uid"]
    observed = {"nodeBacked": True, "kubeSystemUID": p.uid, "namespace": ns, "batch": batch["id"],
                "deploymentUID": dep_uid, "restartPodUID": pod_uid, "restartCounts": [], "active": {}}
    j.report.data["conditionAlerts"] = observed
    active = observed["active"]
    def evaluate():
        restart_pod = p.obj("Pod", ns, bouncing)
        require(restart_pod["metadata"]["uid"] == pod_uid, "重启探针 Pod 的 UID 已变化")
        statuses = restart_pod.get("status", {}).get("containerStatuses", [])
        if statuses:
            count = statuses[0]["restartCount"]
            if not observed["restartCounts"] or count != observed["restartCounts"][-1]["count"]:
                observed["restartCounts"].append({"at": utc(), "count": count})
        if "pullPodUID" not in observed:
            owned = details(j.peer, p, "Deployment", ns, bad, dep_uid)["pods"]
            for item in owned:
                obj = details(j.peer, p, "Pod", ns, item["name"], item["uid"])
                reason = next((c.get("reason") for c in obj["containers"] if c.get("reason") in ("ErrImagePull", "ImagePullBackOff")), None)
                if reason:
                    observed.update(pullPodUID=item["uid"], pullReason=reason, pullPodEvents=len(obj["events"]))
                    break
        expected = {"image-pull-failed": observed.get("pullPodUID"), "insufficient-replicas": dep_uid, "pod-restarts": pod_uid}
        rows = j.peer.call("GET", "/api/alerts", params={"status": "active", "clusterId": p.id, "limit": 100})["items"]
        for a in rows:
            rule = a["rule"]
            if expected.get(rule) != a["uid"] or a["namespace"] != ns:
                continue
            delay = (instant(a["triggeredAt"]) - instant(a["startedAt"])).total_seconds()
            require(rule == "pod-restarts" or delay >= 300, "状态未持续五分钟即触发 " + rule)
            if rule in active:
                require(active[rule]["id"] == a["id"], "同一次持续异常产生重复活动告警")
            else:
                active[rule] = {"id": a["id"], "uid": a["uid"], "startedAt": a["startedAt"], "triggeredAt": a["triggeredAt"],
                                "triggerDelaySeconds": delay}
        j.report.save()
        return len(active) == 3
    until(evaluate, "真实拉取失败、副本不足与五分钟内新增三次重启均产生站内告警", 780, 4)
    counts = observed["restartCounts"]
    third = next((s for s in counts if s["count"] >= 3), None)
    require(counts[0]["count"] == 0 and third and (instant(third["at"]) - instant(counts[0]["at"])).total_seconds() <= 300,
            "实际重启计数未证实五分钟内增加三次")
    fixed = workload(j, "Deployment", bad, replicas=1)
    fixed["spec"]["template"]["spec"]["containers"][0]["command"] = ["/bin/sh", "-c", "exec sleep 1200"]
    repaired = j.accepted(j.writer, j.plan([p], [document(fixed)]))
    require(repaired["items"][0]["uid"] == dep_uid, "镜像修正更换了 Deployment 实例")
    until(lambda: "新版副本就绪 1/1" in j.detail(j.peer, repaired["id"])["items"][0]["progress"], "修正镜像后真实副本恢复", 420, 3)
    def recovered():
        rows = j.peer.call("GET", "/api/alerts", params={"status": "recovered", "clusterId": p.id, "limit": 100})["items"]
        found = {a["rule"]: {"id": a["id"], "at": a["recoveredAt"]} for a in rows
                 if a["rule"] in active and active[a["rule"]]["id"] == a["id"] and a.get("recoveredAt")}
        return found if len(found) == len(active) else None
    observed["recovered"] = until(recovered, "原三个状态告警各自恢复", 420, 4)
    return observed
