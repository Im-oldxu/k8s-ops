"""递归创建表单浏览器专测。安装 web 依赖及 Python Playwright/Chromium 后运行
python web/src/SchemaField_test.py。Vite 在内存打包真实组件和项目样式，失败返回非零。
"""

import json
import re
import subprocess
import unittest
from pathlib import Path

from playwright.sync_api import expect, sync_playwright


WEB = Path(__file__).resolve().parents[1]
HARNESS = """
import { createElement, Fragment, StrictMode, useState } from 'react'
import { createRoot } from 'react-dom/client'
import { flushSync } from 'react-dom'
import { SchemaField, reportSchemaFieldErrors } from '/src/SchemaField.tsx'
import { ManifestEditor } from '/src/ManifestEditor.tsx'
import { creationDocument, newManifest } from '/src/createManifest.ts'
import '/src/styles.css'

const root = createRoot(document.querySelector('form'))
document.querySelector('form').addEventListener('submit', event => {
  event.preventDefault()
  if (reportSchemaFieldErrors(event.target)) window.sent.push(window.documentToSubmit())
})
let instance = 0
function Harness({ initial, grouped, kind, ...props }) {
  const [value, setValue] = useState(initial)
  const [other, setOther] = useState(false)
  window.replaceValue = next => flushSync(() => setValue(next))
  window.documentToSubmit = () => kind ? JSON.parse(creationDocument(kind, value).yaml) : value
  function onChange(next) {
    window.edits++
    window.result = next
    setValue(next)
  }
  const submit = createElement('button', { type: 'submit' }, '发布')
  if (kind) return createElement(Fragment, null, createElement(ManifestEditor, {kind, draft: value, onChange}), submit)
  const editor = createElement(SchemaField, { ...props, value, onChange })
  if (!grouped) return editor
  return createElement(Fragment, null, other ? '另一分组' : editor,
    createElement('button', { type: 'button', onClick: event => {
      if (reportSchemaFieldErrors(event.currentTarget.form)) setOther(!other)
    } }, other ? '返回编辑' : '切换分组'), submit)
}
window.mount = ({ initial, ...props }) => {
  if (props.kind) initial = { ...newManifest(props.kind), ...initial }
  window.edits = 0
  window.sent = []
  window.result = initial
  flushSync(() => root.render(createElement(StrictMode, null, createElement(Harness, {
    ...props, initial, key: ++instance
  }))))
}
"""


def bundle_fixture():
    script = """
import { build, normalizePath } from 'vite'
import { resolve } from 'node:path'
const entry = normalizePath(resolve('src/SchemaField.browser-fixture.js'))
const bundle = await build({ configFile: false, logLevel: 'silent',
  define: { 'process.env.NODE_ENV': JSON.stringify('development') },
  plugins: [{ name: 'field-test', resolveId(id) { if (normalizePath(id) === entry) return entry },
    load(id) { if (normalizePath(id) === entry) return SOURCE } }],
  build: { write: false, lib: { entry, name: 'FieldTest', formats: ['iife'] } }
})
const output = (Array.isArray(bundle) ? bundle[0] : bundle).output
console.log(JSON.stringify({ js: output.find(file => file.type === 'chunk').code,
  css: output.find(file => file.fileName.endsWith('.css')).source }))
""".replace("SOURCE", json.dumps(HARNESS))
    result = subprocess.run(["node", "--input-type=module"], cwd=WEB, input=script,
                            capture_output=True, encoding="utf-8")
    if result.returncode:
        raise RuntimeError(result.stderr)
    return json.loads(result.stdout)


def field(parent, key):
    return parent.locator(f'[data-property="{key}"]')


