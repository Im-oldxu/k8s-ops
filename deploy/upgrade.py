#!/usr/bin/env python3
"""升级单实例 KubeAtlas。Linux、Python 3.9+、本机 Docker Compose、已导入的候选镜像。
在维护窗口执行 python3 deploy/upgrade.py 新镜像。沿用手册中的 KUBEATLAS_* 环境变量。
先检查运行实例、TLS 与实际挂载，再停机备份、在隔离目录验证迁移、升级并核对实例。
中途失败保留旧镜像、数据及已生成的恢复点，输出需要处理的阶段。
"""

import argparse
import json
import os
from pathlib import Path
import ssl
import subprocess
import sys
import time
import urllib.request
import urllib.parse


COMPOSE = ["docker", "compose", "-f", str(Path(__file__).with_name("compose.yaml"))]


def command(args, env=None):
    return subprocess.check_output(args, env=env, text=True).strip()


def image_id(ref):
    return command(["docker", "image", "inspect", "--format", "{{.Id}}", ref])


def status_url():
    base = os.environ.get("KUBEATLAS_URL", "https://localhost:" + os.environ.get("KUBEATLAS_PORT", "8443"))
    if urllib.parse.urlsplit(base).scheme != "https":
        raise ValueError("KUBEATLAS_URL 需要使用 HTTPS")
    return base.rstrip("/") + "/api/status"


def instance(url, tls):
    with urllib.request.urlopen(url, context=tls, timeout=3) as response:
        value = json.load(response)["initializedAt"]
        if not isinstance(value, str) or not value:
            raise ValueError("状态接口缺少实例标识")
        return value


def upgrade(new_image):
    new_env = dict(os.environ, KUBEATLAS_IMAGE=new_image)
    url = status_url()
    tls = ssl.create_default_context(cafile=os.environ.get("KUBEATLAS_CA"))
    cid = command(COMPOSE + ["ps", "-q", "app"])
    if not cid or len(cid.splitlines()) != 1:
        raise ValueError("当前 Compose 项目须有一个运行中的 app")
    old = json.loads(command(["docker", "inspect", cid]))[0]
    old_id, new_id = old["Image"], image_id(new_image)
    if old_id == new_id:
        raise ValueError("候选镜像与运行镜像相同")
    config = json.loads(command(COMPOSE + ["--profile", "maintenance", "config", "--format", "json"], new_env))["services"]
    actual = {m["Destination"]: Path(m["Source"]).resolve() for m in old["Mounts"] if m["Type"] == "bind"}
    for mount in config["app"]["volumes"]:
        if actual.get(mount["target"]) != Path(mount["source"]).resolve():
            raise ValueError("运行挂载与配置不一致，请先核对数据及私密目录")
    for service in ("backup", "recovery"):
        for mount in config[service]["volumes"]:
            if not Path(mount["source"]).exists():
                raise ValueError("缺少挂载源 " + mount["source"])
    initial = instance(url, tls)
    print("升级前实例", initial, "原镜像", old_id, "候选镜像", new_id, flush=True)
    # 旧镜像负责备份，候选镜像实际演练目标模式迁移。两次维护均无网络。
    old_env = dict(os.environ, KUBEATLAS_IMAGE=old_id)
    command(COMPOSE + ["run", "--rm", "--no-deps", "backup", "maintenance", "backup", "-help"], old_env)
    command(COMPOSE + ["run", "--rm", "--no-deps", "recovery", "maintenance", "restore", "-help"], new_env)
    command(COMPOSE + ["stop", "app"])
    stopped = json.loads(command(["docker", "inspect", cid]))[0]["State"]
    if stopped["Running"] or stopped["ExitCode"] != 0 or stopped["OOMKilled"]:
        raise ValueError("原进程未正常停机，保留现场供核对")
    backup = json.loads(command(COMPOSE + ["run", "--rm", "--no-deps", "backup", "maintenance", "backup",
                                           "-data-dir", "/data", "-out", "/backups", "-require-drained"], old_env))
    print("已验证恢复点", backup["path"], backup["record"]["databaseSHA256"], flush=True)
    if backup["record"]["source"]["initializedAt"] != initial:
        raise ValueError("备份与运行实例不匹配")
    restored = json.loads(command(COMPOSE + ["run", "--rm", "--no-deps", "recovery", "maintenance", "restore",
                                             "-from", backup["path"], "-out", "/restores"], new_env))
    print("候选模式", restored["record"]["verified"]["schema"], "隔离演练目录", restored["path"], flush=True)
    # 只有演练成功才允许候选程序打开原卷。之后失败须重新核对模式，禁用自动降级。
    command(COMPOSE + ["up", "-d", "--no-deps", "--pull", "never", "app"], new_env)
    current = command(COMPOSE + ["ps", "-q", "app"], new_env)
    if command(["docker", "inspect", "--format", "{{.Image}}", current]) != new_id:
        raise ValueError("启动后的镜像 ID 不匹配")
    for _ in range(30):
        try:
            value = instance(url, tls)
        except OSError:
            time.sleep(1)
            continue
        if value != initial:
            raise ValueError("升级后初始化时间不匹配，请保持入口隔离")
        print("HTTPS 已就绪", value, "运行镜像", new_id, "请将 KUBEATLAS_IMAGE 保存为", new_image)
        return
    raise ValueError("候选程序未通过 HTTPS 就绪检查，请保持入口隔离并检查 app 日志")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("image")
    args = parser.parse_args()
    try:
        upgrade(args.image)
    except (OSError, ValueError, KeyError, subprocess.CalledProcessError) as error:
        sys.exit(f"升级中止。请检查 docker compose ps -a 和上方阶段。{error}")
