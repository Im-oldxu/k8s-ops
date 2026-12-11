"""资源列表创建弹框、旧收藏和批量创建表单的 Chromium 验收。需 Node.js、Python、Playwright、Chromium 和编译好的 web/dist。
在仓库根运行 python -B tools/preview/verify_create.py。默认核对根 HTML；--dist 目录改用临时生成的离线副本。
加 --artifacts 在全部检查通过后写入 docs/screenshots/resource-create.png 和 test-results/resource-create/browser.json。
同源 API 仅监听本机，file:// 在浏览器断网时运行。失败时返回非零，保留原截图和验收记录。
"""
import argparse
import base64
import hashlib
import json
import re
import tempfile
import uuid
from contextlib import contextmanager, nullcontext
from pathlib import Path
from time import monotonic, sleep
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright

from verify import DESKTOP, MOBILE, ROOT, isolated_server, no_overflow, route_params, screenshot, standalone_copy


ENTRY = "#release?mode=create&kind=Deployment"
BATCH_ENTRY = "#release?clusterId=1&namespace=commerce&kind=Deployment"
APP = "fulfillment-api"
IMAGE = "registry.example.invalid/commerce/fulfillment-api:2.4.0"


def editor(page, kind):
    return page.locator(".mf-editor").filter(has=page.get_by_role("heading", name=kind, exact=True))


def text_field(scope, label):
    return scope.get_by_role("textbox", name=re.compile(r"^" + re.escape(label) + r"(?:\s|$)"))


def group(scope, label):
    summary = scope.locator("summary").filter(has_text=re.compile(r"^" + re.escape(label)))
    detail = summary.locator("..")
    if detail.get_attribute("open") is None:
        summary.click()
    return detail


def go(page, fragment):
    # 与应用链接相同的 hash 导航，保留 file:// 当前文档的演示会话。
    page.evaluate("hash => { location.hash = hash }", fragment)


def check_mode(page, kind):
    expect(page.get_by_role("button", name="详细创建表单")).to_have_attribute("aria-pressed", "true")
    expect(page.get_by_role("combobox", name="资源类型", exact=True)).to_have_value(kind)
    expect(editor(page, kind).get_by_label("当前 YAML 清单")).to_contain_text(f"kind: {kind}")
    no_overflow(page)


def creation_dialog(page, kind, *, click=True):
    title = f"创建 {kind}"
    if click:
        trigger = page.get_by_role("button", name=title, exact=True)
        expect(trigger).to_be_enabled()
        assert trigger.evaluate("el => el instanceof HTMLButtonElement")
        original_url = page.url
        trigger.click()
    dialog = page.get_by_role("dialog", name=title, exact=True)
    expect(dialog.get_by_role("heading", level=2, name=title, exact=True)).to_be_visible()
    assert dialog.evaluate("el => el instanceof HTMLDialogElement && el.matches(':modal')")
    if click:
        expect(page).to_have_url(original_url)
    main = dialog.locator(".mf-editor")
    expect(main).to_have_count(1)
    live = main.get_by_label("当前 YAML 清单")
    expect(live).to_contain_text(f"kind: {kind}")
    expect(dialog.get_by_role("checkbox", name=re.compile("添加 (Service|Ingress)|华东研发|华南联调"))).to_have_count(0)
    for control in dialog.get_by_role("combobox", name=re.compile("资源类型|集群")).all():
        expect(control).to_be_disabled()
    expect(dialog.get_by_role("button", name=re.compile("^(预览发布|确认提交)$"))).to_have_count(0)
    footer = dialog.locator("footer")
    expect(footer.get_by_role("button", name="创建", exact=True)).to_be_in_viewport()
    expect(footer.get_by_role("button", name="取消", exact=True)).to_be_in_viewport()
    assert dialog.evaluate("""el => {
        const box = el.getBoundingClientRect()
        return box.left >= -1 && box.right <= innerWidth + 1 && el.scrollWidth <= el.clientWidth + 1
    }"""), "创建弹框出现横向溢出"
    no_overflow(page)
    return dialog


