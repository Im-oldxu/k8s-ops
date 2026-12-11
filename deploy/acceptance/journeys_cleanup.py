"""复核已结束旅程的真实集群临时资源。默认只读，--remove 按当前 UID 请求 Kubernetes 回收。

python -B deploy/acceptance/journeys_cleanup.py --ready <本轮清单> [--remove]
只接受结果中已记录为结束、集群 UID 与本次清单一致的 K3s/kind 旅程。
"""

import argparse
from contextlib import ExitStack
import json
from pathlib import Path
import re
import tempfile

from journeys_fixture import CheckFailed, Plane, RUN_LABEL, cleanup_runtime, require, resource_path, utc


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--ready", required=True, type=Path)
    parser.add_argument("--remove", action="store_true")
    args = parser.parse_args()
    ready = args.ready.resolve(strict=True)
    root = Path(__file__).resolve().parents[2] / ".artifacts" / "dlv-acceptance"
    targets = json.loads(ready.read_text(encoding="utf-8-sig"))
    uids = {row["kubeSystemUID"] for row in targets}
    require(len(uids) == len(targets) == 3, "需要三个独立的本轮控制面")
    finished = {}
    standalone = set()
    prior = list(root.glob("journeys-*/results.json")) + list((root / "journeys-evidence").glob("journeys-*.json"))
    for path in prior:
        try:
            data = json.loads(path.read_text(encoding="utf-8"))
        except PermissionError:
            continue
        tag = data["run"]
        directory = path.parent.name if path.name == "results.json" else path.stem
        if not data.get("finishedAt") or not re.fullmatch(r"jr-[0-9a-f]{10}", tag):
            continue
        if (data["environment"] in ("k3s", "kind") and directory == "journeys-" + tag and
                {p["kubeSystemUID"] for p in data.get("observedTopology", [])} == uids):
            finished[tag] = [p["kubeSystemUID"] for p in data["observedTopology"]]
        elif data["environment"] in ("runtime-metrics", "primary-window-display-copy") and directory in (
                "journeys-metrics-" + tag, "journeys-window-" + tag):
            target_uid = data.get("target", {}).get("kubeSystemUID") or next(
                (c.get("evidence", {}).get("kubeSystemUID") for c in data["checks"] if c.get("evidence", {}).get("kubeSystemUID")), None)
            if target_uid in uids:
                finished[tag] = [target_uid]
                standalone.add(tag)
    result = {"observedAt": utc(), "mode": "remove" if args.remove else "read", "finishedRuns": sorted(finished),
              "matched": [], "remaining": [], "otherLabeledObjects": []}
    with ExitStack() as stack:
        work = Path(stack.enter_context(tempfile.TemporaryDirectory(dir=root, prefix="journeys-cleanup-")))
        for i, row in enumerate(targets, 1):
            plane = Plane(row, ready.parent, work, i, "runtime", "scan")
            stack.callback(plane.http.close)
            matches = {}
            for kind in ("Namespace", "PersistentVolume", "StorageClass", "IngressClass", "ClusterRole", "ClusterRoleBinding"):
                live = plane.get(resource_path(kind), params={"labelSelector": RUN_LABEL})["items"]
                for obj in live:
                    meta = obj["metadata"]
                    tag, name, uid = meta["labels"][RUN_LABEL], meta["name"], meta["uid"]
                    if tag not in finished:
                        result["otherLabeledObjects"].append({"run": tag, "kind": kind, "name": name, "uid": uid,
                                                            "kubeSystemUID": plane.uid})
                        continue
                    require(plane.uid in finished[tag], "同一旅程标签出现在其清单以外的集群")
                    index = finished[tag].index(plane.uid) + 1
                    if tag in standalone:
                        allowed = {tag} if kind in ("Namespace", "ClusterRole", "ClusterRoleBinding") else set()
                    else:
                        allowed = {f"{tag}-{index}", tag + "-explicit"} if kind == "Namespace" else {tag + "-mix"}
                    require(name in allowed and uid, "标签匹配但名称超出本轮创建范围")
                    note = {"kind": kind, "name": name, "uid": uid, "kubeSystemUID": plane.uid, "run": tag}
                    matches.setdefault(tag, []).append(note)
                    result["matched"].append(note)
            for tag, objects in matches.items():
                if not args.remove:
                    result["remaining"].extend(objects)
                    continue
                plane.token, plane.namespaces, plane.global_objects = tag, {}, {}
                for item in objects:
                    if item["kind"] == "Namespace":
                        plane.namespaces[item["name"]] = item["uid"]
                    else:
                        plane.global_objects[item["kind"], item["name"]] = item["uid"]
                last = []
                def save(notes):
                    last[:] = notes
                try:
                    cleanup_runtime([plane], save, timeout=10)
                except CheckFailed as exc:
                    if not str(exc).startswith("等待超时"):
                        raise
                result["remaining"].extend(last)
    result["finishedAt"] = utc()
    path = root / ("journeys-resources-" + ("cleanup-" if args.remove else "scan-") +
                   result["finishedAt"][:19].replace(":", "").replace("-", "") + ".json")
    path.write_text(json.dumps(result, ensure_ascii=False, indent=2), encoding="utf-8")
    print(path, f"matched={len(result['matched'])} remaining={len(result['remaining'])}", flush=True)
    return int(bool(args.remove and result["remaining"]))


if __name__ == "__main__":
    raise SystemExit(main())
