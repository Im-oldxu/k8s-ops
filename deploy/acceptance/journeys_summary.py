"""汇总指定旅程的实际检查、证据出处、真实时间窗口和仍缺的条件。

python -B deploy/acceptance/journeys_summary.py --sources <本轮文件清单 JSON>
清单中的路径均相对于工作区。最终索引使用相对于自身的路径，复用脱敏结果与验收截图。
"""

import argparse
from datetime import timedelta, timezone
import hashlib
import json
import os
from pathlib import Path

from journeys_fixture import require, utc
from journeys_runtime import instant


SCENARIOS = (
    ("批量接入", ("8.1-bulk-import-repair-and-manual",)),
    ("多组与委派", ("8.2-multi-group-and-delegation",)),
    ("跨集群寻障", ("8.3-search-and-diagnostic-scope", "8.3-runtime-pod-events-current-previous-logs",
                     "8.3-real-browser-home-to-previous-log")),
    ("趋势与告警", ("8.4-two-hour-continuous-real-node-samples", "8.4-bounded-memory-trigger-and-recovery",
                   "8.4-unlimited-usage", "8.4-real-missing-samples-and-chart", "8.4-primary-window-chart-in-browser")),
    ("状态异常", ("8.5-job-alert-and-ack", "8.5-real-worker-notready-alert-visibility-and-recovery")),
    ("表单与访问入口", ("8.6-form-and-access-api", "8.6-five-workloads-real-browser")),
    ("多集群目标冲突", ("8.7-target-conflicts",)),
    ("混合作用域与失败", ("8.8-mixed-scope",)),
    ("结果与重发", ("8.9-ready-and-image-pull-failure", "8.9-rejected-item-and-resend")),
    ("历史可见性与 Secret", ("8.10-redaction-and-revocation",)),
    ("单个与批量回滚", ("8.11-revision-selection", "8.11-later-generation-same-template")),
)
REQUIRES_CANDIDATE = {"8.3-runtime-pod-events-current-previous-logs", "8.3-real-browser-home-to-previous-log",
                      "8.11-revision-selection", "8.11-later-generation-same-template"}
SHANGHAI = timezone(timedelta(hours=8))


def dated(stamp):
    t = instant(stamp)
    return {"utc": t.astimezone(timezone.utc).isoformat(), "local": t.astimezone(SHANGHAI).isoformat()}


def metric_window(result, evidence):
    measures = {}
    for kind in ("cpu", "memory"):
        v = result[kind]
        measures[kind] = {
            "firstAt": dated(v["firstAt"]), "lastAt": dated(v["lastAt"]), "samples": v["samples"],
            "spanSeconds": v["spanSeconds"], "gapCount": v["gaps"], "expectedAt60Seconds": v["expectedAt60Seconds"],
            "medianIntervalSeconds": v["medianIntervalSeconds"],
            "sampleFractionOfNominal": round(v["samples"] / v["expectedAt60Seconds"], 4),
            "breaksVerifiedAgainstAdjacentTimestamps": True,
            "gapIntervals": [{"from": dated(x["from"]), "to": dated(x["to"]), "seconds": x["seconds"]}
                             for x in v["gapIntervals"]],
        }
    return {"evidenceFile": evidence, "nodeUID": result["nodeUID"], **measures}


def write_json(path, value):
    data = json.dumps(value, ensure_ascii=False, indent=2).encode("utf-8")
    write_bytes(path, data)


