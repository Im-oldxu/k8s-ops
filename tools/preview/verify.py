"""资源控制台浏览器验收。需 Node.js、Python、Playwright 及其 Chromium，先构建正式前端和单文件预览。
在仓库根运行 python tools/preview/verify.py。加 --screenshots 在全部检查通过后更新两张控制台截图。
用 --dist 指定候选构建时在临时目录生成同源对应的单文件，跳过根预览一致性检查。
校验离线文件、窄屏操作和使用隔离 API 的正式构建。临时服务只监听本机，测试结束自动关闭。
"""
import argparse
import re
import shutil
import subprocess
import tempfile
from contextlib import contextmanager
from pathlib import Path
from urllib.parse import parse_qs, urlsplit

from playwright.sync_api import expect, sync_playwright


ROOT = Path(__file__).resolve().parents[2]
TOOL = ROOT / "tools/preview/resource-console.mjs"
DESKTOP = {"width": 1440, "height": 1024}
MOBILE = {"width": 390, "height": 844}
ORDERS = "orders-api-7685fdb9d7-4m7qk"
CRASH = "checkout-worker-7b8fc54579-m9w4s"
PULL = "catalog-api-6cfd7c6979-vh8lq"


@contextmanager
def isolated_server(dist=None):
    args = ["node", TOOL, "serve"] + ([dist] if dist else [])
    proc = subprocess.Popen(args, cwd=ROOT, stdout=subprocess.PIPE, text=True, encoding="utf-8")
    try:
        address = proc.stdout.readline().strip()
        assert re.fullmatch(r"http://127\.0\.0\.1:\d+", address), "隔离服务启动失败"
        yield address
    finally:
        proc.terminate()
        try:
            proc.wait(timeout=5)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait()
        proc.stdout.close()


def standalone_copy(path, dist=None):
    if dist is None:
        subprocess.run(["node", TOOL, "check"], check=True)
        shutil.copyfile(ROOT / "index.html", path)
    else:
        with path.open("wb") as output:
            subprocess.run(["node", TOOL, "render", dist], check=True, stdout=output)


def no_overflow(page):
    assert page.evaluate("document.documentElement.scrollWidth <= innerWidth"), "页面出现整体横向溢出"


def nav(page, group, link):
    if page.viewport_size == MOBILE:
        page.get_by_role("button", name="打开导航菜单").click()
    menu = page.get_by_role("navigation", name="主导航")
    toggle = menu.get_by_role("button", name=group, exact=True)
    if toggle.get_attribute("aria-expanded") == "false":
        toggle.click()
    menu.get_by_role("link", name=link, exact=True).click()
    expect(page.get_by_role("heading", name="Secret 查看" if link == "Secrets" else link, exact=True)).to_be_visible()


def initial(page, url):
    page.goto(url)
    expect(page.get_by_role("heading", name="Pods", exact=True)).to_be_visible()
    expect(page.locator("tbody tr")).to_have_count(12)
    expect(page.locator(".rc-stats dd")).to_have_text(["12", "10", "2", "4"])
    expect(page.get_by_role("row", name=re.compile(CRASH))).to_contain_text("CrashLoopBackOff")
    expect(page.get_by_role("row", name=re.compile(PULL))).to_contain_text("ImagePullBackOff")
    assert page.locator(".brand img").first.evaluate("img => img.complete && img.naturalWidth > 0")
    no_overflow(page)


def route_params(page, route):
    name, _, query = urlsplit(page.url).fragment.partition("?")
    assert name == route, page.url
    return {key: value[0] for key, value in parse_qs(query).items()}


def pod(page, name):
    page.get_by_role("link", name=name, exact=True).click()
    drawer = page.get_by_role("dialog", name=name)
    expect(drawer).to_be_visible()
    params = route_params(page, "resources")
    assert params["name"] == name and params["kind"] == "Pod"
    expect(drawer).to_contain_text(params["uid"])
    no_overflow(page)
    return drawer, params["uid"]


def screenshot(page):
    page.mouse.move(0, 0)
    page.evaluate("document.fonts.ready.then(() => true)")
    return page.screenshot(animations="disabled")


def tab(drawer, name):
    button = drawer.get_by_role("group", name="详情视图").get_by_role("button", name=name, exact=True)
    button.click()
    expect(button).to_have_attribute("aria-pressed", "true")


