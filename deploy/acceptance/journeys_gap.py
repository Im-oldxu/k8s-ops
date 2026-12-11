"""独立验收实例轮换至无 Metrics 读取权的临时身份，核验真实缺测、恢复与浏览器断线。"""

from datetime import datetime, timezone

from journeys_fixture import cleanup_runtime, object_for, request, require, resource_path, until
from journeys_runtime import instant, sample_evidence


def reader_without_metrics(plane, work):
    tag = plane.token
    plane.create(object_for("Namespace", tag, tag))
    plane.create(object_for("ServiceAccount", tag, tag, tag, automountServiceAccountToken=False))
    plane.create(object_for("ClusterRole", tag, tag, rules=[
        {"apiGroups": [""], "resources": ["namespaces", "nodes", "pods", "events"], "verbs": ["get", "list", "watch"]},
        {"apiGroups": ["apps", "batch"], "resources": ["deployments", "replicasets", "statefulsets", "daemonsets", "jobs", "cronjobs"],
         "verbs": ["get", "list", "watch"]}]))
    plane.create(object_for("ClusterRoleBinding", tag, tag,
        roleRef={"apiGroup": "rbac.authorization.k8s.io", "kind": "ClusterRole", "name": tag},
        subjects=[{"kind": "ServiceAccount", "namespace": tag, "name": tag}]))
    token = request(plane.http, "POST", plane.endpoint, resource_path("ServiceAccount", tag, tag) + "/token", (201,),
                    json={"apiVersion": "authentication.k8s.io/v1", "kind": "TokenRequest", "spec": {"expirationSeconds": 1200}})
    private = work / "reader.token"
    private.write_text(token.json()["status"]["token"], encoding="ascii")
    private.chmod(0o600)
    return {"ca": plane.auth["ca"], "token": private.read_text(encoding="ascii")}


def gap_journey(platform, admin, plane, report, work, browser):
    node = next(n for n in plane.nodes if any(c["type"] == "Ready" and c["status"] == "True" for c in n["status"]["conditions"]))
    uid = node["metadata"]["uid"]
    q = {"kind": "Node", "targetClusterId": plane.id, "uid": uid}
    def readings():
        reply = admin.raw("GET", "/api/inspection/metrics", expected=(200, 404), params=q)
        return reply.json() if reply.status_code == 200 else None
    def series_at_least(count):
        result = readings()
        return result if result and all(len(result[k]["points"]) >= count for k in ("cpu", "memory")) else None
    def rotate(auth):
        targets = admin.call("GET", "/api/clusters")["clusters"]
        revision = next(c["revision"] for c in targets if c["id"] == plane.id)
        update = admin.call("PUT", f"/api/clusters/{plane.id}/credentials", {**auth, "revision": revision})
        require(update["status"] == "connected" and update["revision"] > revision, "本轮采集实例凭据轮换失败")
        return update
    until(lambda: series_at_least(2), "缺测开始之前已有两个节点实测点", 300, 5)
    try:
        without = reader_without_metrics(plane, work)
        try:
            update = rotate(without)
            require(not update.get("metricsVersion"), "受限身份意外拥有 Metrics 访问权")
            def expired():
                result = readings()
                if not result or not all(result[k]["points"] and result[k]["current"] is None for k in ("cpu", "memory")):
                    return None
                last = result["cpu"]["points"][-1]["at"]
                return last if (datetime.now(timezone.utc) - instant(last)).total_seconds() > 110 else None
            last = until(expired, "采集缺失超过 90 秒并保留缺测前实测点", 260, 5)
            upstream = plane.get("/apis/metrics.k8s.io/v1beta1/nodes/" + node["metadata"]["name"])
            require(instant(upstream["timestamp"]) > instant(last), "上游未持续提供更新的节点指标")
            report.data["gapObservation"] = {"nodeUID": uid, "beforeAt": last, "lastUpstreamAtDuringGap": upstream["timestamp"],
                                              "boundedToPrivatePlatform": True, "expiredCurrent": True}
            report.save()
        finally:
            rotate(plane.auth)
        def recovered():
            result = readings()
            if not result or not all(result[k]["current"] for k in ("cpu", "memory")):
                return None
            evidence = {k: sample_evidence(result[k]["points"]) for k in ("cpu", "memory")}
            return evidence if all(len([pt for pt in result[k]["points"] if instant(pt["at"]) > instant(last)]) >= 2
                                   and any(g["from"] == last for g in evidence[k]["gapIntervals"])
                                   for k in ("cpu", "memory")) else None
        received = until(recovered, "恢复采样后平台按真实来源间隔断线，并出现至少两个新点", 330, 4)
        if browser:
            from journeys_browser import trend_browser
            received["browser"] = trend_browser(platform, admin, plane.id, uid, work)
        return received
    finally:
        def pending(notes):
            report.data["cleanupPending"] = notes
            report.save()
        cleanup_runtime([plane], pending)
