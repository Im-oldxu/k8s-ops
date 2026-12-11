#!/usr/bin/env python3
"""单容器隔离验收。Linux、Python 3.9+、Docker Compose、openssl、可 chown 的本机临时目录。
python3 deploy/test_container.py 初始镜像 候选镜像 新证据文件。创建随机项目、回环端口及临时数据。
只清理本次创建的容器与网络，失败时保留私有测试目录供诊断。
"""

import argparse
import hashlib
import http.cookiejar
import io
import json
import os
from pathlib import Path
import secrets
import shutil
import socket
import ssl
import subprocess
import sys
import tarfile
import tempfile
import time
import urllib.request
import uuid


HERE = Path(__file__).resolve().parent


def check(ok, message):
    if not ok:
        raise ValueError(message)


def cmd(args, env=None, reject=None):
    proc = subprocess.run(args, env=env, capture_output=True, text=True, timeout=120)
    if reject:
        check(proc.returncode != 0 and reject in proc.stderr, f"未按预期拒绝操作 {args[0]}: {proc.stderr}")
    elif proc.returncode:
        raise ValueError(f"{args[0]} 退出码 {proc.returncode}: {proc.stderr} {proc.stdout}")
    return proc.stdout.strip()


def image_evidence(ref, work):
    image = json.loads(cmd(["docker", "image", "inspect", ref]))[0]
    cfg = image["Config"]
    check(cfg["User"] == "65532:65532" and cfg["Entrypoint"] == ["/kubeatlas"], "入口或用户错误")
    archive = work / "image.tar"
    cmd(["docker", "image", "save", "-o", str(archive), ref])
    with tarfile.open(archive) as tar:
        def blob(descriptor):
            digest = descriptor["digest"]
            data = tar.extractfile("blobs/" + digest.replace(":", "/")).read()
            check("sha256:" + hashlib.sha256(data).hexdigest() == digest, "镜像 blob 摘要错误")
            return data
        descriptors = json.load(tar.extractfile("index.json"))["manifests"]
        actual = None
        while descriptors:
            descriptor = descriptors.pop()
            manifest = json.loads(blob(descriptor))
            descriptors.extend(manifest.get("manifests", []))
            if "config" in manifest and image["Id"] in (manifest["config"]["digest"], descriptor["digest"]):
                actual = descriptor
                blob(manifest["config"])
                break
        check(actual is not None and actual["mediaType"] == "application/vnd.oci.image.manifest.v1+json", "OCI 镜像归档无法匹配运行配置")
        paths = []
        for layer in manifest["layers"]:
            with tarfile.open(fileobj=io.BytesIO(blob(layer))) as files:
                paths += [p.name for p in files if p.isfile() or p.issym() or p.islnk()]
        check(paths == ["kubeatlas"], f"运行镜像存在额外文件 {paths}")
    archive.unlink()
    return {"image": ref, "platform": image["Os"] + "/" + image["Architecture"], "dockerImageID": image["Id"],
            "imageConfigDigest": manifest["config"]["digest"],
            "manifestDigest": actual["digest"], "manifestMediaType": actual["mediaType"], "files": paths,
            "gitCommit": cfg["Labels"].get("org.opencontainers.image.revision") or None,
            "sourceSHA256": cfg["Labels"]["io.kubeatlas.source.sha256"]}