@contextmanager
def observe_creation(page):
    # file:// 的夹具在页面内处理 fetch，不会触发 Playwright 的网络事件。两种入口都观察实际调用。
    page.evaluate("""() => {
      const original = window.fetch
      const probe = window.createProbe = { calls: [], pending: false, pendingReads: 0, restore: () => { window.fetch = original } }
      window.fetch = async (input, init) => {
        const request = input instanceof Request ? input : null
        const url = new URL(request?.url ?? input, 'https://fixture.invalid')
        const method = (init?.method ?? request?.method ?? 'GET').toUpperCase()
        const call = { method, path: url.pathname, params: Object.fromEntries(url.searchParams) }
        probe.calls.push(call)
        if (method === 'POST' && url.pathname === '/api/releases') {
          const draft = JSON.parse(init?.body ?? await request.clone().text())
          call.targets = draft.targets.map(t => t.clusterId)
          call.createOnly = draft.documents.map(d => d.createOnly === true)
        }
        const response = await original.call(window, input, init)
        if (probe.pending && method === 'GET' && /^\\/api\\/releases\\/\\d+$/.test(url.pathname) && response.ok) {
          // 夹具立即完成。仅在进度用例暂时返回发送中，下次轮询读取原夹具的终态。
          const detail = await response.json()
          detail.pending = 1
          detail.submitted = 0
          detail.items[0].status = 'sending'
          detail.items[0].progress = '正在等待集群确认创建'
          probe.pendingReads++
          return Response.json(detail, { status: response.status, headers: response.headers })
        }
        return response
      }
    }""")
    try:
        yield
    finally:
        page.evaluate("() => { window.createProbe?.restore(); delete window.createProbe }")


def request_mark(page):
    return page.evaluate("window.createProbe.calls.length")


def wait_for_observation(page, predicate, message, arg=None, timeout=5):
    # Playwright 的 wait_for_function 用 eval 重建谓词，file:// 预览的 CSP 会拦截它。
    deadline = monotonic() + timeout
    while not page.evaluate(predicate, arg):
        if monotonic() >= deadline:
            raise AssertionError(message)
        sleep(0.05)


def writes_since(page, mark):
    return page.evaluate("""mark => window.createProbe.calls.slice(mark).filter(call =>
      !['GET', 'HEAD'].includes(call.method) && call.path !== '/api/releases/preview')""", mark)


def batch_ids(page):
    return [batch["id"] for batch in api_read(page, "/api/releases")["batches"]]


def submit_dialog(page, dialog, kind, cluster, namespace, name, *, pending=False):
    original_url = page.url
    expect(dialog).to_contain_text({1: "华东研发", 2: "华南联调"}[cluster])
    old_ids = batch_ids(page)
    mark = request_mark(page)
    if pending:
        page.evaluate("window.createProbe.pending = true")
    dialog.get_by_role("button", name="创建", exact=True).click()
    if pending:
        try:
            wait_for_observation(page, "() => window.createProbe.pendingReads >= 2", "弹框未轮询创建中的资源")
            expect(dialog.get_by_role("status")).to_contain_text(re.compile("正在等待集群确认创建|发送中"))
            expect(page).to_have_url(original_url)
            expect(dialog.locator("footer button[type=submit]")).to_be_disabled()
        finally:
            page.evaluate("window.createProbe.pending = false")
    expect(dialog).to_be_hidden(timeout=12000)
    expect(page).to_have_url(original_url)
    receipt = page.get_by_role("status").filter(has_text="已创建").filter(has_text=name)
    expect(receipt).to_be_visible()
    if kind != "Secret":
        # 列表可处于「全部命名空间」，选定的创建目标不应改变列表的读取范围。
        list_namespace = route_params(page, "resources").get("namespace", "")
        wait_for_observation(page, """({mark, kind, cluster, namespace}) => {
          const calls = window.createProbe.calls.slice(mark)
          const submit = calls.findIndex(c => c.method === 'POST' && c.path === '/api/releases')
          return submit >= 0 && calls.slice(submit + 1).some(c => c.method === 'GET' && c.path === '/api/resources'
            && c.params.kind === kind && c.params.clusterId === String(cluster) && (c.params.namespace || '') === namespace)
        }""", "提交后未刷新当前资源列表", dict(mark=mark, kind=kind, cluster=cluster, namespace=list_namespace), timeout=3)
    writes = writes_since(page, mark)
    assert len(writes) == 1, writes
    assert writes[0] == dict(method="POST", path="/api/releases", params={}, targets=[cluster], createOnly=[True]), writes
    ids = batch_ids(page)
    assert len(ids) == len(old_ids) + 1 and ids[1:] == old_ids, ids
    detail = api_read(page, f"/api/releases/{ids[0]}")
    expect(receipt.get_by_role("link")).to_have_attribute("href", f"#releases?id={ids[0]}")
    row, = detail["items"]
    assert (row["clusterId"], row["namespace"], row["kind"], row["name"], row["mode"], row["status"]) == (
        cluster, namespace, kind, name, "create", "submitted")
    no_overflow(page)
    return detail