def crash_tabs(page, drawer):
    expect(drawer.get_by_role("group", name="详情视图").get_by_role("button")).to_have_text(["概览", "容器", "事件", "日志"])
    expect(drawer.get_by_role("button", name="概览")).to_have_attribute("aria-pressed", "true")
    tab(drawer, "容器")
    container = drawer.get_by_role("listitem").filter(has_text="worker")
    expect(container).to_contain_text("等待中")
    expect(container).to_contain_text("重启 6")
    tab(drawer, "事件")
    expect(drawer.get_by_role("listitem").filter(has_text="BackOff")).to_contain_text("警告")
    tab(drawer, "日志")
    logs = drawer.get_by_role("region", name="容器日志")
    logs.get_by_label("运行实例").select_option("previous")
    logs.get_by_role("button", name="读取日志").click()
    expect(logs.get_by_label("日志内容")).to_contain_text(f"[演示日志] commerce/{CRASH}")
    expect(logs.get_by_label("日志内容")).to_contain_text("连接队列超时")
    expect(logs.get_by_text("已读完本次日志。")).to_be_visible()
    assert route_params(page, "resources")["name"] == CRASH
    no_overflow(page)


def related_pods(page):
    page.get_by_role("link", name="orders-api", exact=True).click()
    drawer = page.get_by_role("dialog", name="orders-api")
    expect(drawer).to_contain_text("2/2")
    deployment_uid = route_params(page, "resources")["uid"]
    tab(drawer, "关联 Pod")
    links = drawer.get_by_role("listitem").get_by_role("link")
    expect(links).to_have_text([ORDERS, "orders-api-7685fdb9d7-8p9vs"])
    links.first.click()
    selected = page.get_by_role("dialog", name=ORDERS)
    params = route_params(page, "resources")
    assert params["kind"] == "Pod" and params["namespace"] == "commerce" and params["uid"] != deployment_uid
    expect(selected).to_contain_text(params["uid"])
    tab(selected, "容器")
    expect(selected.get_by_role("listitem")).to_have_count(2)
    expect(selected.get_by_text("telemetry", exact=True)).to_be_visible()
    page.go_back()
    expect(drawer).to_contain_text(deployment_uid)
    return drawer


def diagnoses(page, name, previous=False):
    drawer, uid = pod(page, name)
    drawer.get_by_role("link", name="查看事件与容器日志").click()
    expect(page.get_by_role("heading", name="实例事件")).to_be_visible()
    params = route_params(page, "resource")
    assert (params["name"], params["uid"], params["namespace"]) == (name, uid, "commerce")
    logs = page.get_by_role("region", name="容器日志")
    if previous:
        expect(page.get_by_text("BackOff", exact=True)).to_be_visible()
        logs.get_by_label("运行实例").select_option("previous")
    logs.get_by_role("button", name="读取日志").click()
    output = logs.get_by_label("日志内容")
    expect(output).to_contain_text(f"[演示日志] commerce/{name}")
    expect(output).to_contain_text("连接队列超时" if previous else "GET /healthz 200")
    expect(logs.get_by_text("已读完本次日志。")).to_be_visible()
    if not previous:
        logs.get_by_label("容器", exact=True).select_option("telemetry")
        expect(output).to_have_count(0)
        logs.get_by_role("button", name="读取日志").click()
        expect(output).to_contain_text("接收应用指标")
        logs.get_by_label("运行实例").select_option("previous")
        logs.get_by_role("button", name="读取日志").click()
        expect(logs.get_by_role("alert")).to_contain_text("没有上一次运行日志")
    page.get_by_role("link", name="返回资源列表").click()
    expect(page.get_by_role("heading", name="Pods", exact=True)).to_be_visible()


