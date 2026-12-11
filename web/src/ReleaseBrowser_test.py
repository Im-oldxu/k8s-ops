"""发布界面浏览器测试。先在 web 执行 npm run build，再执行 python src/ReleaseBrowser_test.py。
依赖 Python、Playwright 和 Chromium。测试以回环地址提供静态构建，API 均使用本地夹具。
"""

import json
import re
import threading
import unittest
from functools import partial
from http.server import SimpleHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import parse_qs, urlsplit

from playwright.sync_api import expect, sync_playwright


class StaticFiles(SimpleHTTPRequestHandler):
    def log_message(self, *_):
        pass


def manifest(kind, name, namespace=None):
    metadata = {"name": name}
    if namespace:
        metadata["namespace"] = namespace
    return {"apiVersion": "apps/v1" if kind == "Deployment" else "v1", "kind": kind, "metadata": metadata}


def history_row(item_id, cluster, namespace, kind, name, status="submitted", mode="apply"):
    obj = manifest(kind, name, namespace)
    if kind == "Secret":
        obj["data"] = {"token": "••••••"}
    return dict(id=item_id, clusterId=cluster, clusterName=f"集群{cluster}", namespace=namespace, kind=kind, name=name,
                ordinal=item_id - 1, uid=f"uid-{item_id}", status=status, mode=mode, manifest=json.dumps(obj, ensure_ascii=False),
                reason="当时无权发布" if status == "denied" else "", progress="新版副本就绪 1/3" if kind == "Deployment" else "")


