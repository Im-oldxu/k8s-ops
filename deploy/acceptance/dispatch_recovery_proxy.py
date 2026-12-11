"""DLV-04 专项使用的回环 HTTPS 代理。只转发到已由 Plane 核验的一个 K3s。

由 dispatch_recovery.py 启动。写操作限定为本轮具名 ConfigMap，回执故障发生在
真实 API 返回之后。只保留方法、状态、对象标识与操作标记摘要。
"""

from hashlib import sha256
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import re
import secrets
import socket
import ssl
import threading
from urllib.parse import parse_qs, urlsplit

from envtest import local_tls
from journeys_fixture import CheckFailed, MARKER, RUN_LABEL, require, session, utc


CONFIGMAP = re.compile(r"/api/v1/namespaces/([a-z0-9-]+)/configmaps(?:/([a-z0-9-]+))?")
REVIEWS = {"/apis/authentication.k8s.io/v1/selfsubjectreviews",
           "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews"}


def marker_hash(value):
    return sha256(value.encode("utf-8")).hexdigest() if value else None


def identity(obj):
    meta = obj["metadata"]
    return {"uid": meta["uid"], "resourceVersion": meta["resourceVersion"],
            "markerSHA256": marker_hash(meta.get("annotations", {}).get(MARKER))}


class Receipt:
    def __init__(self, drop):
        self.drop = drop
        self.committed = threading.Event()
        self.release = threading.Event()
        self.finished = threading.Event()


class Proxy(ThreadingHTTPServer):
    request_queue_size = 64
    daemon_threads = False

    def __init__(self, stack, directory, plane, resources):
        self.plane, self.resources = plane, resources
        self.gates, self.writes, self.reads, self.errors = {}, [], [], []
        self.generation = 1
        self.secret = secrets.token_urlsafe(32)
        directory.mkdir(mode=0o700)
        local_tls(directory)
        super().__init__(("127.0.0.1", 0), Handler)
        stack.callback(self.server_close)
        tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        tls.load_cert_chain(directory / "tls.pem", directory / "tls.key")
        self.socket = tls.wrap_socket(self.socket, server_side=True)
        self.endpoint = f"https://127.0.0.1:{self.server_port}"
        self.ca = (directory / "ca.pem").read_text(encoding="ascii")
        self.thread = threading.Thread(target=self.serve_forever, daemon=True)
        self.thread.start()
        stack.callback(self.close)

    def close(self):
        if self.thread.is_alive():
            self.shutdown()
            self.thread.join()
            self.server_close()

    def hold(self, name, *, drop):
        gate = self.gates[name] = Receipt(drop)
        return gate


class Handler(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def dispatch(self):
        proxy = self.server
        if not secrets.compare_digest(self.headers.get("Authorization", ""), "Bearer " + proxy.secret):
            self.send_error(403)
            return
        try:
            self.forward()
        except (BrokenPipeError, ConnectionResetError, ConnectionAbortedError, ssl.SSLEOFError):
            # 旧平台中止时，其他在途的巡检读取也可能关闭套接字。
            self.close_connection = True
        except Exception as exc:
            reason = str(exc) if isinstance(exc, CheckFailed) else type(exc).__name__
            proxy.errors.append(f"{self.command} {urlsplit(self.path).path} {reason}")
            self.close_connection = True
            try:
                self.send_error(502)
            except OSError:
                pass

    def forward(self):
        proxy, method = self.server, self.command
        plane, generation = proxy.plane, proxy.generation
        url = urlsplit(self.path)
        require(not url.scheme and not url.netloc and self.path.startswith("/") and not url.fragment,
                "代理只接受本次固定上游的相对路径")
        size = int(self.headers.get("Content-Length", 0))
        require(0 <= size <= 65536 and not self.headers.get("Transfer-Encoding"), "测试代理请求长度无效")
        body = self.rfile.read(size) if size else None
        match = CONFIGMAP.fullmatch(url.path)
        name = match[2] if match and match[2] in proxy.resources and proxy.resources[match[2]] == match[1] else None
        attempt = None
        if method != "GET" and not (method == "POST" and url.path in REVIEWS):
            require(match and method in ("POST", "PATCH", "PUT"), "出现计划外的上游写入")
            meta = json.loads(body)["metadata"]
            name = meta["name"]
            require(proxy.resources.get(name) == match[1] == meta["namespace"] and
                    (match[2] is None if method == "POST" else match[2] == name) and
                    meta["labels"].get(RUN_LABEL) == plane.token and meta.get("annotations", {}).get(MARKER),
                    "上游写入与本轮资源或标记不符")
            attempt = {"name": name, "namespace": match[1], "method": method, "platformGeneration": generation,
                       "forwardedAt": utc(), "requestMarkerSHA256": marker_hash(meta["annotations"][MARKER])}
            proxy.writes.append(attempt)

        headers = {k: self.headers[k] for k in ("Content-Type", "Accept", "User-Agent") if k in self.headers}
        headers["Accept-Encoding"] = "identity"
        watch = method == "GET" and parse_qs(url.query).get("watch") == ["true"]
        # 客户端只凭本机代理令牌接入。上游 TLS 和认证使用清单中的当前上下文。
        with session() as upstream:
            if "Authorization" in plane.http.headers:
                headers["Authorization"] = plane.http.headers["Authorization"]
            response = upstream.request(method, plane.endpoint + self.path, data=body, headers=headers,
                                        verify=plane.http.verify, cert=plane.http.cert,
                                        timeout=(3, 45 if watch else 8), stream=watch, allow_redirects=False)
            if watch:
                # 平台的正常 watch 在 30 秒后结束，空闲时也须立刻送出响应头。
                with response:
                    self.close_connection = True
                    self.respond(response)
                    for chunk in response.iter_content(8192):
                        self.wfile.write(chunk)
                return
        if attempt is not None:
            attempt.update(upstreamHTTP=response.status_code, upstreamReturnedAt=utc())
            if response.status_code in (200, 201):
                attempt.update(identity(response.json()))
                if response.headers.get("Audit-Id"):
                    attempt["upstreamAuditID"] = response.headers["Audit-Id"]
                gate = proxy.gates.get(name)
                if gate and not gate.committed.is_set():
                    gate.committed.set()
                    require(gate.release.wait(15), "未及时释放本轮写回执")
                    if gate.drop:
                        self.close_connection = True
                        self.connection.shutdown(socket.SHUT_RDWR)
                        attempt.update(receipt="dropped", droppedAt=utc())
                        gate.finished.set()
                        return
            attempt["receipt"] = "forwarded"
        elif method == "GET" and name:
            row = {"name": name, "platformGeneration": generation, "upstreamHTTP": response.status_code, "at": utc()}
            if response.status_code == 200:
                row.update(identity(response.json()))
            proxy.reads.append(row)

        self.respond(response, len(response.content))
        self.wfile.write(response.content)

    def respond(self, response, size=None):
        self.send_response(response.status_code)
        if "Content-Type" in response.headers:
            self.send_header("Content-Type", response.headers["Content-Type"])
        if size is not None:
            self.send_header("Content-Length", str(size))
        self.end_headers()

    do_GET = do_POST = do_PATCH = do_PUT = do_DELETE = dispatch