def test(old_image, new_image, output):
    check(os.geteuid() == 0, "临时测试目录需要 chown 到容器 UID 65532")
    check(not output.exists(), "证据文件已存在")
    work = Path(tempfile.mkdtemp(prefix="kubeatlas-dlv-"))
    project = "ka-dlv-" + uuid.uuid4().hex[:12]
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    origin = f"https://localhost:{port}"
    private = work / "private"
    env = {k: v for k, v in os.environ.items() if not k.startswith(("KUBEATLAS_", "COMPOSE_"))}
    env.update(COMPOSE_PROJECT_NAME=project, KUBEATLAS_HOME=str(work), KUBEATLAS_PORT=str(port), KUBEATLAS_IMAGE=old_image,
               KUBEATLAS_URL=origin, KUBEATLAS_CA=str(private / "tls.crt"))
    compose = ["docker", "compose", "-f", str(HERE / "compose.yaml")]
    def dc(*args, reject=None):
        return cmd(compose + list(args), env, reject)
    def recovery(*args, reject=None):
        return dc("run", "--rm", "--no-deps", "recovery", "maintenance", *args, reject=reject)
    steps = []
    fixture_id = None
    try:
        previous = image_evidence(old_image, work)
        candidate = image_evidence(new_image, work)
        check(previous["imageConfigDigest"] != candidate["imageConfigDigest"], "升级验收需要两个不同镜像")
        for name in ("data", "private", "backups", "restores"):
            p = work / name
            p.mkdir(mode=0o700)
            os.chown(p, 65532, 65532)
        cmd(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "2", "-subj", "/CN=localhost",
             "-addext", "subjectAltName=DNS:localhost,DNS:dlv-api,IP:127.0.0.1", "-keyout", str(private / "tls.key"), "-out", str(private / "tls.crt")])
        os.chown(private / "tls.key", 65532, 65532)
        cmd(["docker", "run", "--rm", "--network", "none", "--read-only", "--mount", f"type=bind,src={private},dst=/private",
             old_image, "-init-secrets", "/private"])
        trust = ssl.create_default_context(cafile=str(private / "tls.crt"))
        def browser():
            return urllib.request.build_opener(urllib.request.HTTPSHandler(context=trust),
                                                urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))
        agent = browser()
        def get(path):
            with agent.open(origin + path, timeout=4) as response:
                return json.load(response)
        def post(path, body):
            csrf = get("/api/auth/session")["csrfToken"]
            req = urllib.request.Request(origin + path, data=json.dumps(body).encode(), method="POST",
                                         headers={"Origin": origin, "Content-Type":"application/json", "X-CSRF-Token": csrf})
            with agent.open(req, timeout=10) as response:
                response.read()
        def ready():
            for _ in range(40):
                try:
                    return get("/api/status")["initializedAt"]
                except OSError:
                    time.sleep(.5)
            raise ValueError("HTTPS 未就绪")
        user = {"username": "dlv-admin", "password": secrets.token_urlsafe(26)}
        dc("up", "-d", "--no-deps", "app")
        initialized = ready()
        with agent.open(origin + "/") as response:
            check(b'id="root"' in response.read(), "未访问到嵌入页面")
        post("/api/auth/bootstrap", dict(user, bootstrapToken=(private / "bootstrap.token").read_text().strip()))
        post("/api/groups", {"name": "dlv-ops"})
        dc("restart", "app")
        check(ready() == initialized, "重启后实例变化")
        agent = browser()
        post("/api/auth/login", user)
        check(get("/api/auth/session")["user"]["isAdmin"], "重启后登录失败")
        steps.extend(["verified_tls_and_embedded_ui", "bootstrap_and_login_after_restart"])
        dc("run", "--rm", "--no-deps", "backup", reject="数据目录正在使用")
        cmd([sys.executable, str(HERE / "upgrade.py"), new_image], env)
        env["KUBEATLAS_IMAGE"] = new_image
        check(ready() == initialized and get("/api/auth/session")["user"]["isAdmin"], "升级后实例或会话未保留")
        steps.append("distinct_image_upgrade_with_backup_and_candidate_migration")
        dc("stop", "app")
        marker = work / "fixture-id"
        marker.write_text(project)
        fixture_image = cmd(["docker", "image", "inspect", "--format", "{{.Id}}", "node:24-bookworm-slim"])
        fixture_args = ["--read-only", "--user", "65532:65532", "--cap-drop", "ALL",
                        "--mount", f"type=bind,src={HERE / 'fixtures/recovery.mjs'},dst=/fixture.mjs,readonly",
                        "--mount", f"type=bind,src={marker},dst=/fixture-id,readonly"]
        cmd(["docker", "run", "--rm", "--network", "none", *fixture_args, "--mount", f"type=bind,src={work / 'data'},dst=/data",
             "--mount", f"type=bind,src={private},dst=/private,readonly", fixture_image, "node", "/fixture.mjs", "seed", project])
        fixture_id = cmd(["docker", "run", "-d", "--rm", "--network", project + "_default", "--network-alias", "dlv-api", *fixture_args,
                          "--mount", f"type=bind,src={private / 'tls.crt'},dst=/tls/tls.crt,readonly",
                          "--mount", f"type=bind,src={private / 'tls.key'},dst=/tls/tls.key,readonly",
                          fixture_image, "node", "/fixture.mjs", "serve", project])
        backup = json.loads(dc("run", "--rm", "--no-deps", "backup"))
        check(backup["state"] == "backup_verified" and backup["record"]["source"]["permissions"]["groups"] == 1,
              "备份未保留测试组")
        def host(container_path):
            return work / container_path.lstrip("/")
        raw = host(backup["path"]) / "snapshot.sqlite"
        original = work / "data/kubeatlas.db"
        def filehash(p):
            return hashlib.sha256(p.read_bytes()).hexdigest()
        saved_hash = filehash(original)
        damaged = work / "backups/broken"
        shutil.copytree(raw.parent, damaged)
        with (damaged / "snapshot.sqlite").open("r+b") as f:
            f.write(b"broken")
        for p in [damaged, *damaged.iterdir()]:
            os.chown(p, 65532, 65532)
        env["KUBEATLAS_IMAGE"] = new_image
        recovery("restore", "-from", "/backups/broken", reject="SHA-256")
        # recovery 默认输出 /restores，且没有挂载运行中的 /data。
        isolated = json.loads(recovery("restore", "-from", backup["path"]))
        review = isolated["record"]
        check(isolated["state"] == "isolated_review_required" and review["verified"]["sessions"] == 0, "隔离会话撤销失败")
        before, frozen = review["source"], review["verified"]
        check(before["releaseItems"] == {"pending":1, "sending":1, "uncertain":1, "unresolvedBatches":1, "scheduledItems":3}
              and frozen["releaseItems"] == {"pending":0, "sending":0, "uncertain":3, "unresolvedBatches":1, "scheduledItems":0},
              "隔离发布状态或调度不符")
        check(before["clusterCredentials"] == frozen["clusterCredentials"] == 1
              and before["credentialCiphertextsSHA256"] == frozen["credentialCiphertextsSHA256"]
              and before["executionManifests"] == 3 and frozen["executionManifests"] == 2
              and before["permissions"] == frozen["permissions"] and frozen["permissions"]["activeNamespaceGrants"] == 1, "凭据、作用域或清单不符")
        cmd(["docker", "run", "--rm", "--network", "none", "--read-only", "--mount",
             f"type=bind,src={host(isolated['path'])},dst=/data", "--mount", f"type=bind,src={private},dst=/run/kubeatlas,readonly", new_image],
            reject="禁止启动")
        check(filehash(original) == saved_hash and filehash(raw) == backup["record"]["databaseSHA256"], "原数据或备份发生变化")
        steps.extend(["online_backup_rejected", "default_offline_backup", "corrupt_backup_rejected", "offline_restore_and_startup_guard"])
        active = json.loads(recovery("approve-restore", "-data-dir", isolated["path"], "-review-sha256", review["databaseSHA256"]))
        check(active["record"]["verified"]["releaseItems"]["scheduledItems"] == 2, "仅有效清单可安排只读核对")
        check(not cmd(["docker", "logs", fixture_id]), "切换前发生目标集群访问")
        env["KUBEATLAS_DATA"] = str(host(active["path"]))
        dc("up", "-d", "--no-deps", "app")
        check(ready() == initialized and get("/api/auth/session")["user"] is None, "切换后旧会话仍可用")
        post("/api/auth/login", user)
        check(any(g["name"] == "dlv-ops" for g in get("/api/groups")["groups"]), "未恢复账号或组")
        running = json.loads(cmd(["docker", "inspect", dc("ps", "-q", "app")]))[0]
        check(running["Image"] in (candidate["dockerImageID"], candidate["imageConfigDigest"]) and running["HostConfig"]["ReadonlyRootfs"],
              "运行镜像或只读根文件系统不符")
        mounts = {m["Destination"]: m for m in running["Mounts"]}
        check(not mounts["/run/kubeatlas"]["RW"] and mounts["/data"]["RW"], "挂载权限错误")
        expected_reads = [f"GET /api/v1/namespaces/orders/configmaps/config-{i} authorized" for i in (1, 2)]
        for _ in range(40):
            calls = cmd(["docker", "logs", fixture_id]).splitlines()
            if all(call in calls for call in expected_reads):
                break
            time.sleep(.5)
        check(all(call in calls for call in expected_reads), "切换后未使用原凭据核对两项远端对象")
        check(all(call.startswith("GET ") for call in calls), "恢复后发往测试集群的请求包含写操作")
        check(all("config-3" not in call for call in calls), "过期项仍访问远端对象")
        steps.extend(["encrypted_credential_preserved", "expired_manifest_removed", "pending_sending_uncertain_frozen",
                      "restored_worker_get_only_with_original_credential"])
        steps.extend(["approved_cutover", "old_session_revoked", "restored_account_login_and_groups", "verified_running_image_and_mounts"])
        evidence = {"project": project, "dockerServer": cmd(["docker", "version", "--format", "{{.Server.Version}}"]),
                    "compose": cmd(["docker", "compose", "version", "--short"]), "initial": previous, "candidate": candidate,
                    "initializedAt": initialized, "backupSHA256": backup["record"]["databaseSHA256"],
                    "isolatedSHA256": review["databaseSHA256"], "approvedSHA256": active["record"]["databaseSHA256"],
                    "before": before, "isolated": frozen, "approved": active["record"]["verified"], "reconciliation": expected_reads,
                    "observedMutatingRequests": 0, "checks": steps}
        with output.open("x") as f:
            json.dump(evidence, f, indent=2)
            f.write("\n")
    finally:
        if fixture_id:
            cmd(["docker", "stop", "--time", "2", fixture_id])
        dc("down", "--timeout", "15")
        if not output.is_file():
            print("失败现场", work, file=sys.stderr)
    shutil.rmtree(work)
    print(output)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("old_image")
    parser.add_argument("new_image")
    parser.add_argument("output", type=Path)
    a = parser.parse_args()
    test(a.old_image, a.new_image, a.output)