def fill_deployment(page):
    main = editor(page, "Deployment")
    text_field(main, "资源名称").fill(APP)
    text_field(main, "容器镜像").fill(IMAGE)
    text_field(main, "容器名称").fill("api")
    text_field(main, "副本数").fill("3")
    main.get_by_role("button", name="容器与资源").click()
    text_field(main, "CPU 请求").fill("250m")
    main.get_by_role("button", name="探针与生命周期").click()
    probe = group(main, "就绪探针")
    http = group(probe, "HTTP 检查")
    text_field(http, "路径").fill("/readyz")
    text_field(http, "端口").fill("8080")
    text_field(probe, "检查周期（秒）").fill("7")
    main.get_by_role("button", name="全部字段").click()
    spec = group(main, "规格")
    spec.get_by_role("textbox", name=re.compile("progressDeadlineSeconds")).fill("180")
    picker = spec.locator(":scope > .sf-body > .sf-picker")
    picker.get_by_role("button", name=re.compile("选择可选字段")).click()
    picker.get_by_role("searchbox").fill("revisionHistoryLimit")
    picker.locator(".sf-matches button").click()
    spec.get_by_role("textbox", name=re.compile("revisionHistoryLimit")).fill("5")
    main.get_by_role("button", name="常用设置").click()
    live = main.get_by_label("当前 YAML 清单")
    for value in [APP, IMAGE, "250m", "/readyz", "periodSeconds: 7", "progressDeadlineSeconds: 180"]:
        expect(live).to_contain_text(value)
    no_overflow(page)


def attach_service(page):
    page.get_by_role("checkbox", name="添加 Service").check()
    srv = editor(page, "Service")
    text_field(srv, "资源名称").fill(APP)
    selector = group(srv, "Pod 标签选择器")
    selector.get_by_role("button", name="添加键值对").click()
    selector.get_by_label("键名 1").fill("app")
    selector.get_by_label("值", exact=True).fill(APP)
    srv.get_by_role("button", name="端口与流量").click()
    port = group(srv, "服务端口")
    text_field(port, "目标端口").fill("8080")
    expect(srv.get_by_label("当前 YAML 清单")).to_contain_text("targetPort: 8080")
    no_overflow(page)


def api_read(page, path):
    return page.evaluate("""async path => {
      const response = await fetch(path, { cache: 'no-store' })
      if (!response.ok || response.headers.get('Cache-Control') !== 'no-store') throw Error(`读取失败 ${response.status}`)
      return response.json()
    }""", path)


def dismiss_draft(page, dialog, *, escape=False, bookmark=False):
    original_url = page.url
    route = urlsplit(original_url).fragment.partition("?")[0]
    params = route_params(page, route)
    before = batch_ids(page)
    mark = request_mark(page)
    text_field(dialog.locator(".mf-editor"), "资源名称").fill("discard-this-draft")
    if escape:
        page.keyboard.press("Escape")
    else:
        dialog.get_by_role("button", name="取消", exact=True).click()
    expect(dialog).to_be_hidden()
    if bookmark:
        params.pop("create", None)
        params.pop("section", None)
        assert route_params(page, route) == params
    else:
        expect(page).to_have_url(original_url)
    assert writes_since(page, mark) == [] and batch_ids(page) == before


