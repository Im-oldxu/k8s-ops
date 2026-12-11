"""在独立登录的 MVP 页面核验主采集实例的同一条实测曲线。

export 在采集主机只读导出指定 UID 的原始 metric_samples 行。page 将这些行原样装入新建的
展示副本，使用真实平台 HTTPS 和 Chromium 核对每点时间、数值、分母、窗口、曲线分段和首末点。
副本身份没有 Metrics 读取权。源库、账号、会话及凭据互不写入或复制。

在源平台所在系统运行 export --source <主采集 results.json> --snapshot <新 JSON> --span 7200。
在可运行 Chromium 的系统运行 page --ready <目标集群清单> --binary <MVP> --snapshot <同一 JSON>。
若两个进程提前并行启动，page 可通过 --primary-start <UTC 首样时间> 在窗口成熟前预热。
"""

import argparse
from contextlib import closing, ExitStack
from datetime import datetime, timedelta, timezone
import hashlib
import json
from pathlib import Path
import secrets
import sqlite3
import time

if sqlite3.sqlite_version_info < (3, 38):
    import pysqlite3 as sqlite3

from journeys_fixture import CheckFailed, Plane, Platform, Report, User, cleanup_runtime, require, until, utc
from journeys_gap import reader_without_metrics
from journeys_runtime import instant, sample_evidence


ROOT = Path(__file__).resolve().parents[2] / ".artifacts" / "dlv-acceptance"
FIELDS = ("kind", "namespace", "name", "uid", "container", "at_ns", "window_ns", "cpu_cores", "memory_bytes",
          "cpu_limit_cores", "memory_limit_bytes")
COLUMNS = ",".join(FIELDS)


def digest(rows):
    return hashlib.sha256(json.dumps(rows, ensure_ascii=True, separators=(",", ":"), allow_nan=False).encode()).hexdigest()


def stamp(ns):
    sec, fraction = divmod(ns, 1_000_000_000)
    start = datetime.fromtimestamp(sec, tz=timezone.utc).strftime("%Y-%m-%dT%H:%M:%S")
    return start + (("." + f"{fraction:09d}".rstrip("0")) if fraction else "") + "Z"


def wait_until(expected):
    while (seconds := (expected-datetime.now(timezone.utc)).total_seconds()) > 0:
        time.sleep(min(seconds, 40))


def export(args):
    file = args.source.resolve(strict=True)
    require(file.parent.parent == ROOT and file.name == "results.json", "需要本轮采集实例结果路径")
    report = json.loads(file.read_text(encoding="utf-8-sig"))
    require(report["environment"] == "runtime-metrics", "需要真实 Metrics 采集实例")
    uid, cluster = report["observedSamples"]["nodeUID"], report["target"]["kubeSystemUID"]
    first = report["observedSamples"]["cpu"]["firstAt"]
    wait_until(instant(first) + timedelta(seconds=max(0, args.span-30)))
    source = file.parent / "platform" / "data" / "kubeatlas.db"
    sql = (f"SELECT {COLUMNS} FROM metric_samples WHERE cluster_id=(SELECT id FROM clusters WHERE cluster_uid=?) "
           "AND kind='Node' AND namespace='' AND container='' AND uid=? ORDER BY at_ns")
    with closing(sqlite3.connect(source.as_uri() + "?mode=ro", uri=True, timeout=10)) as db:
        db.execute("PRAGMA query_only=ON")
        def sample():
            rows = db.execute(sql, (cluster, uid)).fetchall()
            require(rows and stamp(rows[0][5]) == first, "首个持久化样本与主实例 HTTPS 记录不一致")
            return rows if rows[-1][5]-rows[0][5] >= args.span * 1_000_000_000 else None
        rows = until(sample, "主实例同 UID 的实测样本首末跨度", args.wait, 2)
    data = {"sourceRun": report["run"], "clusterUID": cluster, "nodeUID": uid, "sourceResult": file.parent.name + "/results.json",
            "exportedAt": utc(), "fields": FIELDS, "rows": rows, "rowCount": len(rows), "rowsSHA256": digest(rows),
            "firstAt": stamp(rows[0][5]), "lastAt": stamp(rows[-1][5]), "spanSeconds": (rows[-1][5]-rows[0][5])/1e9}
    target = args.snapshot.absolute()
    require(target.parent == ROOT and not target.exists(), "快照需使用本轮目录内的新文件名")
    tmp = target.with_suffix(".tmp")
    tmp.write_text(json.dumps(data, indent=2, ensure_ascii=False), encoding="utf-8")
    tmp.replace(target)
    print(target, data["rowCount"], data["firstAt"], data["lastAt"], flush=True)


