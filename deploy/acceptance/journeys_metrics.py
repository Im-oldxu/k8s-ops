"""在第一套就绪的专用运行集群上提前开始两小时指标验收。Python 和依赖同 journeys.py。

python -B deploy/acceptance/journeys_metrics.py --binary <本轮二进制> --ready <本轮新集群清单>
或在环境交接期间使用 --discover-seconds 600 等候本次 artifacts 内的 kind/k3s/runtime 就绪清单。
独立实例的目标通过 CA 和 kube-system UID 验证。仅读取集群，结果与连续采样进度写入私有运行目录。
"""

import argparse
from contextlib import ExitStack
import json
from pathlib import Path
import secrets
import sys
import time

from journeys_fixture import CheckFailed, Plane, Platform, Report, User, require, utc
from journeys_runtime import collect_trend


def discover(root, seconds):
    deadline = time.monotonic() + seconds
    while True:
        paths = sorted([p for p in root.glob("*ready*.json") if p.is_file()] +
                       [p for p in root.glob("*/ready*.json") if p.is_file()])
        for path in paths:
            tag = path.relative_to(root).as_posix().lower()
            if "envtest" not in tag and any(s in tag for s in ("kind", "k3s", "runtime")):
                return path
        if time.monotonic() >= deadline:
            return None
        time.sleep(min(5, max(0, deadline-time.monotonic())))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    source = parser.add_mutually_exclusive_group(required=True)
    source.add_argument("--ready", type=Path)
    source.add_argument("--discover-seconds", type=int)
    parser.add_argument("--binary", required=True, type=Path)
    parser.add_argument("--check-gap", action="store_true",
                        help="用另一个独立实例临时撤去其 Metrics 读取权并恢复，检验真实缺测断线")
    parser.add_argument("--browser", action="store_true", help="在 Chromium 中核对趋势绘制的点和实际分段")
    args = parser.parse_args()
    root = Path(__file__).resolve().parents[2] / ".artifacts" / "dlv-acceptance"
    ready = args.ready or discover(root, args.discover_seconds)
    if ready is None:
        print("No dedicated runtime readiness manifest yet.", flush=True)
        return 3
    binary = args.binary.resolve(strict=True)
    ready = ready.resolve(strict=True)
    descriptor = json.loads(ready.read_text(encoding="utf-8-sig"))
    rows = descriptor if isinstance(descriptor, list) else descriptor["clusters"]
    require(rows, "运行集群清单为空")
    token = "jr-" + secrets.token_hex(5)
    work = root / ("journeys-metrics-" + token)
    work.mkdir(mode=0o700, parents=True, exist_ok=False)
    report = Report(work, token, "runtime-metrics", binary)
    print(report.path, flush=True)
    try:
        with ExitStack() as stack:
            plane = Plane(rows[0], ready.parent, work, 1, "runtime", token)
            stack.callback(plane.http.close)
            platform = Platform(work / "platform", binary, [plane])
            stack.callback(platform.stop)
            platform.start()
            admin = User(platform, "admin", secrets.token_urlsafe(27), bootstrap=True)
            stack.callback(admin.http.close)
            conn = admin.call("POST", "/api/clusters", {"name": "journey-metrics", "endpoint": plane.endpoint, **plane.auth}, 201)
            require(conn["status"] == "connected", "采集实例接入目标集群失败")
            plane.id = conn["id"]
            group = admin.call("POST", "/api/groups", {"name": "metrics-reader"}, 201)["id"]
            admin.call("PUT", f"/api/groups/{group}/scopes/{plane.id}", {"scope": "cluster"}, 204)
            admin.call("PUT", f"/api/groups/{group}/members/{admin.id}", {}, 204)
            report.data["target"] = {"kubeSystemUID": plane.uid, "version": plane.version, "nodes": len(plane.nodes)}
            report.save()
            def progress(evidence):
                report.data["observedSamples"] = evidence
                report.save()
            if args.check_gap:
                from journeys_gap import gap_journey
                report.run("8.4-real-missing-samples-and-chart",
                           lambda: gap_journey(platform, admin, plane, report, work, args.browser))
            else:
                report.run("8.4-two-hour-continuous-real-node-samples", lambda: collect_trend(admin, plane, progress))
                if args.browser:
                    from journeys_browser import trend_browser
                    uid = report.data["observedSamples"]["nodeUID"]
                    report.run("8.4-two-hour-chart-in-browser", lambda: trend_browser(platform, admin, plane.id, uid, work))
    except Exception as exc:
        report.data["runError"] = str(exc) if isinstance(exc, CheckFailed) else type(exc).__name__
        return 1
    finally:
        report.data["finishedAt"] = utc()
        report.save()
    return 0


if __name__ == "__main__":
    sys.exit(main())
