"""核对并回收本次 K3s 验收环境。Linux Docker 管理主机、Python 3.9+。

python3 -B deploy/acceptance/cleanup_lab.py --runtime .artifacts/dlv-acceptance/k3s-01/runtime.json
默认只列计划。依赖这些集群的验收已结束时，追加 --apply。Windows envtest 的 STOP
应由创建它的 Windows 账号在确认 journey 不再依赖时单独写入。
逐个核对 ID、dlv.run 标签和网络成员，回收对应节点与匿名卷，恢复本次临时内核配额。
失败时保留剩余对象与全部测量文件，解决冲突后可重复执行。
"""

import argparse
import json
from pathlib import Path
import re
import subprocess
import sys


def checked_path(path, root):
    path = path.resolve(strict=True)
    if root not in path.parents:
        raise RuntimeError("目标必须位于本工作区 .artifacts 中")
    return path


def inspect(kind, identity):
    cmd = ["docker", kind, "inspect", identity]
    p = subprocess.run(cmd, capture_output=True, timeout=20)
    if p.returncode:
        if b"no such" in p.stderr.lower() or (kind == "network" and b"not found" in p.stderr.lower()):
            return None
        raise RuntimeError(f"{kind} inspect 失败，退出码 {p.returncode}")
    return json.loads(p.stdout)[0]


def inventory(state):
    tag = state["run"]
    if not re.fullmatch(r"dlv-[a-f0-9]{9}", tag):
        raise RuntimeError("运行标签格式无效")
    wanted = state["containers"]
    networks = state["networks"]
    if (len(set(wanted)) != len(wanted) or len(set(networks)) != len(networks)
            or len(wanted) != 4 or len(networks) != 3
            or not all(re.fullmatch(r"[a-f0-9]{64}", item) for item in wanted + networks)):
        raise RuntimeError("运行记录需包含四个完整容器 ID 与三个完整网络 ID")
    current = {}
    for kind, ids in (("container", wanted), ("network", networks)):
        current[kind] = []
        for identity in ids:
            actual = inspect(kind, identity)
            if actual is None:
                continue
            labels = actual["Config"]["Labels"] if kind == "container" else actual["Labels"]
            if actual["Id"] != identity or (labels or {}).get("dlv.run") != tag:
                raise RuntimeError(f"{kind} 的 ID 或 dlv.run 标签不符，已停止")
            if kind == "network" and set(actual.get("Containers") or {}) - set(wanted):
                raise RuntimeError("验收网络中存在本次记录以外的容器，已停止")
            current[kind].append(identity)
    return current


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--runtime", required=True, type=Path)
    parser.add_argument("--apply", action="store_true", help="回收与所选运行记录匹配的测试资源")
    args = parser.parse_args()
    root = (Path(__file__).resolve().parents[2] / ".artifacts").resolve()
    runtime = checked_path(args.runtime, root)
    if runtime.name != "runtime.json":
        parser.error("需要本次 runtime.json")
    state = json.loads(runtime.read_text())
    ready = json.loads((runtime.parent / "ready.json").read_text())
    if {p["name"] for p in ready} != {state["run"] + f"-{i}" for i in range(1, 4)}:
        raise RuntimeError("运行记录与就绪集群名不一致")
    quota_file = runtime.parent / "inotify-quota.json"
    quota = json.loads(quota_file.read_text()) if quota_file.exists() else None
    if quota and (quota["prior"], quota["temporary"]) != (128, 512):
        raise RuntimeError("临时 WSL 配额与该运行的记录不一致")
    selected = inventory(state)
    print(json.dumps({"run": state["run"], "mode": "apply" if args.apply else "dry-run",
                      "verified": selected,
                      "restoreInotify": quota and quota["prior"]}, indent=2), flush=True)
    if not args.apply:
        return
    # Docker ID 不可重用。先以完整清单核对外部成员，执行时再次核验标签。
    for identity in selected["container"]:
        if identity in inventory(state)["container"]:
            subprocess.run(["docker", "container", "rm", "-f", "-v", identity], check=True, timeout=90)
    for identity in selected["network"]:
        if identity in inventory(state)["network"]:
            subprocess.run(["docker", "network", "rm", identity], check=True, timeout=30)
    if any(inventory(state).values()):
        raise RuntimeError("本次仍有运行对象")
    if quota:
        path = Path("/proc/sys/fs/inotify/max_user_instances")
        value = int(path.read_text())
        if value == quota["temporary"]:
            path.write_text(str(quota["prior"]) + "\n")
        elif value != quota["prior"]:
            print(f"内核配额已另行修改为 {value}，保留当前值")
    (runtime.parent / "STOP-WSL-HOLD").touch()


if __name__ == "__main__":
    try:
        main()
    except (OSError, RuntimeError, ValueError, KeyError, subprocess.SubprocessError) as exc:
        sys.exit(str(exc))
