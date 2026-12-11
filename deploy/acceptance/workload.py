"""容量验收的五会话负载、进程与 SQLite 采样。由 capacity.py 在同机隔离实例上调用。"""

import base64
from concurrent.futures import ThreadPoolExecutor
from contextlib import closing
import json
import math
from pathlib import Path
import sqlite3
import threading
import time
from urllib.parse import quote

import requests

if sqlite3.sqlite_version_info < (3, 37):
    try:
        import pysqlite3 as sqlite3
    except ImportError:
        pass


def walk_path(client, query):
    result = {"transport": "HTTPS, no browser", "steps": [], "previousLogBytes": 0}
    home = client.conn.get(client.origin + "/", timeout=5, allow_redirects=False)
    if home.status_code != 200 or "text/html" not in home.headers.get("Content-Type", ""):
        raise RuntimeError("平台首页返回异常")
    client.call("/api/overview")
    result["steps"].extend(["home", "authorized overview"])
    page = 1
    found = False
    while True:
        search = client.call("/api/diagnostics/search", params={"q": query, "page": page, "pageSize": 100})
        if page == 1:
            result["searchTotal"] = search["total"]
            result["steps"].append("application search")
        for hit in search["items"]:
            if hit["name"] != query:
                continue
            identity = {k: hit[k] for k in ("clusterId", "kind", "namespace", "name", "uid")}
            detail = client.call("/api/diagnostics/resource", params=identity)
            if detail["instance"] != "observed":
                continue
            if not found:
                result["steps"].append("workload detail")
                result["workload"] = identity
                found = True
            for pod in detail["pods"]:
                if not pod.get("restarts"):
                    continue
                params = dict(identity, kind="Pod", uid=pod["uid"], name=pod["name"])
                observed = client.call("/api/diagnostics/resource", params=params)
                if observed["instance"] != "observed":
                    continue
                for ctr in observed.get("containers", []):
                    if not ctr.get("restarts"):
                        continue
                    result["podUID"], result["container"] = pod["uid"], ctr["name"]
                    result["workload"], result["podName"] = identity, pod["name"]
                    result["restartCount"] = ctr["restarts"]
                    result["steps"].extend(["restarted Pod detail", "previous container log request"])
                    path = (f"/api/inspection/clusters/{hit['clusterId']}/namespaces/{quote(hit['namespace'], safe='')}"
                            f"/pods/{quote(pod['name'], safe='')}/logs")
                    params = {"uid": pod["uid"], "container": ctr["name"], "previous": "true"}
                    with client.conn.get(client.origin + path, params=params, stream=True, timeout=35,
                                         allow_redirects=False) as response:
                        result["previousLogHTTP"] = response.status_code
                        if response.status_code == 200:
                            opened = False
                            for line in response.iter_lines():
                                frame = json.loads(line)
                                if frame["type"] == "open":
                                    opened = True
                                elif frame["type"] == "data" and opened:
                                    result["previousLogBytes"] += len(base64.b64decode(frame["data"], validate=True))
                                elif frame["type"] == "end":
                                    result["endReason"] = frame["reason"]
                            result["completed"] = opened and result.get("endReason") == "eof" and result["previousLogBytes"] > 0
                        else:
                            result["completed"] = False
                    return result
        if page * search["pageSize"] >= search["total"]:
            break
        page += 1
    result.update(completed=False, reason="no observed matching workload with a restarted container")
    return result


def p95(values):
    return sorted(values)[math.ceil(len(values) * .95) - 1] if values else None


def cpu_time(proc, cgroup):
    if cgroup:
        fields = dict(line.split() for line in (cgroup / "cpu.stat").read_text().splitlines())
        return int(fields["usage_usec"]) / 1_000_000
    sample = proc.cpu_times()
    return sample.user + sample.system


def rss_peak(proc):
    peak = getattr(proc.memory_info(), "peak_wset", None)
    if peak is not None:
        return peak
    status = Path(f"/proc/{proc.pid}/status")
    if status.is_file():
        for line in status.read_text().splitlines():
            if line.startswith("VmHWM:"):
                return int(line.split()[1]) * 1024
    return None


def wal_bytes(db):
    try:
        return Path(str(db) + "-wal").stat().st_size
    except FileNotFoundError:
        return 0


