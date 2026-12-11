"""通过真实 Chromium 和本轮独立 HTTPS 平台验收表单、结果与共享历史。journeys.py --browser 调用。"""

import base64
from contextlib import contextmanager
import hashlib
import re
from urllib.parse import parse_qs, urlencode, urlsplit

from cryptography import x509
from cryptography.hazmat.primitives import serialization
from playwright.sync_api import expect, sync_playwright

from journeys_fixture import require, resource_path


@contextmanager
def actor_page(platform, actor):
    cert = x509.load_pem_x509_certificate((platform.directory / "tls.pem").read_bytes())
    spki = cert.public_key().public_bytes(serialization.Encoding.DER, serialization.PublicFormat.SubjectPublicKeyInfo)
    with sync_playwright() as runtime:
        browser = runtime.chromium.launch(args=["--ignore-certificate-errors-spki-list=" +
                                               base64.b64encode(hashlib.sha256(spki).digest()).decode()])
        try:
            context = browser.new_context(locale="zh-CN")
            context.add_cookies([{"name": "__Host-kubeatlas-session", "value": actor.http.cookies.get("__Host-kubeatlas-session"),
                                  "url": platform.origin + "/", "secure": True, "httpOnly": True, "sameSite": "Strict"}])
            page = context.new_page()
            page.set_default_timeout(20000)
            yield page
        finally:
            browser.close()


def pod_browser(j):
    pod = j.runtime_pod
    name = j.runtime_name
    def search(page):
        page.get_by_label("应用名称").fill(name)
        page.get_by_role("button", name="搜索", exact=True).click()
        return page.get_by_role("link", name=name, exact=True)
    with actor_page(j.platform, j.writer) as page:
        page.goto(j.platform.origin + "/#overview")
        expect(search(page)).to_have_count(2)
        first = j.planes[0]
        page.get_by_role("link", name=f"只看集群 {first.name} #{first.id}", exact=True).click()
        filtered = search(page)
        expect(filtered).to_have_count(1)
        filtered.click()
        page.get_by_role("link", name=pod["name"], exact=True).click()
        expect(page.locator(".diag-uid")).to_contain_text(pod["uid"])
        expect(page.get_by_text("重启 " + str(pod["restarts"]), exact=True).first).to_be_visible()
        event_count = page.locator("section").filter(has=page.get_by_role("heading", name="实例事件")).locator("li").count()
        require(event_count > 0, "浏览器 Pod 页缺少实例事件")
        logs = {}
        for key, other in (("current", "previous"), ("previous", "current")):
            page.get_by_label("运行实例").select_option(key)
            page.get_by_role("button", name="读取日志").click()
            output = page.get_by_label("日志内容")
            expect(output).to_contain_text(key + "-" + j.token)
            expect(output).not_to_contain_text(other + "-" + j.token)
            logs[key] = True
        page.locator("section[aria-label='容器日志']").screenshot(path=str(j.work / "previous-log.png"))
    with actor_page(j.platform, j.peer) as page:
        page.goto(j.platform.origin + "/#overview")
        expect(search(page)).to_have_count(1)
    return {"podUID": pod["uid"], "searchHits": 2, "clusterFilteredHits": 1, "restrictedUserHits": 1,
            "eventsDisplayed": event_count, "restartsDisplayed": pod["restarts"], "logs": logs,
            "screenshot": "previous-log.png"}


def trend_browser(platform, actor, cluster_id, uid, work):
    with actor_page(platform, actor) as page:
        page.goto(platform.origin + "/#overview?clusterId=" + str(cluster_id))
        page.get_by_label("统计范围").select_option("Node")
        picker = page.get_by_label("采集对象")
        label = picker.locator("option").filter(has_text=uid)
        expect(label).to_have_count(1)
        with page.expect_response(lambda r: "/api/inspection/metrics?" in r.url and uid in r.url and r.status == 200) as response:
            picker.select_option(label.get_attribute("value"))
        series = response.value.json()
        graph = page.locator(".inspection-metrics-cards")
        lines = graph.locator(".inspection-metrics-line")
        expect(lines).to_have_count(2)
        result = {}
        for i, measure in enumerate(("cpu", "memory")):
            points = series[measure]["points"]
            gaps = sum(bool(v.get("breakBefore")) for v in points[1:])
            figure = graph.locator("figure").nth(i)
            slider = figure.get_by_role("slider")
            expect(slider).to_have_attribute("max", str(len(points) - 1))
            expect(lines.nth(i)).to_have_attribute("d", re.compile("^M"))
            path = lines.nth(i).get_attribute("d")
            require(path.count("M") == gaps + 1 and path.count("M") + path.count("L") == len(points),
                    "已绘制的点数或断线数与平台真实样本不一致")
            selected_time = figure.locator("output time")
            slider.press("Home")
            expect(selected_time).to_have_attribute("datetime", points[0]["at"])
            first_at = selected_time.get_attribute("datetime")
            slider.press("End")
            expect(selected_time).to_have_attribute("datetime", points[-1]["at"])
            result[measure] = {"samplesDrawn": len(points), "segmentsDrawn": gaps + 1,
                               "firstAt": first_at, "lastAt": selected_time.get_attribute("datetime")}
        graph.screenshot(path=str(work / "trend.png"))
        return {**result, "screenshot": "trend.png"}