def deployment_dialog(page):
    # 冷启动旧收藏会自动打开同一个原生弹框。
    legacy = creation_dialog(page, "Deployment", click=False)
    assert route_params(page, "resources").get("kind") == "Deployment"
    dismiss_draft(page, legacy, escape=True, bookmark=True)
    expect(page.get_by_role("heading", name="Deployments", exact=True)).to_be_visible()
    page.get_by_label("当前命名空间").select_option("commerce")
    expect(page.locator("tbody .rc-ns")).to_have_text(["commerce"] * 3)
    page.get_by_label("搜索资源").fill("orders")
    page.get_by_label("筛选资源状态").select_option("Ready")
    page.get_by_label("资源排序").select_option("new")
    rows = page.locator("tbody th[scope=row]")
    expect(rows).to_have_text(["orders-api"])
    for escape in (False, True):
        dismiss_draft(page, creation_dialog(page, "Deployment"), escape=escape)
    assert writes_since(page, 0) == [] and batch_ids(page) == []

    name = "dialog-fulfillment"
    original_url = page.url
    dialog = creation_dialog(page, "Deployment")
    main = dialog.locator(".mf-editor")
    expect(text_field(main, "资源名称")).to_have_value("")
    text_field(main, "资源名称").fill(name)
    text_field(main, "容器镜像").fill(IMAGE)
    text_field(main, "副本数").fill("2")
    live = main.get_by_label("当前 YAML 清单")
    for value in (name, IMAGE, "replicas: 2", "namespace: commerce"):
        expect(live).to_contain_text(value)
    created = submit_dialog(page, dialog, "Deployment", 1, "commerce", name, pending=True)
    expect(page).to_have_url(original_url)
    expect(page.get_by_label("当前集群")).to_have_value("1")
    expect(page.get_by_label("当前命名空间")).to_have_value("commerce")
    expect(page.get_by_label("搜索资源")).to_have_value("orders")
    expect(page.get_by_label("筛选资源状态")).to_have_value("Ready")
    expect(page.get_by_label("资源排序")).to_have_value("new")
    expect(rows).to_have_text(["orders-api"])
    page.get_by_label("搜索资源").fill(name)
    page.get_by_label("筛选资源状态").select_option("")
    row = page.get_by_role("row").filter(has=page.get_by_role("link", name=name, exact=True))
    expect(row).to_contain_text(IMAGE)

    duplicate = creation_dialog(page, "Deployment")
    main = duplicate.locator(".mf-editor")
    changed = "example.invalid/fulfillment:retry"
    text_field(main, "资源名称").fill(name)
    text_field(main, "容器镜像").fill(changed)
    text_field(main, "副本数").fill("4")
    before = batch_ids(page)
    mark = request_mark(page)
    duplicate.get_by_role("button", name="创建", exact=True).click()
    expect(duplicate.get_by_role("alert")).to_contain_text("同名")
    expect(page).to_have_url(original_url)
    for label, value in [("资源名称", name), ("容器镜像", changed), ("副本数", "4")]:
        expect(text_field(main, label)).to_have_value(value)
    expect(main.get_by_label("当前 YAML 清单")).to_contain_text(changed)
    # 预检可直接拒绝重复名称。如果提交已取得批次，则只能包含该对象的一次失败。
    writes = writes_since(page, mark)
    after = batch_ids(page)
    if writes:
        assert len(writes) == 1 and after[1:] == before
        failed, = api_read(page, f"/api/releases/{after[0]}")["items"]
        assert (failed["name"], failed["mode"], failed["status"]) == (name, "create", "failed")
    else:
        assert after == before
    assert api_read(page, f"/api/releases/{created['id']}") == created
    corrected = name + "-retry"
    text_field(main, "资源名称").fill(corrected)
    retry = submit_dialog(page, duplicate, "Deployment", 1, "commerce", corrected)
    spec = json.loads(retry["items"][0]["manifest"])["spec"]
    assert spec["replicas"] == 4 and spec["template"]["spec"]["containers"][0]["image"] == changed
    expect(row).to_contain_text(IMAGE)
    expect(page.get_by_role("row").filter(has=page.get_by_role("link", name=corrected, exact=True))).to_contain_text(changed)


