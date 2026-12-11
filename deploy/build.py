#!/usr/bin/env python3
"""构建 KubeAtlas 本地候选镜像。Python 3.9+、Docker Buildx，可使用 Windows+WSL。
在项目根目录运行 python3 deploy/build.py 新的产物目录。生成源码上下文、镜像及摘要凭据。
--local-go 使用 go.mod 固定的本机工具链和已缓存模块；--docker-wsl 指定 Docker 所在发行版。
只使用构建输入白名单；遇到已有目录或镜像标签时退出，失败产物留在本次目录。
"""

import argparse
import hashlib
import io
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tarfile
import tempfile


ROOT = Path(__file__).resolve().parents[1]
WEB_FILES = ("package.json", "package-lock.json", "index.html", "tsconfig.json", "vite.config.ts")


def run(*args, **kwargs):
    return subprocess.run(args, check=True, **kwargs)


def input_files():
    paths = [ROOT / name for name in ("Dockerfile", ".dockerignore", "go.mod", "go.sum")]
    paths += [p for p in ROOT.glob("*.go") if not p.name.endswith("_test.go")]
    paths += [ROOT / "web" / name for name in WEB_FILES]
    for path in (ROOT / "web/src").rglob("*"):
        if path.is_symlink():
            raise ValueError(f"源码树含符号链接 {path}")
        if path.suffix in {".ts", ".tsx", ".css", ".svg"} and not path.name.endswith((".test.ts", ".test.tsx")):
            paths.append(path)
    return sorted(paths, key=lambda p: p.relative_to(ROOT).as_posix())


def sha256_file(path):
    digest = hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def git_revision(files):
    if not shutil.which("git"):
        return None
    def git(*args):
        return run("git", "-C", ROOT, *args, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL).stdout
    try:
        if Path(os.fsdecode(git("rev-parse", "--show-toplevel").strip())).resolve() != ROOT:
            return None
        revision = git("rev-parse", "HEAD").decode().strip()
        if git("status", "--porcelain", "--untracked-files=normal"):
            return None
        # 只声明提交确实包含的构建字节，避免换行转换或并发编辑导致来源错误。
        for name, digest in files.items():
            if hashlib.sha256(git("show", f"{revision}:{name}")).hexdigest() != digest:
                return None
        return revision
    except subprocess.CalledProcessError:
        return None


def source_archive(path):
    files = {}
    with tarfile.open(path, "x", format=tarfile.USTAR_FORMAT) as archive:
        for p in input_files():
            if not p.is_file() or p.resolve() != p:
                raise ValueError(f"需要普通源码文件 {p}")
            name = p.relative_to(ROOT).as_posix()
            data = p.read_bytes()
            info = tarfile.TarInfo(name)
            info.size, info.mode = len(data), 0o644
            archive.addfile(info, io.BytesIO(data))
            files[name] = hashlib.sha256(data).hexdigest()
    return {"sourceSHA256": sha256_file(path), "gitCommit": git_revision(files), "files": files}


class Docker:
    def __init__(self, distro):
        self.wsl = ["wsl.exe", "-d", distro, "--"] if distro else []

    def __call__(self, *args, **kwargs):
        return run(*self.wsl, "docker", *args, **kwargs)

    def path(self, path):
        if not self.wsl:
            return str(path)
        return run(*self.wsl, "wslpath", "-u", path.resolve().as_posix(), capture_output=True, text=True).stdout.strip()