def scope_and_kind(page):
    cluster = page.get_by_label("当前集群")
    namespace = page.get_by_label("当前命名空间")
    namespace.select_option("commerce")
    expect(page.locator("tbody tr")).to_have_count(5)
    expect(page.locator("tbody .rc-ns")).to_have_text(["commerce"] * 5)
    state = page.get_by_label("筛选资源状态")
    state.select_option("CrashLoopBackOff")
    expect(page.locator("tbody tr")).to_have_count(1)
    expect(page.get_by_role("row", name=re.compile(CRASH))).to_be_visible()
    state.select_option("")
    page.get_by_label("搜索资源").fill("does-not-exist")
    expect(page.get_by_text("没有匹配的资源")).to_be_visible()
    page.get_by_role("button", name="清除筛选").click()
    diagnoses(page, CRASH, previous=True)
    expect(namespace).to_have_value("commerce")
    cluster.select_option("2")
    expect(page.locator("tbody tr")).to_have_count(3)
    expect(page.get_by_role("link", name=ORDERS, exact=True)).to_have_count(0)
    expect(namespace.locator("option")).to_have_text(["全部可见命名空间", "commerce", "staging"])
    namespace.select_option("staging")
    expect(page.locator("tbody tr")).to_have_count(2)
    expect(page.locator("tbody .rc-ns")).to_have_text(["staging", "staging"])
    nav(page, "网络", "Services")
    expect(page.get_by_role("row", name=re.compile("payment-sandbox"))).to_contain_text("10.53.8.35")
    namespace.select_option("commerce")
    expect(page.get_by_role("row", name=re.compile("orders-api"))).to_contain_text("10.53.4.12")
    cluster.select_option("1")
    expect(page.get_by_role("row", name=re.compile("orders-api"))).to_contain_text("10.43.16.20")
    expect(page.get_by_role("table")).not_to_contain_text("payment-sandbox")
    namespace.select_option("commerce")
    nav(page, "工作负载", "Deployments")
    expect(page.locator("tbody tr")).to_have_count(3)
    drawer = related_pods(page)
    drawer.get_by_role("link", name="更新工作负载").click()
    expect(page.get_by_role("heading", name="发布应用")).to_be_visible()
    params = route_params(page, "release")
    assert params.pop("mode", "form") == "form"
    assert params == {"clusterId": "1", "namespace": "commerce", "kind": "Deployment", "name": "orders-api"}
    expect(page.get_by_label("工作负载名称")).to_have_value("orders-api")
    expect(page.get_by_role("checkbox", name=re.compile("华东研发"))).to_be_checked()
    expect(page.get_by_label(re.compile("默认命名空间.*华东研发"))).to_have_value("commerce")
    page.get_by_role("button", name="查找已有容器").click()
    expect(page.get_by_label("从现有业务容器选择").locator("option")).to_have_text(["选择容器", "api", "telemetry"])
    nav(page, "配置", "Secrets")
    expect(page.get_by_role("heading", name="Secret 查看")).to_be_visible()
    assert route_params(page, "secrets")["clusterId"] == "1"
    expect(page.get_by_label("命名空间", exact=True)).to_have_value("commerce")
    page.get_by_label("Secret 名称").fill("registry-pull")
    page.get_by_role("button", name="查看键名").click()
    keys = page.get_by_role("region", name="Secret 键名")
    expect(keys).to_contain_text(".dockerconfigjson")
    expect(keys.get_by_label("值已遮盖")).to_be_visible()


def phone(page, url):
    initial(page, url)
    table = page.locator(".rc-table-scroll")
    assert table.evaluate("e => e.scrollWidth > e.clientWidth")
    table.evaluate("e => e.scrollLeft = e.scrollWidth")
    assert table.evaluate("e => e.scrollLeft > 0")
    table.evaluate("e => e.scrollLeft = 0")
    drawer, _ = pod(page, CRASH)
    box = drawer.bounding_box()
    assert box and box["x"] >= 0 and box["x"] + box["width"] <= MOBILE["width"] + 1
    expect(drawer.get_by_role("link", name="查看事件与容器日志")).to_be_in_viewport()
    crash_tabs(page, drawer)
    tab(drawer, "概览")
    drawer.get_by_role("button", name="关闭资源详情").click()
    nav(page, "工作负载", "Deployments")
    related_pods(page).get_by_role("button", name="关闭资源详情").click()
    nav(page, "网络", "Services")
    expect(page.get_by_role("heading", name="Services", exact=True)).to_be_visible()
    expect(page.get_by_role("dialog", name="导航菜单")).to_have_count(0)
    page.get_by_label("当前集群").select_option("2")
    page.get_by_label("当前命名空间").select_option("staging")
    expect(page.get_by_role("row", name=re.compile("payment-sandbox"))).to_be_visible()
    no_overflow(page)


def matrix(page):
    # 按实际 DOM 中的导航逐类打开。Secret 只能具名查看，单独验证。
    visited = set()
    for group in ["工作负载", "网络", "配置", "存储", "集群资源"]:
        menu = page.get_by_role("navigation", name="主导航")
        toggle = menu.get_by_role("button", name=group, exact=True)
        if toggle.get_attribute("aria-expanded") == "false":
            toggle.click()
        links = toggle.locator("..").get_by_role("link")
        for name in links.all_text_contents():
            if name == "Secrets":
                continue
            menu.get_by_role("link", name=name, exact=True).click()
            expect(page.get_by_role("heading", name=name, exact=True)).to_be_visible()
            expect(page.locator("tbody tr").first).to_be_visible()
            assert page.locator("table").evaluate(
                "t => [...t.tBodies[0].rows].every(r => r.cells.length === t.tHead.rows[0].cells.length)")
            no_overflow(page)
            visited.add(name)
    assert len(visited) == 16, visited