def view(args):
    from journeys_browser import trend_browser
    descriptor = json.loads(args.ready.read_text(encoding="utf-8-sig"))[0]
    binary = args.binary.resolve(strict=True)
    token = "jr-" + secrets.token_hex(5)
    work = ROOT / ("journeys-window-" + token)
    work.mkdir(mode=0o700)
    report = Report(work, token, "primary-window-display-copy", binary)
    print(report.path, flush=True)
    try:
        if args.primary_start:
            wait_until(instant(args.primary_start) + timedelta(seconds=7100))
        with ExitStack() as stack:
            plane = Plane(descriptor, args.ready.parent, work, 1, "runtime", token)
            stack.callback(plane.http.close)
            stack.callback(cleanup_runtime, [plane])
            platform = Platform(work / "platform", binary, [plane])
            stack.callback(platform.stop)
            platform.start()
            admin = User(platform, "admin", secrets.token_urlsafe(27), bootstrap=True)
            stack.callback(admin.http.close)
            credentials = reader_without_metrics(plane, work)
            conn = admin.call("POST", "/api/clusters", {"name": "cluster-2", "endpoint": plane.endpoint, **credentials}, 201)
            require(conn["status"] == "connected" and not conn["metricsVersion"], "展示副本必须能读取节点且不能独立采集指标")
            plane.id = conn["id"]
            group = admin.call("POST", "/api/groups", {"name": "chart-view"}, 201)["id"]
            admin.call("PUT", f"/api/groups/{group}/scopes/{plane.id}", {"scope": "cluster"}, 204)
            admin.call("PUT", f"/api/groups/{group}/members/{admin.id}", {}, 204)
            # 仅本轮新建的展示副本离线装载快照，主采集平台继续使用自己的数据目录。
            platform.stop()
            file = args.snapshot.absolute()
            require(file.parent == ROOT, "指标快照须位于本轮目录")
            until(file.is_file, "由主采集主机写出的只读窗口快照", args.wait, 1)
            data = json.loads(file.read_text(encoding="utf-8-sig"))
            rows = data["rows"]
            uid = data["nodeUID"]
            require(data["clusterUID"] == plane.uid and uid in {n["metadata"]["uid"] for n in plane.nodes} and
                    data["fields"] == list(FIELDS) and rows and len(rows) == data["rowCount"] and
                    all(r[0] == "Node" and not r[1] and r[3] == uid and not r[4] for r in rows) and
                    digest(rows) == data["rowsSHA256"], "原始样本的集群、节点或完整性不符")
            target = platform.directory / "data" / "kubeatlas.db"
            with closing(sqlite3.connect(target.as_uri() + "?mode=rw", uri=True)) as db, db:
                db.execute("PRAGMA foreign_keys=ON")
                require(db.execute("SELECT cluster_uid FROM clusters WHERE id=?", (plane.id,)).fetchone() == (plane.uid,)
                        and db.execute("SELECT count(*) FROM metric_samples").fetchone() == (0,), "展示副本采样表未空或注册目标错误")
                db.executemany(f"INSERT INTO metric_samples (cluster_id,{COLUMNS}) VALUES ({','.join('?' for _ in range(len(FIELDS)+1))})",
                               [(plane.id, *r) for r in rows])
                require(digest(db.execute(f"SELECT {COLUMNS} FROM metric_samples ORDER BY at_ns").fetchall()) == data["rowsSHA256"],
                        "展示副本中的样本与主采集快照不一致")
            platform.start()
            def chart():
                value = admin.call("GET", "/api/inspection/metrics", params={"kind": "Node", "targetClusterId": plane.id, "uid": uid})
                series = {}
                for kind, col, capacity in (("cpu", 7, 9), ("memory", 8, 10)):
                    points = value[kind]["points"]
                    expected = [r for r in rows if r[col] is not None]
                    require(len(points) == len(expected), "展示接口的返回点数与原始样本不符")
                    for point, row in zip(points, expected):
                        require(point["at"] == point["firstAt"] == stamp(row[5]) and point["value"] == row[col] and
                                point.get("capacity") == row[capacity] and point["sources"] == 1 and
                                abs(point["windowSeconds"] - row[6]/1e9) < 1e-8, "展示接口与原样本的时间、用量、分母或来源窗口不一致")
                    series[kind] = sample_evidence(points)
                dom = trend_browser(platform, admin, plane.id, uid, work)
                return {"sourceRun": data["sourceRun"], "snapshotFile": file.name, "sourceRowsSHA256": data["rowsSHA256"],
                        "nodeUID": uid, "kubeSystemUID": plane.uid, "rowsCompared": len(rows), "series": series,
                        "browser": dom, "channel": "unmodified MVP HTTPS and Chromium, isolated display copy of primary samples"}
            case = "8.4-primary-window-chart-in-browser" if data["spanSeconds"] >= 7200 else "8.4-primary-partial-chart-in-browser"
            report.run(case, chart)
    except Exception as exc:
        report.data["runError"] = str(exc) if isinstance(exc, CheckFailed) else type(exc).__name__
        return 1
    finally:
        report.data["finishedAt"] = utc()
        report.save()
    return 0


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    subs = parser.add_subparsers(dest="action", required=True)
    out = subs.add_parser("export")
    out.add_argument("--source", type=Path, required=True)
    out.add_argument("--span", type=int, default=7200)
    page = subs.add_parser("page")
    page.add_argument("--ready", type=Path, required=True)
    page.add_argument("--binary", type=Path, required=True)
    page.add_argument("--primary-start", help="若提供主窗口首样时刻，在预计满两小时前约 100 秒预热展示副本")
    for sub in (out, page):
        sub.add_argument("--snapshot", type=Path, required=True)
        sub.add_argument("--wait", type=int, default=180)
    args = parser.parse_args()
    return export(args) if args.action == "export" else view(args)


if __name__ == "__main__":
    raise SystemExit(main())