class SchemaFieldBrowser(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.fixture = bundle_fixture()
        cls.runtime = sync_playwright().start()
        cls.browser = cls.runtime.chromium.launch()

    @classmethod
    def tearDownClass(cls):
        cls.browser.close()
        cls.runtime.stop()

    def setUp(self):
        self.page = self.browser.new_page(viewport={"width": 1120, "height": 800}, locale="zh-CN")
        self.errors = []
        self.page.on("pageerror", lambda exc: self.errors.append(str(exc)))
        self.page.route("http://schema.test/", lambda route: route.fulfill(
            content_type="text/html", body='<!doctype html><meta charset="utf-8"><form class="admin-page"></form>'))
        self.page.goto("http://schema.test/")
        self.page.add_style_tag(content=self.fixture["css"])
        self.page.add_script_tag(content=self.fixture["js"])
        self.page.set_default_timeout(3500)

    def tearDown(self):
        self.page.close()
        self.assertEqual(self.errors, [])

    def mount(self, schema, name, path=None, **props):
        self.page.evaluate("mount", dict(schema=schema, name=name, path=path or name, **props))

    def result(self):
        return json.loads(self.page.evaluate("JSON.stringify(window.result ?? null)"))

    def button(self, name):
        return self.page.get_by_role("button", name=name, exact=True)

    def test_container_picker_nested_edits_and_clear(self):
        item = {"ref": "io.k8s.api.core.v1.Container"}
        self.mount({"type": "array", "items": item}, "containers", "spec.template.spec.containers")
        self.button("添加容器").click()
        row = self.page.locator(".sf-array-row").first
        for key in ("name", "image", "ports", "env", "resources", "volumeMounts", "readinessProbe", "livenessProbe", "startupProbe"):
            expect(field(row, key)).to_be_visible()
        self.assertEqual(self.page.evaluate("edits"), 0)
        field(row, "name").locator("input").fill("api")
        field(row, "image").locator("input").fill("example.test/api:v2")
        port = field(row, "ports")
        port.locator("summary").click()
        port.get_by_role("button", name="添加端口").click()
        field(port, "containerPort").locator("input").fill("8080")
        self.assertEqual(self.result()[0]["ports"], [{"containerPort": 8080}])
        self.button("删除端口 1").click()
        self.assertNotIn("ports", self.result()[0])

        for query, key in [("工作目录", "workingDir"), ("imagepull", "imagePullPolicy")]:
            row.get_by_role("button", name=re.compile("选择可选字段")).first.click()
            search = row.get_by_role("searchbox")
            search.fill(query)
            search.press("Enter")
            expect(field(row, key).locator("input,select")).to_be_focused()
        field(row, "workingDir").locator("input").fill("/srv")
        field(row, "imagePullPolicy").locator("select").select_option("Always")
        self.assertEqual(self.result(), [{"name": "api", "image": "example.test/api:v2",
                                          "workingDir": "/srv", "imagePullPolicy": "Always"}])
        self.button("添加容器").click()
        self.assertEqual(len(self.result()), 1)
        second = self.page.locator(".sf-array-row").last
        field(second, "name").locator("input").fill("sidecar")
        self.button("删除容器 1").click()
        self.assertEqual(self.result(), [{"name": "sidecar"}])
        self.button("删除容器 1").click()
        self.assertIsNone(self.result())

    def test_scalar_types_and_integer_precision(self):
        self.mount({"type": "integer", "format": "int64"}, "runAsUser")
        control = self.page.locator("input")
        for raw in ["9007199254740991", "-9007199254740991", "0"]:
            control.fill(raw)
            self.assertEqual(self.result(), int(raw))
        for raw in ["9007199254740993", "-9007199254740992", "1.5"]:
            control.fill(raw)
            expect(control).to_have_value(raw)
            self.assertFalse(control.evaluate("el => el.checkValidity()"))
            self.assertIsNone(self.result())
        control.fill("")
        self.assertTrue(control.evaluate("el => el.checkValidity()"))
        self.mount({"type": "number"}, "ratio")
        control.fill("2.5e-2")
        self.assertEqual(self.result(), 0.025)
        control.fill("1e309")
        self.assertIsNone(self.result())

        self.mount({"ref": "io.k8s.apimachinery.pkg.util.intstr.IntOrString"}, "targetPort")
        for raw, expected in [("http", "http"), ("0", 0), ("25%", "25%"), ("80", 80)]:
            control.fill(raw)
            self.assertEqual(self.result(), expected)
        self.page.get_by_role("combobox").select_option("text")
        self.assertEqual(self.result(), "80")
        self.mount({"ref": "io.k8s.apimachinery.pkg.api.resource.Quantity"}, "storage")
        for raw in ["0", "128Mi", "250m", "1.5Gi"]:
            control.fill(raw)
            self.assertEqual(self.result(), raw)

        self.mount({"type": "boolean"}, "readOnly")
        select = self.page.locator("select")
        for raw, expected in [("false", False), ("true", True), ("", None)]:
            select.select_option(raw)
            self.assertIs(self.result(), expected)
        self.mount({"type": "string", "enum": ["", "TCP", "UDP"]}, "protocol")
        select.select_option(label="空字符串")
        self.assertEqual(self.result(), "")
        select.select_option("UDP")
        self.assertEqual(self.result(), "UDP")
        select.select_option(label="未设置")
        self.assertIsNone(self.result())

    def test_dictionary_duplicates_literal_keys_and_nested_values(self):
        schema = {"type": "object", "additionalProperties": {"type": "object", "properties": {"count": {"type": "integer"}}}}
        self.mount(schema, "items")
        for _ in range(2):
            self.button("添加键值对").click()
        one, two = self.page.locator(".sf-map-row").all()
        key1, key2 = one.get_by_label("键名 1"), two.get_by_label("键名 2")
        field(one, "count").locator("input").fill("0")
        self.assertIsNone(self.result())
        key1.fill("app.example/key.v1")
        key2.fill("__proto__")
        field(two, "count").locator("input").fill("2")
        self.assertEqual(self.result(), {"app.example/key.v1": {"count": 0}, "__proto__": {"count": 2}})
        self.assertTrue(self.page.evaluate("Object.getPrototypeOf(result) === Object.prototype && !('count' in {})"))
        key2.fill("app.example/key.v1")
        self.assertFalse(key2.evaluate("el => el.checkValidity()"))
        self.assertEqual(self.result()["app.example/key.v1"], {"count": 0})
        key2.fill("constructor")
        self.assertEqual(self.result(), {"app.example/key.v1": {"count": 0}, "constructor": {"count": 2}})
        key1.fill("")
        self.assertEqual(self.result(), {"constructor": {"count": 2}})
        self.button("删除键值对 1").click()
        field(self.page, "count").locator("input").fill("")
        self.assertIsNone(self.result())
        self.button("删除键值对 1").click()
        expect(self.page.locator(".sf-map-row")).to_have_count(0)

    def test_secret_root_and_explicit_sensitive_multiline(self):
        secret = "line-A-fake\nline-B-fake\r\nline-C-fake"
        self.mount({"ref": "io.k8s.api.core.v1.Secret"}, "Secret",
                   initial={"data": {"cert": "opaque-fixture"}, "stringData": {"tls.key": secret}})
        for key in ("data", "stringData"):
            field(self.page, key).locator("summary").click()
        expect(self.page.locator('input[type="password"]')).to_have_count(2)
        source = field(self.page, "stringData")
        source.get_by_label("键名 1").fill("renamed/key")
        self.assertEqual(self.result()["stringData"], {"renamed/key": secret})
        password = source.locator('input[type="password"]')
        password.press("End")
        password.press("X")
        self.assertEqual(self.result()["stringData"]["renamed/key"], secret + "X")
        password.press("ControlOrMeta+a")
        password.evaluate("""el => {
          const clipboardData = new DataTransfer()
          clipboardData.setData('text/plain', 'new-line\\nsecond-line')
          el.dispatchEvent(new ClipboardEvent('paste', {bubbles: true, cancelable: true, clipboardData}))
        }""")
        password.press("Shift+Enter")
        password.press("Z")
        self.assertEqual(self.result()["stringData"], {"renamed/key": "new-line\nsecond-line\nZ"})
        markup = self.page.locator("form").inner_html()
        for fragment in ("line-A-fake", "line-B-fake", "opaque-fixture", "new-line", "second-line"):
            self.assertNotIn(fragment, markup)
        self.assertEqual(self.page.evaluate("localStorage.length + sessionStorage.length"), 0)
        expect(self.page.locator("textarea")).to_have_count(0)
        self.mount({"type": "object", "additionalProperties": {"type": "string"}}, "data",
                   initial={"cert": secret}, sensitive=True)
        expect(self.page.locator('input[type="password"]')).to_have_count(1)
        self.mount({"type": "object", "additionalProperties": {"type": "string"}}, "data", "ConfigMap.data",
                   initial={"config": "first\nsecond"})
        expect(self.page.locator("textarea")).to_have_value("first\nsecond")

    def test_explicit_empty_values_survive_sibling_edits(self):
        self.mount({"ref": "io.k8s.api.core.v1.PersistentVolumeClaimSpec"}, "spec", "PersistentVolumeClaim.spec")
        storage = field(self.page, "storageClassName")
        storage.get_by_role("button", name="设为空字符串").click()
        self.assertEqual(self.result(), {"storageClassName": ""})
        storage.get_by_role("button", name="已设为空字符串 · 撤销").click()
        self.assertIsNone(self.result())

        self.mount({"ref": "io.k8s.api.networking.v1.NetworkPolicySpec"}, "spec", "NetworkPolicy.spec")
        ingress = field(self.page, "ingress")
        ingress.locator("summary").click()
        ingress.get_by_role("button", name="设为空数组 []").click()
        self.assertEqual(self.result(), {"ingress": []})
        self.button("添加入站规则").click()
        self.button("删除入站规则 1").click()
        self.assertEqual(self.result(), {"ingress": []})
        selector = field(self.page, "podSelector")
        selector.locator("summary").click()
        selector.get_by_role("button", name="使用空对象 {}").click()
        self.assertEqual(self.result(), {"ingress": [], "podSelector": {}})
        ingress.get_by_role("button", name="撤销空数组").click()
        self.assertEqual(self.result(), {"podSelector": {}})

        for kind, key in [("ConfigMap", "data"), ("Secret", "data"), ("Secret", "stringData")]:
            with self.subTest(kind=kind, field=key):
                self.mount({"ref": f"io.k8s.api.core.v1.{kind}"}, kind)
                source = field(self.page, key)
                source.locator("summary").click()
                source.get_by_role("button", name="添加键值对").click()
                source.get_by_label("键名 1").fill("empty")
                self.assertIsNone(self.result())
                source.get_by_role("button", name="设为空字符串").click()
                self.assertEqual(self.result(), {key: {"empty": ""}})
                self.assertTrue(self.page.locator("form").evaluate("f => f.checkValidity()"))
                source.get_by_label("键名 1").fill("renamed")
                self.assertEqual(self.result(), {key: {"renamed": ""}})
                source.get_by_role("button", name="删除键值对 1").click()
                self.assertIsNone(self.result())

    def test_invalid_drafts_block_group_unmount_and_submit_until_corrected(self):
        schema = {"type": "object", "properties": {
            "limits": {"type": "object", "properties": {"cpu": {"type": "integer", "format": "int64"}}},
            "immutable": {"type": "boolean"}}}
        self.mount(schema, "settings", initial={"limits": {"cpu": 2}, "immutable": False}, grouped=True)
        group = field(self.page, "limits")
        group.locator("summary").click()
        control = field(group, "cpu").locator("input")
        control.fill("9007199254740993")
        group.locator("summary").click()
        self.button("切换分组").click()
        expect(control).to_be_focused()
        expect(control).to_have_value("9007199254740993")
        self.button("发布").click()
        self.assertEqual(self.page.evaluate("sent"), [])
        control.fill("0")
        self.button("切换分组").click()
        expect(self.button("返回编辑")).to_be_visible()
        self.button("发布").click()
        self.assertEqual(self.page.evaluate("sent"), [{"limits": {"cpu": 0}, "immutable": False}])

        self.mount({"type": "object", "additionalProperties": {"type": "string"}}, "labels",
                   initial={"first": "a", "second": "b"}, grouped=True)
        key = self.page.get_by_label("键名 2")
        key.fill("first")
        self.button("切换分组").click()
        expect(key).to_be_focused()
        self.button("发布").click()
        self.assertEqual(self.page.evaluate("sent"), [])
        key.fill("third")
        self.button("切换分组").click()
        self.button("发布").click()
        self.assertEqual(self.page.evaluate("sent"), [{"first": "a", "third": "b"}])

    def test_required_readonly_lazy_rows_and_narrow_screen(self):
        schema = {"type": "object", "properties": {
            "metadata": {"type": "object", "properties": {
                "uid": {"type": "string"}, "name": {"type": "string"},
                "serverOnly": {"type": "string", "readOnly": True}}},
            "status": {"type": "string"}, "readOnly": {"type": "boolean"},
            "optionalGroup": {"type": "object", "required": ["name"], "properties": {"name": {"type": "string"}}}}}
        self.mount(schema, "Deployment")
        field(self.page, "metadata").locator("summary").click()
        field(self.page, "optionalGroup").locator("summary").click()
        for key in ("uid", "status", "serverOnly"):
            expect(field(self.page, key)).to_have_count(0)
        expect(field(self.page, "readOnly").locator("select")).to_be_visible()
        self.assertTrue(self.page.locator("form").evaluate("f => f.checkValidity()"))
        self.assertEqual(self.page.evaluate("edits"), 0)
        self.page.set_viewport_size({"width": 320, "height": 700})
        self.mount({"type": "array", "items": {"type": "string"}}, "args", initial=[str(i) for i in range(150)])
        expect(self.page.locator(".sf-array-row")).to_have_count(10)
        self.button("添加参数").click()
        expect(self.page.locator(".sf-array-row")).to_have_count(11)
        last = self.page.locator(".sf-array-row").last.locator("input")
        expect(last).to_be_focused()
        last.fill("end")
        self.assertEqual(self.result(), [str(i) for i in range(150)] + ["end"])
        self.page.get_by_role("button", name=re.compile("显示更多")).click()
        expect(self.page.locator(".sf-array-row")).to_have_count(21)
        self.assertTrue(self.page.evaluate("document.documentElement.scrollWidth <= innerWidth"))
        self.page.evaluate("replaceValue", ["external"])
        expect(self.page.locator(".sf-array-row")).to_have_count(1)
        expect(self.page.locator("input")).to_have_value("external")

    def test_manifest_editor_carries_corrected_value_into_creation_document(self):
        self.page.evaluate("mount", {"kind": "Deployment", "initial": {"metadata": {"name": "orders"}}})
        self.page.get_by_label("容器镜像", exact=False).fill("example.test/orders:v2")
        replicas = self.page.get_by_label("副本数", exact=False)
        replicas.fill("9007199254740993")
        scheduling = self.button("调度与存储")
        scheduling.click()
        expect(replicas).to_be_focused()
        expect(replicas).to_have_value("9007199254740993")
        expect(scheduling).to_have_attribute("aria-pressed", "false")
        self.button("发布").click()
        self.assertEqual(self.page.evaluate("sent"), [])
        replicas.fill("0")
        scheduling.click()
        expect(scheduling).to_have_attribute("aria-pressed", "true")
        self.button("发布").click()
        self.assertEqual(self.page.evaluate("sent[0].spec.replicas"), 0)

        self.page.set_viewport_size({"width": 320, "height": 720})
        self.page.evaluate("mount", {"kind": "Secret", "initial": {"metadata": {"name": "fixture"},
                           "stringData": {"cert": "fixture-private-A\nfixture-private-B"}}})
        self.button("全部字段").click()
        field(self.page, "stringData").locator("summary").click()
        expect(self.page.locator('input[type="password"]')).to_have_count(1)
        expect(self.page.get_by_label("当前 YAML 清单")).to_contain_text("••••••")
        self.assertNotIn("fixture-private", self.page.locator("form").inner_html())
        self.assertTrue(self.page.evaluate("document.documentElement.scrollWidth <= innerWidth"))

    def test_required_common_names_and_image_must_be_nonempty(self):
        self.page.evaluate("mount", {"kind": "Deployment"})
        for label in ("资源名称", "容器名称", "容器镜像"):
            with self.subTest(field=label):
                control = self.page.get_by_label(label, exact=False)
                control.fill("")
                self.assertTrue(control.evaluate("el => el.required && el.validity.valueMissing"))
                editor = control.locator("xpath=ancestor::div[contains(@class, 'sf-scalar')][1]")
                expect(editor.get_by_role("button", name=re.compile("空字符串"))).to_have_count(0)
                control.fill("app")
        self.assertTrue(self.page.locator("form").evaluate("f => f.checkValidity()"))


if __name__ == "__main__":
    unittest.main()