def run(write_screens, dist=None):
    images = {}
    with tempfile.TemporaryDirectory() as tmp, isolated_server(dist) as origin, sync_playwright() as runtime:
        standalone = Path(tmp) / "资源预览 copy.html"
        standalone_copy(standalone, dist)
        with runtime.chromium.launch() as browser:
            common = dict(locale="zh-CN", timezone_id="Asia/Shanghai", device_scale_factor=1, service_workers="block")
            for online, size in [(False, DESKTOP), (False, MOBILE), (True, DESKTOP)]:
                with browser.new_context(**common, offline=not online, viewport=size, is_mobile=size == MOBILE,
                                         has_touch=size == MOBILE) as ctx:
                    page = ctx.new_page()
                    page.set_default_timeout(6000)
                    errors, requests = [], []
                    page.on("pageerror", lambda exc: errors.append(str(exc)))
                    def console(message):
                        if message.type != "error":
                            return
                        url = urlsplit(message.location.get("url", ""))
                        params = parse_qs(url.query)
                        # 未重启的 telemetry 读取上一次日志会返回 409，已核对界面的具体原因。
                        if (url.path.endswith(f"/pods/{ORDERS}/logs") and params.get("previous") == ["true"]
                                and params.get("container") == ["telemetry"] and "409" in message.text):
                            return
                        errors.append(message.text)

                    page.on("console", console)
                    page.on("request", lambda req: requests.append((req.method, req.url)))
                    url = origin if online else standalone.as_uri()
                    if size == MOBILE:
                        phone(page, url)
                    else:
                        initial(page, url)
                        if online:
                            assert page.evaluate("Function.prototype.toString.call(fetch).includes('[native code]')")
                            expect(page.locator("#offline-preview-note")).to_have_count(0)
                            images["resource-console"] = screenshot(page)
                        else:
                            expect(page.get_by_label("演示说明")).to_contain_text("模拟数据")
                        drawer, uid = pod(page, CRASH)
                        crash_tabs(page, drawer)
                        if online:
                            images["resource-console-detail"] = screenshot(page)
                        original = page.url
                        page.goto(original.replace(uid, "de000001-a711-4de0-8000-ffffffffffff"))
                        expect(page.get_by_role("dialog", name="实例已不可见")).to_be_visible()
                        page.goto(original)
                        page.reload()
                        expect(drawer).to_contain_text(uid)
                        page.keyboard.press("Escape")
                        expect(drawer).to_have_count(0)
                        diagnoses(page, ORDERS)
                        scope_and_kind(page)
                        initial(page, url)
                        matrix(page)
                        if not online:
                            blocked = page.evaluate("""async () => Promise.all([
                              fetch('/api/resources?clusterId=2&kind=Node'),
                              fetch('/api/resources?clusterId=1&kind=Secret'),
                              fetch('/api/releases', {method:'POST'}),
                              fetch('/api/inspection/clusters/1/namespaces/commerce/secrets/registry-pull/reveal', {method:'POST'}),
                              fetch('https://fixture-external.invalid/api/auth/session')
                            ].map(async r => (await r).status))""")
                            assert blocked == [404, 400, 403, 405, 404], blocked
                    assert not errors, errors
                    if online:
                        assert all(u.startswith((origin + "/", "data:")) for _, u in requests), requests
                        assert all(m == "GET" for m, _ in requests), requests
                        assert not any("kind=Secret" in u and "/api/resources?" in u for _, u in requests)
                        assert any("/namespaces/commerce/secrets/registry-pull" in u for _, u in requests)
                        for _, asset in {(m, u) for m, u in requests if "/assets/" in u}:
                            path = (dist or ROOT / "web/dist") / urlsplit(asset).path.lstrip("/")
                            assert ctx.request.get(asset).body() == path.read_bytes()
                    else:
                        assert all(u.startswith("data:") or u.split("#")[0] == url for _, u in requests), requests
            print(f"Chromium {browser.version}: standalone desktop/mobile and isolated web/dist passed")
    if dist is None:
        subprocess.run(["node", TOOL, "check"], check=True)
    if write_screens:
        for name, image in images.items():
            assert image[:8] == b"\x89PNG\r\n\x1a\n" and int.from_bytes(image[16:20], "big") == DESKTOP["width"]
            path = ROOT / "docs/screenshots" / f"{name}.png"
            tmp = path.with_suffix(".new.png")
            tmp.write_bytes(image)
            tmp.replace(path)
            print(path)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--screenshots", action="store_true", help="更新两张正式构建的浏览器截图")
    parser.add_argument("--dist", type=Path, help="验收候选前端构建，在临时目录内生成离线副本")
    args = parser.parse_args()
    run(args.screenshots, args.dist)
