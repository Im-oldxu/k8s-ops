"""从 Kubernetes v1.37.0 的创建接口生成离线 TypeScript 字段目录。

项目根目录执行 python -B tools/schema/generate.py，已有产物用 --check 逐字节校验。
需要 Python 3.9+、requests、cryptography，以及项目 envtest 目录中的 etcd 和 kube-apiserver。
--assets 可指定其他二进制目录。控制面仅在临时目录及回环端口运行，退出时回收。
成功后原子更新 web/src/createSchema.ts。校验模式及提取失败时保留原文件。
"""

import argparse
from contextlib import ExitStack
import json
import os
from pathlib import Path
import re
import sys
from tempfile import TemporaryDirectory

import requests

PROJECT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(PROJECT))
from deploy.acceptance.envtest import start_plane


VERSION = "v1.37.0"
COMMIT = "f54c212e3a2f75d674b717a9b29052b20b60aefc"
UPSTREAM = f"https://github.com/kubernetes/kubernetes/blob/{VERSION}"
DISCOVERY = "/openapi/v3"
ASSETS = PROJECT / ".artifacts/dlv-acceptance/assets/controller-tools/envtest"
OUTPUT = PROJECT / "web/src/createSchema.ts"

# 与 release_plan.go 的发布范围一致。根模型名取自各资源 POST 的请求体。
GROUP_KINDS = {
    "api/v1": ("ConfigMap", "PersistentVolume", "PersistentVolumeClaim", "Secret", "Service"),
    "apis/apps/v1": ("DaemonSet", "Deployment", "StatefulSet"),
    "apis/batch/v1": ("CronJob", "Job"),
    "apis/networking.k8s.io/v1": ("Ingress", "IngressClass", "NetworkPolicy"),
    "apis/storage.k8s.io/v1": ("StorageClass",),
}
OBJECT_META = "io.k8s.apimachinery.pkg.apis.meta.v1.ObjectMeta"
WRITABLE_META = {"annotations", "finalizers", "generateName", "labels", "name", "namespace", "ownerReferences"}
POD_SPEC = "io.k8s.api.core.v1.PodSpec"
EPHEMERAL_CLAIM = "io.k8s.api.core.v1.PersistentVolumeClaimTemplate"
STATEFUL_SPEC = "io.k8s.api.apps.v1.StatefulSetSpec"
QUANTITY = "io.k8s.apimachinery.pkg.api.resource.Quantity"
INT_OR_STRING = "io.k8s.apimachinery.pkg.util.intstr.IntOrString"
TEMPLATE_META = {
    "io.k8s.api.core.v1.PodTemplateSpec": {"annotations", "finalizers", "labels"},
    "io.k8s.api.batch.v1.JobTemplateSpec": {"annotations", "labels"},
    EPHEMERAL_CLAIM: {"annotations", "labels"},
}
DESCRIPTION_LIMIT = 220
# 保留源文中完整、可独立阅读的关键语句。其余属性取首句。
EXCERPTS = {
    ("io.k8s.api.core.v1.Secret", "data"):
        "The serialized form of the secret data is a base64 encoded string, representing the arbitrary (possibly non-string) data value here.",
    ("io.k8s.api.core.v1.PersistentVolumeClaimSpec", "dataSource"):
        "If the provisioner or an external controller can support the specified data source, it will create a new volume based on the contents of the specified data source.",
    ("io.k8s.api.core.v1.PodAffinityTerm", "topologyKey"):
        "This pod should be co-located (affinity) or not co-located (anti-affinity) with the pods matching the labelSelector in the specified namespaces",
    ("io.k8s.api.core.v1.TypedObjectReference", "namespace"):
        "Note that when a namespace is specified, a gateway.networking.k8s.io/ReferenceGrant object is required in the referent namespace to allow that namespace's owner to accept the reference.",
    ("io.k8s.api.core.v1.WindowsSecurityContextOptions", "gmsaCredentialSpec"):
        "the contents of the GMSA credential spec named by the GMSACredentialSpecName field.",
}