class ReleaseBrowser(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        dist = Path(__file__).resolve().parents[1] / "dist"
        if not (dist / "index.html").exists():
            raise RuntimeError("请先在 web 目录运行 npm run build")
        cls.server = ThreadingHTTPServer(("127.0.0.1", 0), partial(StaticFiles, directory=dist))
        cls.thread = threading.Thread(target=cls.server.serve_forever, daemon=True)
        cls.thread.start()
        cls.origin = f"http://127.0.0.1:{cls.server.server_port}"
        cls.runtime = sync_playwright().start()
        cls.browser = cls.runtime.chromium.launch()

    @classmethod
    def tearDownClass(cls):
        cls.browser.close()
        cls.runtime.stop()
        cls.server.shutdown()
        cls.server.server_close()
        cls.thread.join()

    def setUp(self):
        self.scopes = [dict(clusterId=n, clusterName=f"集群{n}", wholeCluster=n == 2,
                            namespaces=[] if n == 2 else ["qa", "staging"]) for n in (1, 2)]
        self.rows = [
            history_row(1, 1, "qa", "Deployment", "orders", mode="form"),
            history_row(2, 2, "prod", "Deployment", "billing"),
            history_row(3, 2, "prod", "Secret", "signing"),
            history_row(4, 1, "staging", "ConfigMap", "settings", "denied"),
        ]
        self.summary = dict(id=70, createdAt="2026-12-11T01:02:03Z", total=4, submitted=3, failed=1, pending=0)
        self.detail_status = 200
        self.revision_status = 200
        self.rv = "100"
        self.writes = []
        self.pages = []
        self.submit_outage = False
        self.skipped = [dict(clusterId=1, ordinal=2, name="temporary-skipped", kind="StorageClass", namespace="", reason="无权发布")]
        self.errors = []
        self.context = self.browser.new_context(locale="zh-CN", viewport={"width": 1280, "height": 800})
        self.page = self.context.new_page()
        self.page.on("pageerror", lambda error: self.errors.append(str(error)))
        self.page.route("**/api/**", self.api)

    def tearDown(self):
        self.context.close()
        self.assertEqual(self.errors, [])

    def api(self, route):
        req = route.request
        url = urlsplit(req.url)
        path, q = url.path, parse_qs(url.query)
        data, status = {}, 200
        if path == "/api/auth/session":
            data = dict(setupRequired=False, user=dict(id=1, username="tester", isAdmin=False), csrfToken="test-csrf")
        elif path == "/api/me/scopes":
            data = {"clusters": self.scopes}
        elif path == "/api/alerts":
            data = {"items": [], "counts": {"unacknowledged": 0}}
        elif path == "/api/resources":
            data = {"items": [], "columns": [], "namespaces": ["qa", "staging"]}
        elif path == "/api/releases" and req.method == "GET":
            self.pages.append(q)
            older = "before" in q
            data = {"batches": [{**self.summary, "id": 40 if older else 70}], "nextBefore": 0 if older else 70}
        elif path == "/api/releases/revisions":
            status = self.revision_status
            data = dict(uid=q["uid"][0], resourceVersion=self.rv,
                        revisions=[dict(revision=str(n), image=f"orders:v{n}") for n in (2, 3)])
        elif path.startswith("/api/releases/") and req.method == "GET":
            status = self.detail_status
            data = {**self.summary, "id": int(path.split("/")[-1]), "items": self.rows}
        elif path == "/api/diagnostics/search":
            data = {"items": [self.rows[0]], "total": 1}
        elif path == "/api/diagnostics/resource":
            data = {**self.rows[0], "instance": "observed", "kind": q["kind"][0], "sources": [], "events": [],
                    "pods": [dict(name="orders-pod", uid="pod", status={"phase": "Ready"}, restarts=0)],
                    "containers": [dict(type="app", name="sidecar")] if q["kind"][0] == "Pod" else []}
        elif req.method == "POST":
            body = req.post_data_json
            self.writes.append((path, body, req.headers.get("x-csrf-token")))
            if path.endswith("/preview"):
                data = {"items": self.plan(body)}
            elif self.submit_outage:
                self.submit_outage = False
                return route.fulfill(status=503, json={"error": "暂时未能取得回执"})
            else:
                data = {"id": 71, "skipped": self.skipped}
        else:
            status = 404
        route.fulfill(status=status, json=data if status == 200 else {"error": "当前对象不可见"})

    def plan(self, body):
        rows = []
        for i, rb in enumerate(body.get("rollbacks", [])):
            rows.append({**rb, "ordinal": i, "kind": "Deployment", "action": "rollback", "allowed": True,
                         "conflict": False, "defaultNamespace": rb["namespace"], "explicitNamespace": rb["namespace"], "issue": ""})
        ordinal = 0
        for doc in body["documents"]:
            for content in doc["yaml"].split("\n---\n"):
                obj = json.loads(content)
                for target in body["targets"]:
                    cid, default = target["clusterId"], target["namespace"]
                    if "clusterIds" in doc and cid not in doc["clusterIds"]:
                        continue
                    explicit = obj["metadata"].get("namespace", "")
                    choice = next((c["namespace"] for c in body["choices"] if c["ordinal"] == ordinal and c["clusterId"] == cid), "")
                    rows.append(dict(clusterId=cid, ordinal=ordinal, kind=obj["kind"], name=obj["metadata"]["name"],
                                     namespace=choice or default, explicitNamespace=explicit, defaultNamespace=default,
                                     conflict=bool(explicit and explicit != default and not choice),
                                     action="update" if cid == 1 and not doc.get("createOnly") else "create",
                                     issue="", allowed=True))
                ordinal += 1
        return rows

    def go(self, hash_route):
        self.page.goto(self.origin + "/" + hash_route)

    def button(self, text):
        return self.page.get_by_role("button", name=text, exact=True)

    def test_creation_sections_keep_invalid_edits_and_preview_explicit_zero(self):
        p = self.page
        self.go("#release?clusterId=1&kind=Deployment&section=probes")
        expect(self.button("探针与生命周期")).to_have_attribute("aria-pressed", "true")
        self.button("常用设置").click()
        p.get_by_role("textbox", name=re.compile("^资源名称")).fill("checkout")
        p.get_by_role("textbox", name=re.compile("^容器镜像")).fill("example.test/checkout:2")
        replicas = p.get_by_role("textbox", name=re.compile("^副本数"))
        replicas.fill("0.5")
        for action in ("控制器策略", "镜像表单", "预览发布"):
            self.button(action).click()
            expect(replicas).to_be_focused()
            expect(replicas).to_have_value("0.5")
        self.assertFalse(self.writes)
        replicas.fill("0")
        self.button("控制器策略").click()
        self.button("预览发布").click()
        expect(self.button("确认提交")).to_be_visible()
        doc = self.writes[-1][1]["documents"][0]
        self.assertTrue(doc["createOnly"])
        submitted_replicas = json.loads(doc["yaml"])["spec"]["replicas"]
        self.assertIs(type(submitted_replicas), int)
        self.assertEqual(submitted_replicas, 0)

    def test_removing_last_root_field_clears_the_creation_draft(self):
        self.go("#release?mode=create&kind=Secret&section=all&clusterId=1")
        live = self.page.get_by_label("当前 YAML 清单")
        expect(live).to_contain_text("type: Opaque")
        self.button("移除字段 metadata").click()
        self.button("移除字段 type").click()
        expect(live).not_to_contain_text("type: Opaque")

    def test_resource_modal_reuses_lost_receipt_and_waits_for_cluster_acknowledgment(self):
        self.skipped = []
        self.rows = [history_row(1, 1, "qa", "ConfigMap", "payments", mode="create", status="sending")]
        self.submit_outage = True
        route = "#resources?kind=ConfigMap&clusterId=1&namespace=qa"
        self.go(route)
        self.page.get_by_role("searchbox", name="搜索资源").fill("pay")
        self.button("创建 ConfigMap").click()
        dialog = self.page.get_by_role("dialog", name="创建 ConfigMap")
        name = dialog.get_by_role("textbox", name=re.compile("^资源名称"))
        name.fill("payments")
        self.button("创建").click()
        expect(self.button("重试获取回执")).to_be_visible()
        expect(name).to_be_disabled()
        self.button("重试获取回执").click()
        expect(dialog.get_by_text("正在等待集群确认创建…", exact=False)).to_be_visible()
        self.assertEqual(len(self.writes), 2)
        self.assertEqual(self.writes[0], self.writes[1])
        self.assertEqual(self.writes[0][1]["targets"], [{"clusterId": 1, "namespace": "qa"}])
        self.rows[0]["status"] = "submitted"
        expect(self.page.get_by_text("已创建 ConfigMap / payments", exact=False)).to_be_visible()
        expect(dialog).to_have_count(0)
        expect(self.page.get_by_role("searchbox", name="搜索资源")).to_have_value("pay")
        self.assertEqual(self.page.url, self.origin + "/" + route)

    def test_revoking_a_namespace_dismisses_its_open_creation_draft(self):
        self.go("#resources?kind=ConfigMap&clusterId=1&namespace=qa")
        self.button("创建 ConfigMap").click()
        dialog = self.page.get_by_role("dialog", name="创建 ConfigMap")
        dialog.get_by_role("textbox", name=re.compile("^资源名称")).fill("private-draft")
        self.scopes[0]["namespaces"] = ["staging"]
        self.page.evaluate("window.dispatchEvent(new Event('focus'))")
        expect(dialog).to_have_count(0)
        expect(self.button("创建 ConfigMap")).to_have_count(0)
        self.assertEqual(self.writes, [])

    def test_form_uses_selected_container_and_keeps_id_on_submit_retry(self):
        p = self.page
        self.go("#release")
        self.button("镜像表单").click()
        p.get_by_role("checkbox", name="集群1").check()
        p.get_by_label("工作负载名称").fill("orders")
        p.get_by_label("镜像", exact=True).fill("example.test/orders:2")
        self.button("查找已有容器").click()
        p.get_by_label("从现有业务容器选择").select_option("sidecar")
        expect(p.get_by_label("容器名称", exact=True)).to_have_value("sidecar")
        self.button("预览发布").click()
        expect(p.get_by_text(re.compile("清单 1 · qa · 更新"))).to_be_visible()
        self.submit_outage = True
        self.button("确认提交").click()
        expect(p.get_by_role("alert")).to_have_text("暂时未能取得回执")
        self.button("确认提交").click()
        expect(p).to_have_url(re.compile(r"#release-result\?id=71$"))
        expect(p.get_by_text("temporary-skipped", exact=False)).to_be_visible()
        expect(p.get_by_text("运行进度 · 新版副本就绪 1/3").first).to_be_visible()
        self.assertEqual(self.writes[-1], self.writes[-2])
        self.assertEqual(self.writes[-1][2], "test-csrf")
        self.assertEqual(len(self.writes[-1][1]["documents"]), 1)
        self.go("#releases?id=71")
        expect(p.get_by_text("回执原因 · 当时无权发布")).to_be_visible()
        expect(p.get_by_text("temporary-skipped", exact=False)).to_have_count(0)

    def test_uploaded_documents_resolve_namespaces_by_global_ordinal_on_mobile(self):
        p = self.page
        p.set_viewport_size({"width": 375, "height": 760})
        self.go("#releases")
        self.button("打开导航菜单").click()
        p.get_by_role("link", name="发布应用", exact=True).click()
        p.get_by_role("checkbox", name="集群1").check()
        p.get_by_role("checkbox", name="集群2").check()
        p.get_by_label("默认命名空间 · 集群2").fill("prod")
        self.button("YAML 清单").click()
        yaml = "\n---\n".join(json.dumps(manifest("ConfigMap", n, ns)) for n, ns in [("first", None), ("second", "staging")])
        p.get_by_label("上传YAML 清单内容").set_input_files({"name": "batch.yaml", "mimeType": "text/yaml", "buffer": yaml.encode()})
        expect(p.get_by_label("YAML 清单内容", exact=True)).to_have_value(yaml)
        self.button("预览发布").click()
        expect(self.button("确认提交")).to_be_disabled()
        p.get_by_label("最终命名空间 · #1 ConfigMap/second").select_option("staging")
        p.get_by_label("最终命名空间 · #2 ConfigMap/second").select_option("prod")
        expect(self.button("确认提交")).to_be_enabled()
        self.assertEqual(self.writes[-1][1]["choices"], [dict(clusterId=1, ordinal=1, namespace="staging"),
                                                        dict(clusterId=2, ordinal=1, namespace="prod")])
        self.assertTrue(p.evaluate("document.documentElement.scrollWidth <= innerWidth"))

    def test_cursor_and_permission_refresh_with_open_history_and_retry(self):
        p = self.page
        self.go("#releases")
        p.get_by_role("link", name="较早批次").click()
        p.get_by_role("link", name="批次 #40").click()
        self.assertIn({"before": ["70"], "limit": ["30"]}, self.pages)
        p.get_by_role("checkbox", name="选择 #1 qa Deployment/orders").check()
        p.get_by_role("checkbox", name="选择 #1 staging ConfigMap/settings").check()
        p.get_by_role("checkbox", name="选择 #2 prod Secret/signing").check()
        self.button("重发所选资源").click()
        expect(p.get_by_label("Deployment/orders 重发清单", exact=True)).to_have_value(self.rows[0]["manifest"])
        secret = p.get_by_label("Secret/signing 重发清单", exact=True)
        expect(secret).to_have_value("")
        self.button("预览发布").click()
        self.assertEqual(len(self.writes), 0)
        secret.fill(json.dumps({**manifest("Secret", "signing", "prod"), "stringData": {"token": "fixture"}}))
        self.button("预览发布").click()
        expect(self.button("确认提交")).to_be_enabled()
        body = self.writes[-1][1]
        self.assertEqual([d["clusterIds"] for d in body["documents"]], [[1], [2], [1]])
        self.assertTrue(body["documents"][0]["form"])
        self.assertNotIn("••••", json.dumps(body, ensure_ascii=False))
        self.assertEqual(body["choices"], [{"clusterId": 1, "ordinal": 2, "namespace": "staging"}])
        self.detail_status = 403
        p.evaluate("window.dispatchEvent(new Event('focus'))")
        expect(p.get_by_text("当前对象不可见")).to_be_visible()
        expect(self.button("确认提交")).to_have_count(0)
        expect(secret).to_have_count(0)
        self.detail_status = 404
        self.go("#releases?id=40")
        expect(p.get_by_text("当前对象不可见")).to_be_visible()
        expect(p.get_by_text("Deployment / orders")).to_have_count(0)

    def test_single_and_bulk_revisions_are_fresh_and_bound_to_each_uid(self):
        p = self.page
        self.go("#resource?clusterId=1&kind=Deployment&namespace=qa&name=orders&uid=uid-1")
        p.get_by_role("link", name="选择历史版本回滚").click()
        p.get_by_label("目标修订 · orders").select_option("3")
        self.button("预览回滚").click()
        expect(p.get_by_text(re.compile("目标修订 3"))).to_be_visible()
        self.rv = "101"
        p.evaluate("window.dispatchEvent(new Event('focus'))")
        expect(p.get_by_text("对象或修订已变化，请重新选版。")).to_be_visible()
        expect(self.button("确认回滚")).to_have_count(0)
        self.go("#releases?id=70")
        p.get_by_role("checkbox", name="选择 #1 qa Deployment/orders").check()
        p.get_by_role("checkbox", name="选择 #2 prod Deployment/billing").check()
        self.button("批量回滚 Deployment").click()
        p.get_by_label("目标修订 · orders").select_option("3")
        p.get_by_label("目标修订 · billing").select_option("2")
        self.button("预览回滚").click()
        self.button("确认回滚").click()
        expect(p).to_have_url(re.compile(r"#release-result\?id=71$"))
        self.assertEqual(self.writes[-1][1]["rollbacks"], [
            dict(clusterId=1, namespace="qa", name="orders", uid="uid-1", resourceVersion="101", revision="3"),
            dict(clusterId=2, namespace="prod", name="billing", uid="uid-2", resourceVersion="101", revision="2"),
        ])
        self.go("#release?rollback=1&clusterId=1&namespace=qa&name=orders&uid=uid-1")
        expect(p.get_by_label("目标修订 · orders")).to_be_visible()
        self.revision_status = 404
        p.evaluate("window.dispatchEvent(new Event('focus'))")
        expect(p.get_by_text("当前对象不可见")).to_be_visible()
        expect(p.get_by_label("目标修订 · orders")).to_have_count(0)

    def test_generated_name_remains_create_only_through_preview_and_submit(self):
        name = "orders-job-67a1001eb258"
        self.rows = [history_row(9, 2, "prod", "Job", name, status="uncertain", mode="create")]
        self.go("#releases?id=70")
        self.page.get_by_role("checkbox", name=f"选择 #2 prod Job/{name}").check()
        self.button("重发所选资源").click()
        expect(self.page.get_by_text(re.compile("按原名称仅新建"))).to_be_visible()
        self.button("预览发布").click()
        self.button("确认提交").click()
        expect(self.page).to_have_url(re.compile(r"#release-result\?id=71$"))
        for _, body, _ in self.writes:
            self.assertEqual(len(body["documents"]), 1)
            document = body["documents"][0]
            self.assertTrue(document["createOnly"])
            self.assertEqual(document["clusterIds"], [2])
            self.assertEqual(json.loads(document["yaml"])["metadata"], {"name": name, "namespace": "prod"})


if __name__ == "__main__":
    unittest.main(verbosity=2)