def measure(clients, users, proc, cgroup, db, args):
    barrier = threading.Barrier(6, timeout=15)
    origin = time.perf_counter()
    # 所有会话先完成鉴权与预热。同步首波，随后每位成员每 0.5 秒搜索一次，每五秒读总览和告警。
    start = origin + 1.0
    end = start + args.seconds
    def worker(client, user):
        observations = []
        def call(op, path, params=None):
            begin = time.perf_counter()
            row = {"account": user, "operation": op, "startS": begin - origin}
            try:
                answer = client.call(path, params=params)
                if op == "search":
                    row["hits"] = answer["total"]
                    row["ok"] = answer["total"] > 0 and not answer["issues"]
                else:
                    row["ok"] = isinstance(answer, dict)
            except (requests.RequestException, RuntimeError, ValueError, KeyError) as exc:
                row["ok"] = False
                row["error"] = str(exc) if type(exc) is RuntimeError else type(exc).__name__
            row["endS"] = time.perf_counter() - origin
            row["durationMs"] = (row["endS"] - row["startS"]) * 1000
            observations.append(row)
        barrier.wait()
        due, iteration = start, 0
        while due < end:
            time.sleep(max(0, due - time.perf_counter()))
            if time.perf_counter() >= end:
                break
            call("search", "/api/diagnostics/search", {"q": args.query})
            if iteration % 10 == 0:
                call("overview", "/api/overview")
                call("alerts", "/api/alerts")
            iteration += 1
            due = max(start + iteration * .5, time.perf_counter())
        return observations

    samples, observations = [], []
    with closing(sqlite3.connect(db.as_uri() + "?mode=rw", uri=True, timeout=.25, isolation_level=None)) as probe:
        journal = probe.execute("PRAGMA journal_mode").fetchone()[0]
        if journal.lower() != "wal":
            raise RuntimeError("实际平台库未使用 WAL")
        with ThreadPoolExecutor(max_workers=5) as pool:
            tasks = [pool.submit(worker, client, user) for client, user in zip(clients, users)]
            barrier.wait()
            time.sleep(max(0, start - time.perf_counter()))
            last_at, last_cpu = time.perf_counter(), cpu_time(proc, cgroup)
            due = start
            while due < end:
                due = min(due + 1, end)
                time.sleep(max(0, due - time.perf_counter()))
                at, cpu = time.perf_counter(), cpu_time(proc, cgroup)
                sample = {"tS": at - start, "intervalS": at - last_at, "cpuDeltaSec": cpu - last_cpu,
                          "cpuCores": (cpu-last_cpu)/(at-last_at), "rssBytes": proc.memory_info().rss,
                          "walBytes": wal_bytes(db), "sqliteDataVersion": probe.execute("PRAGMA data_version").fetchone()[0]}
                last_at, last_cpu = at, cpu
                # 单独连接真实争用写锁。仅测 BEGIN IMMEDIATE 到获锁，用 ROLLBACK 即刻释放，不写业务行。
                before = time.perf_counter()
                try:
                    probe.execute("BEGIN IMMEDIATE")
                    sample["writeLockAcquireMs"] = (time.perf_counter() - before) * 1000
                except sqlite3.OperationalError as exc:
                    if "locked" not in str(exc).lower() and "busy" not in str(exc).lower():
                        raise
                    sample["writeLockTimeoutMs"] = (time.perf_counter() - before) * 1000
                finally:
                    if probe.in_transaction:
                        probe.execute("ROLLBACK")
                samples.append(sample)
            for task in tasks:
                observations.extend(task.result())
    observations.sort(key=lambda row: row["startS"])
    for name, rows in [("samples.jsonl", samples), ("requests.jsonl", observations)]:
        with (args.out / name).open("x", encoding="utf-8") as out:
            for row in rows:
                out.write(json.dumps(row, ensure_ascii=False) + "\n")
    searches = [row for row in observations if row["operation"] == "search" and row["ok"]]
    edges = [(r["startS"], 1) for r in searches] + [(r["endS"], -1) for r in searches]
    concurrent = peak = 0
    for _, change in sorted(edges):
        concurrent += change
        peak = max(peak, concurrent)
    high_water = rss_peak(proc)
    sampled_peak = max(s["rssBytes"] for s in samples)
    # 超时探针只知道等待下界。只有将它们放在上下界计算时 P95 都相同，才能报告精确分位数。
    bounds = [s["writeLockAcquireMs"] if "writeLockAcquireMs" in s else s["writeLockTimeoutMs"] for s in samples]
    upper = [s.get("writeLockAcquireMs", math.inf) for s in samples]
    lower_p95, upper_p95 = p95(bounds), p95(upper)
    return {"processPid": proc.pid, "samples": len(samples), "rawSamples": "samples.jsonl",
            "rawRequests": "requests.jsonl", "requests": len(observations), "successfulSearches": len(searches),
            "successfulSearchesByAccount": {str(u): sum(r["account"] == u for r in searches) for u in users},
            "failedRequests": sum(not r["ok"] for r in observations), "maxOverlappingSuccessfulSessions": peak,
            "cpuP95Cores": p95([s["cpuCores"] for s in samples]), "peakSampledRssBytes": sampled_peak,
            "processLifetimeRssHighWaterBytes": high_water, "peakMemoryBytes": max(high_water or 0, sampled_peak),
            "cgroupLifetimePeakBytes": int((cgroup / "memory.peak").read_text()) if cgroup and (cgroup / "memory.peak").exists() else None,
            "sqliteJournalMode": journal, "writeProbe": "external BEGIN IMMEDIATE lock acquisition, then ROLLBACK",
            "writeLockP95Ms": lower_p95 if lower_p95 == upper_p95 else None,
            "writeLockP95LowerBoundMs": lower_p95, "writeLockTimeoutSettingMs": 250,
            "busyProbes": sum("writeLockTimeoutMs" in s for s in samples),
            "dataVersionChangesObserved": sum(a["sqliteDataVersion"] != b["sqliteDataVersion"] for a,b in zip(samples, samples[1:])),
            "walStartBytes": samples[0]["walBytes"], "walP95Bytes": p95([s["walBytes"] for s in samples]),
            "walPeakBytes": max(s["walBytes"] for s in samples),
            "walEndBytes": samples[-1]["walBytes"], "searchP95Ms": p95([r["durationMs"] for r in searches])}