def fetch_documents(assets):
    with TemporaryDirectory(prefix="kubeatlas-schema-") as tmp, ExitStack() as stack:
        folder = Path(tmp) / "plane"
        plane = start_plane(stack, assets, folder, "schema", False)
        fixture = json.loads(Path(plane["fixture"]).read_bytes())
        session = stack.enter_context(requests.Session())
        session.trust_env = False
        session.verify = str(folder / "ca.pem")
        session.headers.update({"Authorization": "Bearer " + fixture["token"], "Accept": "application/json"})

        def get(path):
            response = session.get(plane["endpoint"] + path, allow_redirects=False, timeout=30)
            if response.status_code != 200:
                raise ValueError(f"读取 {path} 返回 HTTP {response.status_code}")
            return response.json()

        version = get("/version")
        if (version["gitVersion"], version["gitCommit"]) != (VERSION, COMMIT):
            raise ValueError(f"需要 {VERSION} ({COMMIT})，实际为 {version['gitVersion']} ({version['gitCommit']})")
        print(f"{version['gitVersion']}  {plane['endpoint']}{DISCOVERY}", flush=True)
        index = get(DISCOVERY)["paths"]
        urls = {group: index[group]["serverRelativeURL"] for group in GROUP_KINDS}
        documents = {group: get(url) for group, url in urls.items()}
        source = {
            "release": f"https://github.com/kubernetes/kubernetes/releases/tag/{VERSION}",
            "envtest": f"https://github.com/kubernetes-sigs/controller-tools/releases/tag/envtest-{VERSION}",
            "versionedSpecs": f"https://github.com/kubernetes/kubernetes/tree/{VERSION}/api/openapi-spec/v3",
            "gitCommit": version["gitCommit"],
            "discovery": DISCOVERY,
            "documents": urls,
            "attribution": {
                "copyright": "Copyright The Kubernetes Authors.",
                "license": "Apache-2.0",
                "licenseURL": f"{UPSTREAM}/LICENSE",
                "descriptionLanguage": "en",
                "descriptionMaxLength": DESCRIPTION_LIMIT,
            },
            "metadataSources": {
                "podTemplate": f"{UPSTREAM}/pkg/controller/controller_utils.go#L567-L590",
                "cronJobTemplate": f"{UPSTREAM}/pkg/controller/cronjob/utils.go#L244-L267",
                "statefulSetClaims": f"{UPSTREAM}/pkg/controller/statefulset/stateful_set_utils.go#L400-L417",
            },
        }
        return source, documents


def ref_name(ref):
    prefix = "#/components/schemas/"
    if not ref.startswith(prefix) or not ref[len(prefix):]:
        raise ValueError(f"不支持的 OpenAPI 引用 {ref!r}")
    return ref[len(prefix):]


def create_roots(group, document):
    kinds = GROUP_KINDS[group]
    roots = {}
    for path, verbs in document["paths"].items():
        post = verbs.get("post", {})
        gvk = post.get("x-kubernetes-group-version-kind", {})
        kind = gvk.get("kind")
        if kind not in kinds or "{name}" in path or post.get("x-kubernetes-action") != "post":
            continue
        api = f"apis/{gvk['group']}" if gvk["group"] else "api"
        if group != f"{api}/{gvk['version']}":
            raise ValueError(f"创建接口 {path} 的组版本不匹配")
        schema = post["requestBody"]["content"]["*/*"]["schema"]
        name = ref_name(schema["$ref"])
        if kind in roots or gvk not in document["components"]["schemas"][name]["x-kubernetes-group-version-kind"]:
            raise ValueError(f"创建接口 {path} 的模型不唯一或 GVK 不匹配")
        roots[kind] = (name, "/namespaces/{namespace}/" in path)
    if set(roots) != set(kinds):
        raise ValueError(f"{group} 缺少创建接口 {sorted(set(kinds) - set(roots))}")
    return roots