def scope_dialogs(page):
    before = batch_ids(page)
    mark = request_mark(page)
    for kind, heading, fragment in [("StorageClass", "StorageClasses", "kind=StorageClass&clusterId=2"),
                                    ("Service", "Services", "kind=Service&clusterId=2&namespace=platform")]:
        go(page, "#resources?" + fragment)
        expect(page.get_by_role("heading", name=heading, exact=True)).to_be_visible()
        expect(page.get_by_text("当前范围不可访问", exact=True)).to_be_visible()
        title = f"创建 {kind}"
        expect(page.get_by_role("button", name=title, exact=True).and_(page.locator(":enabled"))).to_have_count(0)
        expect(page.get_by_role("link", name=title, exact=True)).to_have_count(0)
        expect(page.get_by_role("dialog")).to_have_count(0)
    assert writes_since(page, mark) == [] and batch_ids(page) == before

    go(page, "#resources?kind=Service&clusterId=2")
    expect(page.get_by_role("link", name="payment-sandbox", exact=True)).to_be_visible()
    dialog = creation_dialog(page, "Service")
    namespace = dialog.get_by_role("combobox", name=re.compile("命名空间"))
    expect(namespace).to_have_value("")
    options = namespace.locator("option").evaluate_all("opts => opts.map(o => o.value).filter(Boolean).sort()")
    assert options == ["commerce", "staging"], options
    name = "dispatch-service"
    text_field(dialog.locator(".mf-editor"), "资源名称").fill(name)
    mark = request_mark(page)
    dialog.get_by_role("button", name="创建", exact=True).click()
    assert namespace.evaluate("select => select.validity.valueMissing") and writes_since(page, mark) == []
    namespace.select_option("staging")
    expect(dialog.get_by_label("当前 YAML 清单")).to_contain_text("namespace: staging")
    submit_dialog(page, dialog, "Service", 2, "staging", name)
    expect(page.get_by_label("当前命名空间")).to_have_value("")
    expect(page.get_by_role("row").filter(has=page.get_by_role("link", name=name, exact=True))).to_contain_text("staging")

    go(page, "#resources?kind=StorageClass&clusterId=1")
    expect(page.get_by_role("link", name="fast-block", exact=True)).to_be_visible()
    dialog = creation_dialog(page, "StorageClass")
    expect(dialog.get_by_role("combobox", name=re.compile("命名空间"))).to_have_count(0)
    expect(dialog.get_by_role("textbox", name=re.compile("命名空间"))).to_have_count(0)
    main = dialog.locator(".mf-editor")
    name = "dispatch-storage"
    text_field(main, "资源名称").fill(name)
    provisioner = "storage.example.invalid/preview"
    text_field(main, "供应器").fill(provisioner)
    live = main.get_by_label("当前 YAML 清单")
    expect(live).to_contain_text(provisioner)
    expect(live).not_to_contain_text("namespace:")
    detail = submit_dialog(page, dialog, "StorageClass", 1, "", name)
    expect(page.get_by_role("row").filter(has=page.get_by_role("link", name=name, exact=True))).to_contain_text(provisioner)
    manifest = json.loads(detail["items"][0]["manifest"])
    assert "namespace" not in manifest["metadata"] and manifest["provisioner"] == provisioner


def check_manifests(workload, service):
    assert workload["kind"] == "Deployment" and workload["metadata"]["name"] == APP
    spec = workload["spec"]
    assert (spec["replicas"], spec["progressDeadlineSeconds"], spec["revisionHistoryLimit"]) == (3, 180, 5)
    container = spec["template"]["spec"]["containers"][0]
    assert (container["name"], container["image"], container["resources"]["requests"]["cpu"]) == ("api", IMAGE, "250m")
    assert container["readinessProbe"] == {"httpGet": {"path": "/readyz", "port": 8080}, "periodSeconds": 7}
    assert service["kind"] == "Service" and service["metadata"]["name"] == APP
    assert service["spec"]["selector"] == {"app": APP}
    assert service["spec"]["ports"] == [{"port": 80, "protocol": "TCP", "targetPort": 8080}]


def post_event(page, path, online):
    if not online:
        return nullcontext()
    return page.expect_request(lambda req: req.method == "POST" and urlsplit(req.url).path == path)