def write_bytes(path, data):
    tmp = path.with_suffix(path.suffix + ".tmp")
    tmp.write_bytes(data)
    tmp.replace(path)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--sources", required=True, type=Path)
    parser.add_argument("--export-only", action="store_true", help="仅导出当前运行账号可读的脱敏检查和截图")
    parser.add_argument("--output", type=Path, help="最终索引文件，证据路径相对于此文件所在目录")
    args = parser.parse_args()
    repo = Path(__file__).resolve().parents[2]
    base = repo / ".artifacts" / "dlv-acceptance"
    destination = (args.output or (base / "journeys-summary.json")).absolute()
    def relative(path):
        return Path(os.path.relpath(path, destination.parent)).as_posix()
    exports = base / "journeys-evidence"
    exports.mkdir(exist_ok=True)
    source = json.loads(args.sources.read_text(encoding="utf-8-sig"))
    primary = repo / source["primaryTrend"]
    candidate = hashlib.sha256((repo / source["candidate"]).read_bytes()).hexdigest()
    result = {"task": "DLV-04", "asOf": dated(utc()), "localTimeZone": "Asia/Shanghai", "candidateSHA256": candidate,
              "pathBase": "directory containing this index", "candidateFile": relative(repo / source["candidate"]),
              "scenarios": [], "windows": [], "additionalChecks": [], "attemptFailures": [], "evidenceFiles": [],
              "pendingEvidence": [], "environmentScope": {
                  "envtest": "真实 v1.37.0 API Server 和 etcd。选版输入为 API 创建的 ReplicaSet；回执丢失在该环境注入。",
                  "k3s": "三套本地 v1.37.3+k3s1，拓扑 2+1+1。Pod、事件、日志、修订与就绪数来自运行中的节点及控制器。",
                  "runtime-metrics": "使用真实 Metrics Server 来源时间，由独立 KubeAtlas 实例通过 HTTPS 提供指标序列。",
                  "primary-window-display-copy": "独立登录的 MVP 展示副本，逐行使用主实例指定节点实测记录，正常 HTTPS 和 Chromium 核对同一组样本。",
                  "k3s-worker": "对本轮唯一的非控制面 worker 执行真实暂停与恢复，校验角色、撤权与同一告警实例。"}}
    tests = {}
    optional = {"8.6-8.10-8.11-real-browser", "8.4-two-hour-chart-in-browser", "DLV-04-lost-receipt-and-restart"}
    for name in source["reports"]:
        path = repo / name
        require(path.parent.parent == base and path.name == "results.json" and path.parent.name.startswith("journeys-"),
                "结果文件路径无效")
        target = exports / (path.parent.name + ".json")
        try:
            data = json.loads(path.read_text(encoding="utf-8-sig"))
            own_source = True
        except PermissionError:
            if args.export_only:
                continue
            data = json.loads(target.read_text(encoding="utf-8-sig"))
            own_source = False
        require(data["task"] == "DLV-04" and path.parent.name.endswith(data["run"]), "实测任务或运行标识不符")
        if own_source:
            write_json(target, data)
        proof = relative(target)
        src = {"run": data["run"], "environment": data["environment"], "evidenceFile": proof,
               "rawResult": relative(path), "evidenceSHA256": hashlib.sha256(target.read_bytes()).hexdigest(),
               "binarySHA256": data["binarySHA256"]}
        result["evidenceFiles"].append(dict(src))
        closure = base / (path.parent.name + "-closure.json")
        superseded = closure.is_file()
        if superseded:
            result.setdefault("supersededCollectors", []).append({"evidenceFile": relative(closure),
                **json.loads(closure.read_text(encoding="utf-8-sig"))})
        if data.get("retentionAfterRestart"):
            result["retentionAfterRestart"] = {"evidenceFile": proof, **data["retentionAfterRestart"]}
        if data.get("observedSamples") and path == primary:
            window = metric_window(data["observedSamples"], proof)
            window["primary"] = True
            window["target"] = data.get("target")
            window["twoHourCheckPassed"] = any(c["case"] == SCENARIOS[3][1][0] and c["outcome"] == "passed" for c in data["checks"])
            if data.get("finishedAt"):
                window["collectorFinishedAt"] = dated(data["finishedAt"])
            result["windows"].append(window)
            result["approvedPolicy"] = data["approvedPolicy"]
        for c in data["checks"]:
            which = c["case"]
            row = {**src, "case": which, "endedAt": dated(c["endedAt"])}
            if c["outcome"] != "passed":
                if not (superseded and which == "8.4-two-hour-continuous-real-node-samples"):
                    result["attemptFailures"].append({**row, "error": c["error"]})
                continue
            row["evidence"] = c["evidence"]
            if which == "8.5-real-worker-notready-alert-visibility-and-recovery":
                row["workerTimeline"] = data["observations"]
            if which == "8.11-revision-selection" and data.get("rollouts"):
                row["rollbackObservations"] = [v for v in data["rollouts"] if v["phase"] in ("batch-rollback", "single-rollback")]
                if data.get("browserRollouts"):
                    row["renderedResults"] = data["browserRollouts"]
            if which in ("8.4-two-hour-chart-in-browser", "8.4-primary-window-chart-in-browser"):
                row["screenshotFile"] = relative(exports / (data["run"] + "-trend.png"))
            if which == "8.4-primary-window-chart-in-browser":
                row["sourceSampleFile"] = relative(base / c["evidence"]["snapshotFile"])
            if which in optional:
                result["additionalChecks"].append(row)
            if which == "8.4-two-hour-continuous-real-node-samples" and path != primary:
                continue
            if which in REQUIRES_CANDIDATE and (data["environment"] != "k3s" or data["binarySHA256"] != candidate):
                continue
            if which == "8.5-job-alert-and-ack" and not c["evidence"].get("verifiedJobEventUIDs"):
                continue
            tests.setdefault(which, []).append(row)
        for image in ("previous-log.png", "trend.png"):
            screen = path.parent / image
            copy = exports / (data["run"] + "-" + image)
            if own_source and screen.is_file():
                write_bytes(copy, screen.read_bytes())
            if copy.is_file():
                result["evidenceFiles"][-1].setdefault("screenshots", []).append(relative(copy))
    if args.export_only:
        return
    for i, (title, required) in enumerate(SCENARIOS, 1):
        missing = [case for case in required if not tests.get(case)]
        records = []
        for case in required:
            # 展示不同实施层的证据，每个环境优先选择当前二进制、随后取最近的通过记录。
            by_environment = {}
            for row in sorted(tests.get(case, []), key=lambda x: (x["binarySHA256"] == candidate, x["endedAt"]["utc"])):
                by_environment[row["environment"]] = row
            records.extend(by_environment.values())
        entry = {"section": f"8.{i}", "scenario": title, "status": "covered" if not missing else "partial",
                 "passedEvidence": records}
        if i == 4:
            entry["actualWindows"] = result["windows"]
            entry["pageVerification"] = tests.get("8.4-primary-window-chart-in-browser", [])
            home = next((w for w in result["windows"] if w["primary"] and w["twoHourCheckPassed"]), None)
            if home and entry["pageVerification"]:
                page = entry["pageVerification"][-1]["evidence"]
                require(page["nodeUID"] == home["nodeUID"] and page["sourceRun"] == primary.parent.name.split("metrics-")[-1],
                        "页面证据对应的节点或采集运行不符")
                for kind in ("cpu", "memory"):
                    dom = page["browser"][kind]
                    require(dated(dom["firstAt"]) == home[kind]["firstAt"] and dated(dom["lastAt"]) == home[kind]["lastAt"]
                            and dom["samplesDrawn"] == home[kind]["samples"] and dom["segmentsDrawn"] == 1 + home[kind]["gapCount"],
                            "浏览器曲线与主窗口首末时间、点数或分段不符")
                entry["pageMatchesPrimaryAPI"] = True
                shown = entry["pageVerification"][-1]
                collector = next(e for e in result["evidenceFiles"] if e["run"] == page["sourceRun"])
                collector_binary = (repo / source["collectorBinary"]).resolve(strict=True)
                require(hashlib.sha256(collector_binary.read_bytes()).hexdigest() == collector["binarySHA256"],
                        "连续采集程序与主窗口原始记录的哈希不符")
                samples = destination.parent / shown["sourceSampleFile"]
                png = destination.parent / shown["screenshotFile"]
                result["primaryTrendEvidence"] = {
                    "clusterUID": page["kubeSystemUID"], "nodeUID": page["nodeUID"],
                    "samplesFile": shown["sourceSampleFile"], "samplesFileSHA256": hashlib.sha256(samples.read_bytes()).hexdigest(),
                    "chartPNG": shown["screenshotFile"], "chartPNGSHA256": hashlib.sha256(png.read_bytes()).hexdigest(),
                    "collectorReport": collector["evidenceFile"], "collectorBinary": relative(collector_binary),
                    "collectorSHA256": collector["binarySHA256"], "candidateReport": shown["evidenceFile"],
                    "candidateBinary": result["candidateFile"], "candidateSHA256": shown["binarySHA256"],
                    "verification": "主实例通过 HTTPS 返回同一节点的真实指标。独立登录的最终候选展示副本使用主窗口原始样本，逐点比对 HTTPS 数据并在 Chromium 验证点数、分段和首末可选时间。",
                    "rawMetricRowsSHA256": page["sourceRowsSHA256"], "samplesCompared": page["rowsCompared"],
                    "cpu": home["cpu"], "memory": home["memory"], "browser": page["browser"],
                }
                if source.get("collectorLifetime"):
                    path = (repo / source["collectorLifetime"]).resolve(strict=True)
                    lifetime = json.loads(path.read_text(encoding="utf-8-sig"))
                    require(lifetime["primaryRun"] == page["sourceRun"] and lifetime["candidateRun"] == shown["run"]
                            and lifetime["platformBinarySHA256"] == collector["binarySHA256"]
                            and instant(lifetime["observedAliveAt"]) >= instant(lifetime["candidatePageFinishedAt"]),
                            "采集进程的存活记录与完整窗口页面核验不符")
                    result["primaryTrendEvidence"]["collectorAliveAfterPageCheck"] = {
                        "evidenceFile": relative(path), "candidatePageFinishedAt": dated(lifetime["candidatePageFinishedAt"]),
                        "observedAliveAt": dated(lifetime["observedAliveAt"])}
        if i in (6, 10, 11):
            entry["browserEvidence"] = tests.get("8.6-8.10-8.11-real-browser", [])
        if i == 5:
            entry["otherStatusAlerts"] = tests.get("8.5-pull-replicas-restarts-and-recovery", [])
        if missing:
            entry["awaiting"] = missing
            result["pendingEvidence"].append({"section": entry["section"], "awaiting": missing})
        result["scenarios"].append(entry)
    if source.get("cleanup"):
        path = (repo / source["cleanup"]).resolve(strict=True)
        require(path.parent == base and path.name.startswith("journeys-resources-"), "清理证据路径无效")
        scan = json.loads(path.read_text(encoding="utf-8-sig"))
        result["ownedResources"] = {"evidenceFile": relative(path), "finishedRuns": scan["finishedRuns"],
                                    "asOf": dated(scan["finishedAt"]), "remaining": scan["remaining"],
                                    "otherLabeledObjects": scan.get("otherLabeledObjects", [])}
    if source.get("postRecoveryTopology"):
        path = (repo / source["postRecoveryTopology"]).resolve(strict=True)
        require(path.parent == base and path.name.startswith("journeys-"), "恢复后拓扑证据路径无效")
        result["postRecoveryTopology"] = {"evidenceFile": relative(path),
                                          **json.loads(path.read_text(encoding="utf-8-sig"))}
        trend = result.get("primaryTrendEvidence")
        if trend:
            matches = [c for c in result["postRecoveryTopology"]["clusters"] if c["kubeSystemUID"] == trend["clusterUID"]
                       and any(n["uid"] == trend["nodeUID"] for n in c["nodes"])]
            require(len(matches) == 1, "主窗口的集群与节点 UID 需要与真实拓扑匹配")
            trend["cluster"] = matches[0]["cluster"]
    if source.get("dispatchRecovery"):
        path = (repo / source["dispatchRecovery"]).resolve(strict=True)
        recovery = json.loads(path.read_text(encoding="utf-8-sig"))
        require(recovery["task"] == "DLV-04" and recovery["outcome"] == recovery["queuedRevocation"]["outcome"]
                == recovery["receiptRecovery"]["outcome"] == "passed", "独立 K3s 撤权或回执恢复报告缺少通过记录")
        result["independentK3sDispatchRecovery"] = {
            "evidenceFile": relative(path), "evidenceSHA256": hashlib.sha256(path.read_bytes()).hexdigest(),
            "run": recovery["run"], "cluster": recovery["cluster"]["cluster"], "endedAt": dated(recovery["finishedAt"]),
            "queuedRevocation": recovery["queuedRevocation"]["outcome"], "receiptRecovery": recovery["receiptRecovery"]["outcome"]}
    result["coverage"] = {"scenarios": len(result["scenarios"]),
                          "covered": sum(s["status"] == "covered" for s in result["scenarios"])}
    destination.parent.mkdir(parents=True, exist_ok=True)
    write_json(destination, result)
    print(destination, sum(s["status"] == "covered" for s in result["scenarios"]), "/ 11", flush=True)


if __name__ == "__main__":
    main()
