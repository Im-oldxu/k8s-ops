"""DLV-04 的真实回执丢失测试。由 journeys.py 调用，另需 psutil。

专用回环 envtest 使用短时 validating webhook，仅匹配本轮命名空间、标签和 ConfigMap。
在 apiserver 提交之前暂停本轮平台子进程，独立 GET 证实提交后重启同一数据目录。
"""

import base64
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import sqlite3
import ssl
import threading

import psutil

from envtest import local_tls
from journeys_fixture import MARKER, RUN_LABEL, document, object_for, request, require, resource_path, until


def lost_receipt(j):
    plane, ns = j.planes[0], j.ns[0]
    name = j.token + "-receipt"
    match_label = "acceptance.kubeatlas.io/receipt"
    config = object_for("ConfigMap", name, j.token, ns, data={"sample": "confirmed-by-kubernetes"})
    config["metadata"]["labels"][match_label] = j.token
    accepted, suspended, dry = threading.Event(), threading.Event(), threading.Event()
    writes = []
    target = psutil.Process(j.platform.process.pid)
    history = j.detail(j.writer, j.revision_batch)
    # 发布记录经正常 HTTPS 读取；操作审计没有浏览接口，仅核对专用实例中的已提交行。
    def audit_rows(through=None):
        database = j.platform.directory / "data" / "kubeatlas.db"
        connection = sqlite3.connect(database.resolve().as_uri() + "?mode=ro", uri=True, timeout=8)
        try:
            return list(connection.execute("SELECT id,actor_id,action,target_id,outcome,occurred_at_ns FROM audit_events "
                                           "WHERE (? IS NULL OR id<=?) ORDER BY id", (through, through)))
        finally:
            connection.close()
    prior_audit = audit_rows()
    require(prior_audit, "重启前独立实例缺少可检查的审计记录")

    class Admission(BaseHTTPRequestHandler):
        def log_message(self, *args):
            pass

        def do_POST(self):
            if self.path.partition("?")[0] != "/check":
                self.send_error(404)
                return
            length = int(self.headers["Content-Length"])
            if not 0 < length < 1 << 16:
                self.send_error(400)
                return
            review = json.loads(self.rfile.read(length))["request"]
            matches = (review["object"]["metadata"].get("labels", {}).get(match_label) == j.token
                       and review["name"] == name and review["namespace"] == ns and review["kind"]["kind"] == "ConfigMap")
            if matches and review.get("dryRun"):
                dry.set()
            elif matches:
                writes.append(review["uid"])
                if len(writes) == 1 and accepted.wait(2):
                    target.suspend()
                    suspended.set()
            body = json.dumps({"apiVersion": "admission.k8s.io/v1", "kind": "AdmissionReview",
                               "response": {"uid": review["uid"], "allowed": True}}).encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

    private = j.work / "admission"
    private.mkdir(mode=0o700)
    local_tls(private)
    with ThreadingHTTPServer(("127.0.0.1", 0), Admission) as server:
        tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        tls.load_cert_chain(private / "tls.pem", private / "tls.key")
        server.socket = tls.wrap_socket(server.socket, server_side=True)
        worker = threading.Thread(target=server.serve_forever, daemon=True)
        worker.start()
        hook = object_for("ValidatingWebhookConfiguration", name, j.token, webhooks=[{
            "name": name + ".acceptance.invalid", "admissionReviewVersions": ["v1"], "sideEffects": "None",
            "failurePolicy": "Ignore", "timeoutSeconds": 4, "matchPolicy": "Exact",
            "clientConfig": {"url": f"https://127.0.0.1:{server.server_address[1]}/check",
                             "caBundle": base64.b64encode((private / "ca.pem").read_bytes()).decode()},
            "rules": [{"operations": ["CREATE", "UPDATE"], "apiGroups": [""], "apiVersions": ["v1"],
                       "resources": ["configmaps"], "scope": "Namespaced"}],
            "namespaceSelector": {"matchLabels": {RUN_LABEL: j.token}},
            "objectSelector": {"matchLabels": {match_label: j.token}},
        }])
        try:
            plane.create(hook)
            def ready():
                request(plane.http, "POST", plane.endpoint, resource_path("ConfigMap", ns), (201,),
                        params={"dryRun": "All"}, json=config)
                return dry.is_set()
            until(ready, "专用 admission 已接收到真实 dry-run", 30)
            plan = j.plan([plane], [document(config)])
            receipt = j.submit(j.writer, plan)
            accepted.set()
            require(suspended.wait(15), "独立服务未在 admission 返回之前暂停")
            def committed():
                response = request(plane.http, "GET", plane.endpoint, resource_path("ConfigMap", ns, name), (200, 404))
                return response.json() if response.status_code == 200 else None
            live = until(committed, "平台暂停时真实 API 已提交对象")
            require(live["data"] == config["data"] and live["metadata"]["annotations"].get(MARKER),
                    "独立读取的对象缺少已提交的内容或操作标记")
            before = live["metadata"]
            j.platform.stop()
            j.platform.start()
            recovered = j.settled(j.writer, receipt["id"])
            after_history = j.detail(j.writer, j.revision_batch)
            items = lambda view: [(i["id"], i["uid"], i["status"], i["reason"]) for i in view["items"]]
            require(items(history) == items(after_history) and
                    audit_rows(prior_audit[-1][0]) == prior_audit, "重启前的发布记录或审计行未完整保留")
            j.report.data["retentionAfterRestart"] = {"releaseRetentionSeconds": 0, "auditRetentionSeconds": 0,
                "priorBatchId": history["id"], "sameReleaseItems": len(history["items"]),
                "unchangedPriorAuditRows": len(prior_audit), "historyChannel": "HTTPS API",
                "auditChannel": "read-only SQLite of the isolated instance"}
            require(recovered["submitted"] == recovered["total"] == 1 and recovered["items"][0]["uid"] == before["uid"],
                    "重启后未核对为原 UID 的成功回执")
            duplicate = j.submit(j.writer, plan)
            now = plane.obj("ConfigMap", ns, name)["metadata"]
            require(duplicate["id"] == receipt["id"] and len(writes) == 1 and
                    now["resourceVersion"] == before["resourceVersion"] and now["uid"] == before["uid"] and
                    now["annotations"][MARKER] == before["annotations"][MARKER], "恢复期间重复提交或重写了对象")
            return {"batch": receipt["id"], "admittedWrites": len(writes), "dryRunObserved": True,
                    "remoteCommitWhileClientSuspended": True, "receiptAfterRestart": recovered["items"][0]["status"],
                    "sameUID": True, "sameOperationMarker": True, "resourceVersionBeforeAndAfter": now["resourceVersion"],
                    "duplicateReturnedOriginalBatch": True}
        finally:
            if suspended.is_set() and j.platform.process.pid == target.pid and j.platform.process.poll() is None:
                target.resume()
            server.shutdown()
            worker.join(5)