def submit_multi(page, online):
    text_field(editor(page, "Deployment"), "清单命名空间").fill("platform")
    group(page, "发布目标")
    page.get_by_role("checkbox", name=re.compile("华南联调")).check()
    expect(page.get_by_label(re.compile("默认命名空间.*华南联调"))).to_have_value("commerce")
    page.get_by_role("button", name="预览发布").click()
    expect(page.get_by_role("heading", name="发布预览")).to_be_visible()
    expect(page.locator(".release-preview .release-rows > li")).to_have_count(4)
    conflicts = page.get_by_role("combobox", name=re.compile("最终命名空间"))
    expect(conflicts).to_have_count(2)
    conflicts_before = conflicts.count()
    confirm = page.get_by_role("button", name="确认提交")
    expect(confirm).to_be_disabled()
    page.get_by_label(f"最终命名空间 · #1 Deployment/{APP}").select_option("commerce")
    expect(confirm).to_be_disabled()
    with post_event(page, "/api/releases/preview", online) as reviewed:
        page.get_by_label(f"最终命名空间 · #2 Deployment/{APP}").select_option("platform")
    expect(page.locator(".release-preview .release-status")).to_have_text(["可提交", "可提交", "无权发布", "可提交"])
    no_overflow(page)
    with post_event(page, "/api/releases", online) as sent:
        confirm.click()
    if online:
        body = sent.value.post_data_json
        assert body == reviewed.value.post_data_json
        assert all(set(d) == {"yaml", "createOnly"} and d["createOnly"] is True for d in body["documents"])
        check_manifests(*(json.loads(d["yaml"]) for d in body["documents"]))
    expect(page.get_by_role("heading", name="发布结果")).to_be_visible()
    receipt = page.get_by_role("region", name="本次提交回执")
    expect(receipt).to_contain_text("#2 / platform")
    expect(receipt).to_contain_text("无权发布")
    skipped = receipt.get_by_role("listitem").count()
    expect(page.locator(".release-counts dd")).to_have_text(["3", "3", "0", "0"])
    expect(page.locator(".release-progress").first).to_contain_text("本地演示回执")
    batch = int(route_params(page, "release-result")["id"])
    detail = api_read(page, f"/api/releases/{batch}")
    assert [(i["clusterId"], i["kind"], i["namespace"], i["mode"]) for i in detail["items"]] == [
        (1, "Deployment", "commerce", "create"), (1, "Service", "commerce", "create"), (2, "Service", "commerce", "create")]
    workload, service = [json.loads(i["manifest"]) for i in detail["items"][:2]]
    check_manifests(workload, service)
    no_overflow(page)
    return batch, {"submitted": detail["submitted"], "skipped": skipped, "conflictsResolved": conflicts_before,
                   "results": [{k: row[k] for k in ("clusterId", "namespace", "ordinal", "kind", "status")} for row in detail["items"]],
                   "readinessProbe": workload["spec"]["template"]["spec"]["containers"][0]["readinessProbe"],
                   "servicePorts": service["spec"]["ports"]}


def duplicate(page):
    go(page, BATCH_ENTRY)
    main = editor(page, "Deployment")
    text_field(main, "资源名称").fill(APP)
    text_field(main, "容器镜像").fill("example.invalid/demo:second")
    page.get_by_role("button", name="预览发布").click()
    expect(page.locator(".release-preview .release-reason")).to_contain_text("同名资源已存在")
    page.get_by_role("button", name="确认提交").click()
    expect(page.locator(".release-counts dd")).to_have_text(["1", "0", "1", "0"])
    expect(page.locator(".release-rows .release-status")).to_have_text("提交失败")
    return int(route_params(page, "release-result")["id"])


def fill_secret(main, name):
    text_field(main, "资源名称").fill(name)
    main.get_by_role("button", name="密钥数据").click()
    plain = uuid.uuid4().hex
    encoded = base64.b64encode(uuid.uuid4().bytes).decode()
    for title, key, value in [("文本键值", "api-key", plain), ("Base64 键值", "binary-key", encoded)]:
        fields = group(main, title)
        fields.get_by_role("button", name="添加键值对").click()
        fields.get_by_label("键名 1").fill(key)
        control = fields.get_by_label("值", exact=True)
        expect(control).to_have_attribute("type", "password")
        control.fill(value)
    live = main.get_by_label("当前 YAML 清单")
    for key in ["api-key", "binary-key", "••••••"]:
        expect(live).to_contain_text(key)
    assert plain not in live.inner_text() and encoded not in live.inner_text()
    return plain, encoded


def check_secret_history(page, batch, plain, encoded):
    page.get_by_role("link", name=f"批次 #{batch}", exact=True).click()
    group(page, "脱敏历史 YAML")
    history = page.locator(".release-code")
    expect(history).to_contain_text("api-key: ••••••")
    expect(history).to_contain_text("binary-key: ••••••")
    stored = page.evaluate("""async () => ({local: {...localStorage}, session: {...sessionStorage},
      databases: (await indexedDB.databases()).map(db => db.name)})""")
    assert stored["databases"] == []
    projection = json.dumps([api_read(page, f"/api/releases/{batch}"), api_read(page, "/api/releases"), stored])
    assert plain not in projection and encoded not in projection
    assert all(f'"{field}"' not in history.inner_text() for field in ["data", "stringData"])
    no_overflow(page)