def short_description(raw, model=None, key=None):
    text = " ".join(raw.get("description", "").split())
    excerpt = EXCERPTS.get((model, key))
    if excerpt:
        if excerpt not in text or len(excerpt) > DESCRIPTION_LIMIT:
            raise ValueError(f"短说明与上游不匹配 {model}.{key}")
        return excerpt
    intro = re.split(r"\s+(?:More info:|Possible enum values:|\(see https?://)|, see https?://", text, maxsplit=1)[0]
    first = re.split(r"(?<=[.!?])(?<!e\.g\.)(?<!i\.e\.)\s+", intro, maxsplit=1)[0]
    return first if len(first) <= DESCRIPTION_LIMIT and "://" not in first else ""


def compact(raw, refs, model=None):
    node = {key: raw[key] for key in ("type", "format", "enum") if key in raw}
    ref = raw.get("$ref")
    if "allOf" in raw:
        # kube-openapi 用单项 allOf 为属性引用附加描述或默认值。
        parts = raw["allOf"]
        if len(parts) != 1 or set(parts[0]) != {"$ref"} or ref:
            raise ValueError(f"不支持的 allOf 结构 {parts!r}")
        ref = parts[0]["$ref"]
    if ref:
        node["ref"] = ref_name(ref)
        refs.add(node["ref"])
    if "oneOf" in raw:
        node["oneOf"] = [compact(part, refs) for part in raw["oneOf"]]
    if raw.get("x-kubernetes-int-or-string") or raw.get("format") == "int-or-string":
        node["intOrString"] = True
    if "properties" in raw:
        properties = {}
        for key, child in raw["properties"].items():
            if child.get("readOnly", False):
                continue
            properties[key] = compact(child, refs)
            description = short_description(child, model, key)
            if description:
                properties[key]["description"] = description
        node["properties"] = properties
        required = [key for key in raw.get("required", []) if key in properties]
        if required:
            node["required"] = required
    if "items" in raw:
        node["items"] = compact(raw["items"], refs)
    additional = raw.get("additionalProperties")
    if isinstance(additional, dict):
        node["additionalProperties"] = compact(additional, refs)
    elif additional is True:
        node["additionalProperties"] = {}
    return node


def writable_fields(raw):
    return {k: v for k, v in raw["properties"].items() if k not in ("apiVersion", "kind", "status")}


def scope_metadata(properties, components, keys):
    # 保留 ObjectMeta 引用，局部 properties 是此位置可实际填写的完整集合。
    metadata = components[OBJECT_META]["properties"]
    properties["metadata"] = {
        **properties["metadata"],
        "properties": {key: metadata[key] for key in sorted(keys)},
    }


def create_model(name, components, namespaced, refs):
    raw = components[name]
    if "properties" in raw:
        properties = raw["properties"].copy()
        if name in namespaced:
            properties = writable_fields(raw)
            if not namespaced[name]:
                scope_metadata(properties, components, WRITABLE_META - {"namespace"})
        elif name == OBJECT_META:
            properties = {key: value for key, value in properties.items() if key in WRITABLE_META}
        elif name == POD_SPEC:
            del properties["ephemeralContainers"]
        elif name in TEMPLATE_META:
            scope_metadata(properties, components, TEMPLATE_META[name])
        elif name == STATEFUL_SPEC:
            # StatefulSet 用模板 name 构造 PVC 名，继承自身命名空间，保留模板其余用户元数据。
            claims = properties["volumeClaimTemplates"]
            item = claims["items"]
            pvc_fields = writable_fields(components[ref_name(item["$ref"])])
            scope_metadata(pvc_fields, components, WRITABLE_META - {"namespace", "generateName"})
            properties["volumeClaimTemplates"] = {**claims, "items": {**item, "properties": pvc_fields}}
        raw = {**raw, "properties": properties}
    node = compact(raw, refs, name)
    if name == QUANTITY:
        # 原规范以 string | number 表示 Quantity。format 供界面识别带单位的输入。
        node["format"] = "quantity"
    if name in (QUANTITY, INT_OR_STRING):
        node["description"] = short_description(raw)
    return node


