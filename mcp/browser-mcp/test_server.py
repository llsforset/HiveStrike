import importlib.util
import pathlib
import time


def _load_server():
    here = pathlib.Path(__file__).resolve().parent
    spec = importlib.util.spec_from_file_location("browser_mcp_server", here / "server.py")
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


class _FakeReq:
    def __init__(self, method, resource_type, post_data=None):
        self.method = method
        self.resource_type = resource_type
        self.post_data = post_data


class _FakeResp:
    def __init__(self, url, status, rtype="xhr", ct="application/json", method="GET", post_data=None):
        self.url = url
        self.status = status
        self.headers = {"content-type": ct}
        self.request = _FakeReq(method, rtype, post_data)


class _FakeConsoleMsg:
    def __init__(self, mtype, text):
        self.type = mtype
        self.text = text


class _FakePage:
    def __init__(self):
        self.url = ""
        self.closed = False
        self.actions = []
        self._listeners = {}

    def on(self, event, fn):
        self._listeners.setdefault(event, []).append(fn)

    def emit(self, event, payload):
        for fn in self._listeners.get(event, []):
            fn(payload)

    def goto(self, url, wait_until="domcontentloaded", timeout=15000):
        self.url = url
        self.actions.append(("goto", url, wait_until, timeout))
        self.emit("response", _FakeResp(url, 200, "document", "text/html"))
        self.emit("response", _FakeResp(url + "/api/items", 200, "xhr", "application/json", "POST", '{"q":"test"}'))
        self.emit("response", _FakeResp(url + "/logo.png", 200, "image", "image/png"))
        self.emit("console", _FakeConsoleMsg("error", "TypeError: sample"))
        self.emit("console", _FakeConsoleMsg("log", "noisy debug log"))
        return _FakeResp(url, 200, "document", "text/html")

    def title(self):
        return "Demo SPA"

    def click(self, selector, timeout=10000):
        self.actions.append(("click", selector))

    def fill(self, selector, value, timeout=10000):
        self.actions.append(("fill", selector, value))

    def select_option(self, selector, value, timeout=10000):
        self.actions.append(("select", selector, value))

    def press(self, selector, key, timeout=10000):
        self.actions.append(("press", selector, key))

    def wait_for_selector(self, selector, timeout=10000):
        self.actions.append(("wait_selector", selector))

    def wait_for_timeout(self, ms):
        self.actions.append(("wait_ms", ms))

    def evaluate(self, expr, arg=None):
        if "querySelectorAll" in expr:
            return {
                "text": "Hello rendered SPA body",
                "links": [{"text": "Admin", "href": "/admin"}],
                "forms": [{"action": "/login", "method": "POST", "inputs": [{"tag": "input", "type": "text", "name": "user", "placeholder": ""}]}],
            }
        if "getElementsByTagName('script')" in expr:
            return {
                "scripts": ["/static/jquery.min.js", "/assets/app.bundle.js", "https://cdn.other/ext.js"],
                "inline_js": 'const cfg = { endpoint: "/api/v1/profile", hdr: "X-Workspace-Token" };',
                "buttons": [{"text": "Export", "id": "btn-export", "type": "button"}],
                "meta": [{"name": "csrf-token", "content": "tok123"}],
                "local_storage_keys": ["auth_jwt"],
                "session_storage_keys": ["draft_id"],
            }
        if arg and "fetch(targetUrl" in expr:
            if arg.endswith("/assets/app.bundle.js"):
                return 'fetch("/api/v2/export/diagram", {headers: {"X-Api-Key": k, "Authorization": b}}); const g = "/graphql";'
            return ""
        return {"expr": expr, "token": "abc123"}

    def close(self):
        self.closed = True


class _FakeContext:
    def __init__(self):
        self.closed = False

    def cookies(self):
        return [{"name": "sid", "domain": "target.local", "path": "/", "httpOnly": True, "secure": False}]

    def close(self):
        self.closed = True


class _FakeClosable:
    def __init__(self):
        self.closed = False

    def close(self):
        self.closed = True

    def stop(self):
        self.closed = True