def secret_dialog(page):
    go(page, "#release?mode=create&clusterId=2&namespace=staging&kind=Secret")
    legacy = creation_dialog(page, "Secret", click=False)
    params = route_params(page, "secrets")
    assert params.get("clusterId") == "2" and params.get("namespace") == "staging"
    dismiss_draft(page, legacy, bookmark=True)
    expect(page.get_by_role("heading", name="Secret 查看")).to_be_visible()
    lookup = page.get_by_role("region", name="选择 Secret")
    lookup.get_by_label("Secret 名称").fill("previous-lookup")
    dialog = creation_dialog(page, "Secret")
    name = "dispatch-keys"
    plain, encoded = fill_secret(dialog.locator(".mf-editor"), name)
    detail = submit_dialog(page, dialog, "Secret", 2, "staging", name)
    expect(lookup.get_by_label("集群", exact=True)).to_have_value("2")
    expect(lookup.get_by_label("命名空间", exact=True)).to_have_value("staging")
    expect(lookup.get_by_label("Secret 名称")).to_have_value("previous-lookup")
    visible = page.locator("body").inner_text()
    assert plain not in visible and encoded not in visible
    go(page, "#releases")
    check_secret_history(page, detail["id"], plain, encoded)


def secret_history(page):
    go(page, "#release?clusterId=2&namespace=staging&kind=Secret")
    check_mode(page, "Secret")
    plain, encoded = fill_secret(editor(page, "Secret"), "warehouse-keys")
    page.get_by_role("button", name="预览发布").click()
    expect(page.locator(".release-preview .release-status")).to_have_text("可提交")
    preview_text = page.locator("body").inner_text()
    assert plain not in preview_text and encoded not in preview_text
    page.get_by_role("button", name="确认提交").click()
    expect(page.locator(".release-counts dd")).to_have_text(["1", "1", "0", "0"])
    batch = int(route_params(page, "release-result")["id"])
    page.get_by_role("link", name="发布记录", exact=True).last.click()
    check_secret_history(page, batch, plain, encoded)
    return batch


def yaml_upload(page, batch_ids):
    go(page, "#release?mode=yaml&clusterId=1")
    yaml = b"apiVersion: v1\nkind: ConfigMap\nmetadata: &meta {name: sample}\ndata:\n  note: |\n    example\n---\nkind: Secret\nmetadata: *meta"
    page.get_by_label("上传YAML 清单内容").set_input_files({"name": "multiple.yaml", "mimeType": "text/yaml", "buffer": yaml})
    expect(page.get_by_label("YAML 清单内容", exact=True)).to_have_value(yaml.decode())
    page.get_by_role("button", name="预览发布").click()
    expect(page.get_by_role("alert")).to_contain_text("每份清单仅支持一个 JSON 资源对象")
    expect(page.get_by_role("button", name="确认提交")).to_have_count(0)
    assert [b["id"] for b in api_read(page, "/api/releases")["batches"]] == list(reversed(batch_ids))


def exercise(page, base, online, capture):
    page.goto(base + ENTRY)
    assert page.evaluate("Function.prototype.toString.call(fetch).includes('[native code]')") is online
    if not online:
        expect(page.get_by_label("演示说明")).to_contain_text("模拟数据")
        assert not page.evaluate("navigator.onLine")
    assert batch_ids(page) == []
    with observe_creation(page):
        deployment_dialog(page)
        scope_dialogs(page)
        secret_dialog(page)
        calls = page.evaluate("window.createProbe.calls")
        assert not any(call["path"].endswith("/reveal") or
                       (call["path"] == "/api/resources" and call["params"].get("kind") == "Secret") for call in calls)
    dialog_ids = list(reversed(batch_ids(page)))

    go(page, BATCH_ENTRY)
    check_mode(page, "Deployment")
    assert route_params(page, "release") == dict(clusterId="1", namespace="commerce", kind="Deployment")
    expect(page.locator(".mf-targets summary")).to_contain_text("commerce")
    fill_deployment(page)
    attach_service(page)
    image = None
    if capture:
        page.locator("h1").click()
        page.evaluate("window.scrollTo(0, 0)")
        image = screenshot(page)
    first, multi = submit_multi(page, online)
    ids = [first, duplicate(page), secret_history(page)]
    retained = api_read(page, f"/api/releases/{first}")
    check_manifests(*(json.loads(i["manifest"]) for i in retained["items"][:2]))
    yaml_upload(page, dialog_ids + ids)
    page.reload()
    expect(page.get_by_role("button", name="YAML 清单", exact=True)).to_have_attribute("aria-pressed", "true")
    assert batch_ids(page) == (list(reversed(dialog_ids + ids)) if online else [])
    return image, dialog_ids, ids, multi