def extract(documents):
    by_group = {group: create_roots(group, doc) for group, doc in documents.items()}
    resources = {kind: entry for group_roots in by_group.values() for kind, entry in group_roots.items()}
    roots = {kind: name for kind, (name, _) in resources.items()}
    namespaced = dict(resources.values())
    schemas = {}
    for group, document in documents.items():
        components = document["components"]["schemas"]
        pending = {roots[kind] for kind in by_group[group]}
        visited = set()
        while pending:
            name = pending.pop()
            if name in visited:
                continue
            visited.add(name)
            node = create_model(name, components, namespaced, pending)
            if name in schemas and node != schemas[name]:
                raise ValueError(f"不同组版本中的可达模型 {name} 定义不一致")
            schemas[name] = node
    return dict(sorted(roots.items())), dict(sorted(schemas.items()))


def render(source, roots, schemas):
    header = Path(__file__).with_name("createSchema.ts.in").read_text(encoding="utf-8").rstrip()
    license_text = Path(__file__).with_name("LICENSE.kubernetes.txt").read_text(encoding="ascii")
    source = {**source, "attribution": {
        **source["attribution"],
        "modifications": "Selected create fields, restricted metadata by context and excerpted official descriptions.",
        "licenseText": license_text,
    }}
    notice = f"/*! @license Kubernetes {VERSION} | Copyright The Kubernetes Authors. | Apache-2.0 | {UPSTREAM}/LICENSE */"
    declarations = [("schemaVersion: string", VERSION), ("schemaSource", source),
                    ("roots: Record<string, string>", roots), ("schemas: Record<string, Schema>", schemas)]
    sections = [notice, header] + [f"export const {name} = {json.dumps(value, ensure_ascii=False, indent=2)}"
                                   for name, value in declarations]
    # 界面通常只导入 schemas，来源随模型表交付。Symbol 避免混入模型枚举。
    sections.append("Object.defineProperty(schemas, Symbol.for('kubeatlas.openapi.source'), { value: schemaSource })")
    return ("\n\n".join(sections) + "\n").encode("utf-8")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--assets", type=Path, default=ASSETS, help="含 etcd 和指定版本 kube-apiserver 的目录")
    parser.add_argument("--check", action="store_true", help="与仓库产物逐字节比较")
    args = parser.parse_args()
    assets = args.assets.resolve()
    for binary in ("etcd", "kube-apiserver"):
        path = assets / (binary + (".exe" if os.name == "nt" else ""))
        if not path.is_file():
            parser.error(f"缺少 {path}，请通过 --assets 指定 envtest 二进制目录")
    source, documents = fetch_documents(assets)
    roots, schemas = extract(documents)
    data = render(source, roots, schemas)
    if args.check:
        if not OUTPUT.is_file() or OUTPUT.read_bytes() != data:
            raise SystemExit(f"{OUTPUT} 与实际 OpenAPI 不一致，请重新生成")
    else:
        with TemporaryDirectory(dir=OUTPUT.parent, prefix=".create-schema-") as tmp:
            path = Path(tmp) / OUTPUT.name
            path.write_bytes(data)
            path.replace(OUTPUT)
    fields = sum(len(schema.get("properties", {})) for schema in schemas.values())
    descriptions = sum("description" in field for s in schemas.values() for field in s.get("properties", {}).values())
    print(f"{len(roots)} 个根，{len(schemas)} 个可达模型，{fields} 个模型直接属性，"
          f"{descriptions} 项带官方短说明，{len(data)} 字节")


if __name__ == "__main__":
    main()