def local_compile(docker, context, source, work):
    # 工作区来自传给 BuildKit 的同一份白名单 tar，拒绝混入工作树中已编译的 web/dist。
    src = work / "src"
    with tarfile.open(context) as archive:
        for member in archive:
            path = src / member.name
            if not member.isfile() or src not in path.resolve().parents or member.name not in source["files"]:
                raise ValueError("构建上下文含非预期条目")
            data = archive.extractfile(member).read()
            if hashlib.sha256(data).hexdigest() != source["files"][member.name]:
                raise ValueError("构建上下文文件校验失败")
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(data)
    with context.open("rb") as f:
        docker("buildx", "build", "--target", "web-assets", "--output", "type=local,dest=" + docker.path(src / "web/dist"), "-", stdin=f)
    env = dict(os.environ, GOOS="linux", GOARCH="amd64", CGO_ENABLED="0", GOWORK="off", GOFLAGS="", GOPROXY="off")
    version = run("go", "env", "GOVERSION", cwd=src, env=env, capture_output=True, text=True).stdout.strip()
    required = next(line.split()[1] for line in (src / "go.mod").read_text().splitlines() if line.startswith("toolchain "))
    if version != required:
        raise ValueError(f"本地构建需要 {required}，当前为 {version}")
    run("go", "mod", "verify", cwd=src, env=env)
    compiler = work / "compiled"
    binary = compiler / "out/kubeatlas"
    binary.parent.mkdir(parents=True)
    run("go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", binary, ".", cwd=src, env=env)
    return compiler, {"goToolchain": version, "binarySHA256": sha256_file(binary),
                      "webAssets": {p.relative_to(src / "web/dist").as_posix(): sha256_file(p) for p in sorted((src / "web/dist").rglob("*")) if p.is_file()}}


def build(directory, context_only, use_local, distro):
    directory.mkdir(parents=False, exist_ok=False)
    context = directory / "source.tar"
    source = source_archive(context)
    (directory / "source.json").write_text(json.dumps(source, indent=2) + "\n")
    if context_only:
        print(source["sourceSHA256"])
        return
    tag = "kubeatlas:src-" + source["sourceSHA256"]
    docker = Docker(distro)
    docker("info", stdout=subprocess.DEVNULL)
    exists = docker("image", "ls", "--quiet", tag, capture_output=True)
    if exists.stdout.strip():
        raise ValueError(f"目标标签已存在，请核对已构建的镜像 {tag}")
    recipe = {"buildMode": "docker-multistage"}
    with tempfile.TemporaryDirectory(dir=directory) as tmp, context.open("rb") as f:
        options = []
        if use_local:
            compiler, details = local_compile(docker, context, source, Path(tmp))
            recipe = dict(buildMode="docker-web-pinned-host-go-docker-runtime", **details)
            options = ["--platform", "linux/amd64", "--build-arg", "RUNTIME_INPUT=localcompiler", "--build-context", "localcompiler=" + docker.path(compiler)]
        docker("buildx", "build", "--provenance=false", "--output", "type=image,oci-mediatypes=true,unpack=true", "--tag", tag,
               "--metadata-file", docker.path(directory / "buildkit.json"), *options,
               "--build-arg", "SOURCE_SHA256=" + source["sourceSHA256"],
               "--build-arg", "SOURCE_REVISION=" + (source["gitCommit"] or ""), "-", stdin=f)
    info = json.loads(docker("image", "inspect", tag, capture_output=True).stdout)[0]
    meta = json.loads((directory / "buildkit.json").read_text())
    descriptor = meta["containerimage.descriptor"]
    cfg = meta["containerimage.config.digest"]
    if (info["Id"] not in (cfg, descriptor["digest"]) or descriptor["digest"] != meta["containerimage.digest"]
            or descriptor["mediaType"] != "application/vnd.oci.image.manifest.v1+json"
            or info["Config"]["Labels"]["io.kubeatlas.source.sha256"] != source["sourceSHA256"]):
        raise ValueError("BuildKit 输出、源码标记与本机镜像不一致")
    evidence = {"image": tag, "sourceSHA256": source["sourceSHA256"], "gitCommit": source["gitCommit"],
                "platform": info["Os"] + "/" + info["Architecture"], "dockerImageID": info["Id"], "imageConfigDigest": cfg,
                "manifestDigest": descriptor["digest"], "manifestMediaType": descriptor["mediaType"], **recipe}
    (directory / "image.json").write_text(json.dumps(evidence, indent=2) + "\n")
    print(json.dumps(evidence))


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=Path)
    parser.add_argument("--context-only", action="store_true", help="只生成与核对实际源码上下文")
    parser.add_argument("--local-go", action="store_true", help="使用 go.mod 固定的本机工具链和已有模块缓存离线编译 linux/amd64")
    parser.add_argument("--docker-wsl", metavar="DISTRO", help="在 Windows 上选用指定 WSL 发行版的 Docker")
    args = parser.parse_args()
    try:
        build(args.output.resolve(), args.context_only, args.local_go, args.docker_wsl)
    except (OSError, ValueError, KeyError, subprocess.CalledProcessError) as error:
        sys.exit(str(error))