def run(dist, artifacts):
    directory = (dist or ROOT / "web/dist").resolve()
    assets = {f.name: hashlib.sha256(f.read_bytes()).hexdigest() for f in (directory / "assets").iterdir() if f.is_file()}
    assert not any(b"fixture.invalid" in f.read_bytes() for f in (directory / "assets").glob("*.js"))
    report = {"assetsSha256": assets, "entry": ENTRY, "batchEntry": BATCH_ENTRY, "runs": []}
    image = None
    with tempfile.TemporaryDirectory() as tmp, isolated_server(directory) as origin, sync_playwright() as runtime:
        standalone = Path(tmp) / "详细创建 离线.html"
        standalone_copy(standalone, directory if dist else None)
        report["standaloneSha256"] = hashlib.sha256(standalone.read_bytes()).hexdigest()
        with runtime.chromium.launch() as browser:
            report["chromium"] = browser.version
            for online, viewport in [(True, DESKTOP), (False, DESKTOP), (False, MOBILE), (True, MOBILE)]:
                mobile = viewport == MOBILE
                base = origin + "/" if online else standalone.as_uri()
                with browser.new_context(locale="zh-CN", timezone_id="Asia/Shanghai", viewport=viewport, device_scale_factor=1,
                                         is_mobile=mobile, has_touch=mobile, offline=not online, service_workers="block") as ctx:
                    page = ctx.new_page()
                    page.set_default_timeout(6000)
                    errors, requests, http_errors = [], [], []
                    page.on("pageerror", lambda exc: errors.append(str(exc)))
                    page.on("request", lambda req: requests.append((req.method, req.url)))
                    page.on("response", lambda res: http_errors.append((urlsplit(res.url).path, res.status)) if res.status >= 400 else None)
                    page.on("console", lambda msg: errors.append(msg.text) if msg.type == "error" and not (
                        online and urlsplit(msg.location.get("url", "")).path == "/api/releases/preview" and "400" in msg.text) else None)
                    shot, dialog_ids, ids, multi = exercise(page, base, online, capture=artifacts and online and not mobile)
                    if shot:
                        image = shot
                    assert not errors, errors
                    if online:
                        assert http_errors == [("/api/releases/preview", 400)], http_errors
                        assert all(u.startswith((base, "data:")) for _, u in requests)
                        assert {urlsplit(u).path for method, u in requests if method != "GET"} == {"/api/releases/preview", "/api/releases"}
                        for name, digest in assets.items():
                            assert hashlib.sha256(ctx.request.get(base + "assets/" + name).body()).hexdigest() == digest
                    else:
                        assert all(u.split("#")[0] == base or u.startswith("data:") for _, u in requests)
                    label = "http" if online else "file"
                    report["runs"].append(dict(transport=label, viewport=viewport, dialogBatchIds=dialog_ids, batchIds=ids, pageErrors=len(errors),
                                               externalRequests=0, multiTarget=multi,
                                               duplicateFailed=1, secretMasked=True, unsupportedYamlRejected=True))
                    print(f"{label} {viewport['width']}x{viewport['height']} passed", flush=True)
    if artifacts:
        assert image[:8] == b"\x89PNG\r\n\x1a\n" and int.from_bytes(image[16:20], "big") == DESKTOP["width"]
        screen = ROOT / "docs/screenshots/resource-create.png"
        result = ROOT / "test-results/resource-create/browser.json"
        result.parent.mkdir(parents=True, exist_ok=True)
        report["screenshot"] = {"path": screen.relative_to(ROOT).as_posix(), "sha256": hashlib.sha256(image).hexdigest(),
                                "viewport": DESKTOP, "transport": "http"}
        for path, data in [(screen, image), (result, (json.dumps(report, ensure_ascii=False, indent=2) + "\n").encode())]:
            candidate = path.with_suffix(".tmp")
            candidate.write_bytes(data)
            candidate.replace(path)
            print(path)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--dist", type=Path, help="候选构建目录，仅生成临时离线副本")
    parser.add_argument("--artifacts", action="store_true", help="全部通过后保存截图和测试记录")
    args = parser.parse_args()
    run(args.dist, args.artifacts)