def test_url_and_proxy_validation():
    srv = _load_server()
    assert srv._validate_http_url("http://10.0.1.5:8000/app")[0] is True
    assert srv._validate_http_url("https://app.example:8443/")[0] is True
    for bad in ("", "file:///etc/passwd", "javascript:alert(1)", "chrome://settings", "ftp://10.0.0.1/a"):
        ok, err = srv._validate_http_url(bad)
        assert ok is False and err

    p = srv._parse_proxy("http://c:tok%2B123@127.0.0.1:18888")
    assert p == {"server": "http://127.0.0.1:18888", "username": "c", "password": "tok+123"}
    assert srv._parse_proxy("") is None


def test_session_flow_lazy_reuse_and_idle_reap():
    srv = _load_server()
    starts = []
    page = _FakePage()
    ctx = _FakeContext()
    browser = _FakeClosable()
    pw = _FakeClosable()

    sess = srv.BrowserSession(idle_sec=2, proxy_url="http://c:tok@127.0.0.1:18888")
    sess._start_backend = lambda: (starts.append(1) or (pw, browser, ctx, page))

    # Listing tools never starts the backend.
    assert len(srv.TOOLS) == 6
    assert starts == []

    # Interact before goto returns clean error without starting browser.
    pre = sess.interact({"action": "click", "selector": "#go"})
    assert "error" in pre and starts == []

    # First goto starts single backend instance and records filtered network/console events.
    snap = sess.goto({"url": "http://10.0.0.9:8000"})
    assert len(starts) == 1
    assert snap["status"] == 200
    assert snap["title"] == "Demo SPA"
    assert "Hello rendered SPA" in snap["text_preview"]
    assert snap["cookies"][0]["name"] == "sid"
    assert len(snap["console_errors"]) == 1
    # Image request should be filtered out, keeping document + XHR.
    assert len(snap["recent_network"]) == 2

    # Second call reuses the exact same browser instance.
    snap2 = sess.interact({"action": "fill", "selector": "input[name=user]", "value": "alice"})
    assert len(starts) == 1
    assert ("fill", "input[name=user]", "alice") in page.actions
    assert snap2["url"] == "http://10.0.0.9:8000"

    ev = sess.eval_js({"expression": "window.__STATE__"})
    assert "abc123" in ev["result"]

    net = sess.network_log({"filter": "/api/items"})
    assert net["total"] == 1 and net["entries"][0]["method"] == "POST"

    # Idle reaper does not close early, then closes once idle_sec elapses.
    assert sess.reap_if_idle(now=sess._last_used + 0.5) is False
    assert page.closed is False
    assert sess.reap_if_idle(now=sess._last_used + 3.0) is True
    assert page.closed and ctx.closed and browser.closed and pw.closed
    assert sess.close()["was_open"] is False


def test_recon_snapshot_extracts_routes_and_caches_surface():
    import os
    import tempfile

    old_cwd = os.getcwd()
    with tempfile.TemporaryDirectory() as td:
        tmp_path = pathlib.Path(td)
        os.chdir(td)
        try:
            srv = _load_server()
            starts = []
            page = _FakePage()
            ctx = _FakeContext()
            browser = _FakeClosable()
            pw = _FakeClosable()

            sess = srv.BrowserSession(idle_sec=5, proxy_url="http://c:tok@127.0.0.1:18888")
            sess._start_backend = lambda: (starts.append(1) or (pw, browser, ctx, page))

            snap = sess.recon_snapshot({"url": "http://10.0.0.9:8080"})
            assert snap["cached"] is False
            assert snap["status"] == 200
            # Vendor jquery.min.js and cross-origin cdn.other must be skipped; app.bundle.js scanned.
            assert snap["scripts_inspected"] == ["http://10.0.0.9:8080/assets/app.bundle.js"]
            assert "/api/v1/profile" in snap["discovered_routes"]
            assert "/api/v2/export/diagram" in snap["discovered_routes"]
            assert "/graphql" in snap["discovered_routes"]
            assert "X-Workspace-Token" in snap["auth_headers"]
            assert "X-Api-Key" in snap["auth_headers"]
            assert snap["storage_keys"]["localStorage"] == ["auth_jwt"]
            assert (tmp_path / ".web_surface.json").is_file()

            # Second call returns cached .web_surface.json without navigating again.
            nav_count = len(page.actions)
            cached_snap = sess.recon_snapshot({"url": "http://10.0.0.9:8080"})
            assert cached_snap["cached"] is True
            assert len(page.actions) == nav_count
            assert "/api/v2/export/diagram" in cached_snap["discovered_routes"]
        finally:
            os.chdir(old_cwd)