def rollback_browser(j, selections):
    with actor_page(j.platform, j.writer) as page:
        if len(selections) == 1:
            target = selections[0]
            route = {key: target[key] for key in ("clusterId", "namespace", "name", "uid")}
            page.goto(j.platform.origin + "/#resource?" + urlencode({**route, "kind": "Deployment"}))
            page.get_by_role("link", name="选择历史版本回滚", exact=True).click()
        else:
            page.goto(j.platform.origin + "/#releases?id=" + str(j.revision_batch))
            for target in selections:
                label = f"选择 #{target['clusterId']} {target['namespace']} Deployment/{target['name']}"
                page.get_by_role("checkbox", name=label, exact=True).check()
            page.get_by_role("button", name="批量回滚 Deployment").click()
        for target in selections:
            plane = next(p for p in j.planes if p.id == target["clusterId"])
            row = page.locator("li").filter(has_text=f"{plane.name} #{plane.id} /")
            row.get_by_label("目标修订 · " + target["name"]).select_option(target["revision"])
        page.get_by_role("button", name="预览回滚").click()
        page.get_by_role("button", name="确认回滚").click()
        expect(page).to_have_url(re.compile(r"#release-result\?id=\d+$"))
        batch = int(parse_qs(urlsplit(page.url).fragment.partition("?")[2])["id"][0])
    result = j.settled(j.writer, batch)
    require(result["total"] == result["submitted"] == len(selections), "浏览器所选回滚项未全部提交")
    return result


def workload_forms_browser(j):
    plane, namespace = j.planes[0], j.ns[0]
    rows = []
    trace = {"rows": rows}
    j.report.data["workloadForms"] = trace
    with actor_page(j.platform, j.writer) as page:
        for kind in ("CronJob", "Deployment", "StatefulSet", "DaemonSet", "Job"):
            name = j.token + "-web-" + kind.lower()
            trace.update(kind=kind, stage="open form")
            j.report.save()
            page.goto(j.platform.origin + "/#release")
            page.get_by_role("button", name="镜像表单", exact=True).click()
            page.get_by_role("checkbox", name=re.compile(re.escape(plane.name))).check()
            page.get_by_label("工作负载类型").select_option(kind)
            page.get_by_label("工作负载名称").fill(name)
            page.get_by_label("镜像", exact=True).fill(j.image)
            page.get_by_label("容器名称", exact=True).fill("app")
            panel = page.locator("details").filter(has=page.get_by_text("工作负载参数", exact=True))
            if panel.get_attribute("open") is None:
                panel.locator("summary").click()
            if kind in ("Deployment", "StatefulSet"):
                page.get_by_label("副本数").fill("0")
            if kind == "StatefulSet":
                page.get_by_label("治理 Service 名称").fill(name)
            if kind == "CronJob":
                page.get_by_label("调度计划").fill("0 0 1 1 *")
            trace["stage"] = "preview"
            j.report.save()
            page.get_by_role("button", name="预览发布").click()
            expect(page.get_by_text("1 个目标资源项")).to_be_visible()
            trace["stage"] = "confirm"
            j.report.save()
            page.get_by_role("button", name="确认提交").click()
            expect(page).to_have_url(re.compile(r"#release-result\?id=\d+$"))
            batch = int(parse_qs(urlsplit(page.url).fragment.partition("?")[2])["id"][0])
            detail = j.settled(j.writer, batch)
            require(detail["total"] == detail["submitted"] == 1, "镜像表单未独立提交 " + kind)
            item = detail["items"][0]
            obj = plane.obj(kind, namespace, name)
            require(obj["metadata"]["uid"] == item["uid"] and item["kind"] == kind and item["namespace"] == namespace,
                    "表单结果未对应实际工作负载 " + kind)
            rows.append({"kind": kind, "batch": batch, "uid": item["uid"], "submitted": 1})
            trace["stage"] = "submitted"
            j.report.save()
        count = {k: len(plane.get(resource_path(k, namespace))["items"]) for k in ("Service", "Ingress")}
        require(count == {"Service": 0, "Ingress": 0}, "默认镜像表单意外创建访问入口")
    return {"source": "Chromium workload forms and real Kubernetes GET", "clusterUID": plane.uid,
            "namespace": namespace, "rows": rows, "defaultAccessResources": count}


def result_browser(j, batch, count, replicas):
    with actor_page(j.platform, j.writer) as page:
        page.goto(j.platform.origin + "/#release-result?id=" + str(batch))
        progress = page.locator(".release-progress").filter(has_text=f"新版副本就绪 {replicas}/{replicas}")
        expect(progress).to_have_count(count)
        return {"batch": batch, "readyText": progress.all_text_contents(), "visibleTargets": count}


def browser_paths(j):
    certificate = x509.load_pem_x509_certificate((j.platform.directory / "tls.pem").read_bytes())
    public = certificate.public_key().public_bytes(serialization.Encoding.DER, serialization.PublicFormat.SubjectPublicKeyInfo)
    pin = base64.b64encode(hashlib.sha256(public).digest()).decode()
    with sync_playwright() as runtime:
        browser = runtime.chromium.launch(args=["--ignore-certificate-errors-spki-list=" + pin])
        try:
            def page_for(actor):
                context = browser.new_context(locale="zh-CN")
                # 复用经过真实 HTTPS 登录签发的本轮会话，每个角色独立浏览器上下文。
                context.add_cookies([{"name": "__Host-kubeatlas-session", "value": actor.http.cookies.get("__Host-kubeatlas-session"),
                                      "url": j.platform.origin + "/", "secure": True, "httpOnly": True, "sameSite": "Strict"}])
                page = context.new_page()
                page.set_default_timeout(15000)
                return page

            def submitted(page):
                expect(page).to_have_url(re.compile(r"#release-result\?id=\d+$"), timeout=20000)
                return int(parse_qs(urlsplit(page.url).fragment.partition("?")[2])["id"][0])

            p = page_for(j.writer)
            first, second, third = j.planes
            name = j.token + "-web"
            p.goto(j.platform.origin + "/#release")
            p.get_by_role("button", name="镜像表单", exact=True).click()
            p.get_by_role("checkbox", name=re.compile(re.escape(first.name))).check()
            p.get_by_label("工作负载名称").fill(name)
            p.get_by_label("镜像", exact=True).fill(j.image)
            p.get_by_label("容器名称", exact=True).fill("app")
            p.get_by_text("工作负载参数", exact=True).click()
            p.get_by_label("副本数", exact=True).fill("0")
            p.get_by_role("button", name="预览发布").click()
            expect(p.get_by_text("1 个目标资源项")).to_be_visible()
            p.get_by_role("button", name="确认提交").click()
            form_batch = submitted(p)
            expect(p.get_by_text("Deployment / " + name, exact=True)).to_be_visible()
            actual = first.obj("Deployment", j.ns[0], name)
            require(actual["spec"]["replicas"] == 0 and actual["spec"]["template"]["spec"]["containers"][0]["image"] == j.image,
                    "浏览器提交后的真实 Deployment 不匹配")
            peer = page_for(j.peer)
            peer.goto(j.platform.origin + "/#releases?id=" + str(j.secret_batch))
            expect(peer.get_by_text("脱敏历史 YAML", exact=True)).to_have_count(1)
            peer.get_by_text("脱敏历史 YAML", exact=True).click()
            expect(peer.locator("pre.release-code")).to_contain_text("sample-key")
            expect(peer.locator("pre.release-code")).to_contain_text("••••••")
            expect(peer.locator("dd").first).to_have_text("1")
            tested = {"formResultBatch": form_batch, "realObjectUID": actual["metadata"]["uid"],
                      "redactedSecretHistoryRowsAfterRevocation": 1, "chromium": browser.version}
            # envtest 三个修订由本轮显式创建；真实节点模式由控制器自然产生和晋升修订号。
            if j.mode == "envtest":
                revision_name = j.token + "-revisions"
                p.goto(j.platform.origin + "/#releases?id=" + str(j.revision_batch))
                for i, plane in enumerate((first, second)):
                    p.get_by_role("checkbox", name=f"选择 #{plane.id} {j.ns[i]} Deployment/{revision_name}", exact=True).check()
                p.get_by_role("button", name="批量回滚 Deployment").click()
                for plane, rev in ((first, "1"), (second, "2")):
                    row = p.locator("li").filter(has_text=f"{plane.name} #{plane.id} /")
                    row.get_by_label("目标修订 · " + revision_name).select_option(rev)
                p.get_by_role("button", name="预览回滚").click()
                p.get_by_role("button", name="确认回滚").click()
                bulk_batch = submitted(p)
                outcome = j.settled(j.writer, bulk_batch)
                require(outcome["total"] == outcome["submitted"] == 2, "浏览器逐目标选版未全部成功")
                after = [plane.obj("Deployment", ns, revision_name)["spec"]["template"]["metadata"]["annotations"]
                         ["acceptance.kubeatlas.io/version"] for plane, ns in zip((first, second, third), j.ns)]
                require(after == ["1", "2", "3"], "浏览器选版结果与三个实际模板不符")
                tested.update(bulkBatch=bulk_batch, resultingTemplates=after, revisionSource="fixture ReplicaSets")
            return tested
        finally:
            browser.close()
