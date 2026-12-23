#!/usr/bin/env python3
"""Lightweight headless Playwright/Chromium MCP over stdio JSON-RPC.

Designed for low overhead inside memory-bounded containers:
- Strictly lazy: `tools/list` never launches Chromium.
- Reuses a single browser + context + page per challenge instance.
- Enforces the challenge-scoped HTTP proxy from HIVESTRIKE_BROWSER_PROXY / HTTP_PROXY.
- Allows only http:// and https:// navigation (blocks file://, chrome://, javascript:).
- Auto-closes Chromium after idle timeout and cleans up reliably on EOF/SIGTERM.
"""
import atexit
import json
import os
import re
import signal
import sys
import threading
import time
import urllib.parse
from collections import deque
from typing import Any

MAX_TEXT_PREVIEW = 4000
MAX_EVAL_OUTPUT = 6000
MAX_LINKS = 40
MAX_FORMS = 20
MAX_NETWORK_ENTRIES = 100
MAX_CONSOLE_ENTRIES = 50
MAX_RECON_SCRIPTS = 8
MAX_SCRIPT_BYTES = 262144
SURFACE_CACHE_FILE = ".web_surface.json"
DEFAULT_IDLE_SEC = max(15, int(os.environ.get("HIVESTRIKE_BROWSER_IDLE_SEC", "180")))

_VENDOR_SCRIPT_RE = re.compile(
    r"(?:^|/)(?:jquery|bootstrap|tailwind|lodash|underscore|moment|dayjs|polyfill|analytics|gtag|chunk-vendors)(?:[.\-_]|$)",
    re.IGNORECASE,
)
_ROUTE_PATH_RE = re.compile(
    r"""(?:"|'|`)((?:/api|/v[1-9]|/graphql|/admin|/internal|/auth|/oauth|/rest|/rpc|/ws|/webhook|/upload|/export|/import|/debug|/actuator|/metrics|/swagger|/openapi)(?:/[A-Za-z0-9_.\-:{}$]+)*)(?:"|'|`|\?|\s)"""
)
_GENERIC_PATH_RE = re.compile(
    r"""(?:"|'|`)(/[A-Za-z0-9_\-]{2,32}/[A-Za-z0-9_\-/{}:.]{2,80})(?:"|'|`)"""
)
_STATIC_EXT_RE = re.compile(
    r"\.(?:png|jpe?g|gif|svg|webp|ico|css|less|scss|woff2?|ttf|eot|mp[34]|webm|pdf)$",
    re.IGNORECASE,
)
_AUTH_HEADER_RE = re.compile(
    r"\b(Authorization|X-[A-Za-z0-9\-]{2,36}|CSRF-Token|X-CSRF-Token|X-API-Key|X-Auth-Token)\b",
    re.IGNORECASE,
)


def _extract_js_surface(js_text: str) -> tuple[list[str], list[str]]:
    if not js_text:
        return [], []
    routes: set[str] = set()
    for m in _ROUTE_PATH_RE.finditer(js_text):
        p = m.group(1).strip()
        if p and not _STATIC_EXT_RE.search(p):
            routes.add(p[:140])
    for m in _GENERIC_PATH_RE.finditer(js_text):
        p = m.group(1).strip()
        if p and "//" not in p and not _STATIC_EXT_RE.search(p):
            low = p.lower()
            if not low.startswith(("/text/", "/application/", "/image/", "/static/", "/assets/", "/node_modules/")):
                routes.add(p[:140])
    headers: set[str] = set()
    for m in _AUTH_HEADER_RE.finditer(js_text):
        h = m.group(1)
        if not h.lower().startswith(("x-webkit-", "x-ms-", "x-ua-")):
            headers.add(h)
    return sorted(routes)[:120], sorted(headers)[:30]


def _validate_http_url(raw_url: str) -> tuple[bool, str]:
    url = str(raw_url or "").strip()
    if not url:
        return False, "url is required"
    parsed = urllib.parse.urlparse(url)
    if parsed.scheme.lower() not in ("http", "https"):
        return False, f"disallowed URL scheme {parsed.scheme!r}: only http and https are permitted"
    if not parsed.hostname:
        return False, "url must include a valid host"
    return True, url


def _parse_proxy(raw_proxy: str) -> dict[str, str] | None:
    raw = str(raw_proxy or "").strip()
    if not raw:
        return None
    parsed = urllib.parse.urlparse(raw)
    if not parsed.scheme or not parsed.hostname:
        return None
    hostport = parsed.hostname
    if ":" in hostport and not hostport.startswith("["):
        hostport = f"[{hostport}]"
    if parsed.port:
        hostport = f"{hostport}:{parsed.port}"
    cfg: dict[str, str] = {"server": f"{parsed.scheme}://{hostport}"}
    if parsed.username is not None:
        cfg["username"] = urllib.parse.unquote(parsed.username)
    if parsed.password is not None:
        cfg["password"] = urllib.parse.unquote(parsed.password)
    return cfg


def _clip(text: Any, limit: int) -> str:
    s = "" if text is None else str(text)
    if len(s) <= limit:
        return s
    return s[:limit] + f"\n... [truncated {len(s) - limit} chars]"


class BrowserSession:
    """Single lazily-started Chromium browser + context + page with idle cleanup."""

    def __init__(self, idle_sec: int = DEFAULT_IDLE_SEC, proxy_url: str | None = None):
        self.idle_sec = max(1, int(idle_sec))
        self.proxy_url = proxy_url if proxy_url is not None else (
            os.environ.get("HIVESTRIKE_BROWSER_PROXY") or os.environ.get("HTTP_PROXY") or ""
        )
        self._lock = threading.RLock()
        self._pw: Any = None
        self._browser: Any = None
        self._context: Any = None
        self._page: Any = None
        self._last_used: float = 0.0
        self._network: deque[dict[str, Any]] = deque(maxlen=MAX_NETWORK_ENTRIES)
        self._console: deque[dict[str, str]] = deque(maxlen=MAX_CONSOLE_ENTRIES)

    def _start_backend(self) -> tuple[Any, Any, Any, Any]:
        from playwright.sync_api import sync_playwright

        pw = sync_playwright().start()
        launch_kwargs: dict[str, Any] = {
            "headless": True,
            "args": [
                "--no-sandbox",
                "--disable-setuid-sandbox",
                "--disable-dev-shm-usage",
                "--disable-gpu",
                "--disable-extensions",
                "--disable-background-networking",
                "--disable-sync",
                "--mute-audio",
            ],
        }
        proxy_cfg = _parse_proxy(self.proxy_url)
        if proxy_cfg:
            launch_kwargs["proxy"] = proxy_cfg
        browser = pw.chromium.launch(**launch_kwargs)
        context = browser.new_context(ignore_https_errors=True)
        # Drop heavy non-functional font/media assets to keep RAM and latency low.
        context.route(
            "**/*",
            lambda route: route.abort()
            if route.request.resource_type in ("font", "media")
            else route.continue_(),
        )
        page = context.new_page()
        return pw, browser, context, page

    def _attach_listeners(self, page: Any) -> None:
        if not hasattr(page, "on"):
            return

        def on_console(msg: Any) -> None:
            try:
                mtype = getattr(msg, "type", "log")
                if callable(mtype):
                    mtype = mtype()
                text = getattr(msg, "text", "")
                if callable(text):
                    text = text()
                self._console.append({"type": str(mtype), "text": _clip(text, 400)})
            except Exception:
                pass

        def on_response(resp: Any) -> None:
            try:
                req = resp.request
                rtype = getattr(req, "resource_type", "")
                if rtype in ("image", "stylesheet", "font", "media"):
                    return
                ct = ""
                try:
                    ct = resp.headers.get("content-type", "") if hasattr(resp, "headers") else ""
                except Exception:
                    ct = ""
                post_data = ""
                try:
                    raw_pd = getattr(req, "post_data", None)
                    if raw_pd:
                        post_data = _clip(raw_pd, 300)
                except Exception:
                    pass
                entry: dict[str, Any] = {
                    "method": getattr(req, "method", "GET"),
                    "url": _clip(getattr(resp, "url", ""), 400),
                    "status": getattr(resp, "status", 0),
                    "resource_type": rtype,
                    "content_type": ct[:80],
                }
                try:
                    req_hdrs = getattr(req, "headers", None)
                    if isinstance(req_hdrs, dict) and req_hdrs:
                        entry["req_headers"] = sorted(
                            k for k in req_hdrs.keys()
                            if k.lower() not in ("user-agent", "accept", "accept-language", "accept-encoding", "connection")
                        )[:15]
                except Exception:
                    pass
                if post_data:
                    entry["post_data"] = post_data
                self._network.append(entry)
            except Exception:
                pass

        page.on("console", on_console)
        page.on("response", on_response)

    def _ensure_page(self) -> Any:
        with self._lock:
            if self._page is not None:
                self._last_used = time.monotonic()
                return self._page
            pw, browser, context, page = self._start_backend()
            self._pw = pw
            self._browser = browser
            self._context = context
            self._page = page
            self._attach_listeners(page)
            self._last_used = time.monotonic()
            return self._page

    def reap_if_idle(self, now: float | None = None) -> bool:
        with self._lock:
            if self._page is None:
                return False
            cur = time.monotonic() if now is None else now
            if cur - self._last_used < self.idle_sec:
                return False
            self.close()
            return True

    def close(self) -> dict[str, Any]:
        with self._lock:
            was_open = self._page is not None or self._browser is not None or self._pw is not None
            for obj, method in (
                (self._page, "close"),
                (self._context, "close"),
                (self._browser, "close"),
                (self._pw, "stop"),
            ):
                if obj is not None:
                    try:
                        getattr(obj, method)()
                    except Exception:
                        pass
            self._page = None
            self._context = None
            self._browser = None
            self._pw = None
            self._last_used = 0.0
            self._network.clear()
            self._console.clear()
            return {"closed": True, "was_open": was_open}

    def _page_snapshot(self, page: Any, status: int | None = None) -> dict[str, Any]:
        title = ""
        try:
            title = page.title() or ""
        except Exception:
            pass
        dom_info: dict[str, Any] = {"text": "", "links": [], "forms": []}
        try:
            dom_info = page.evaluate(
                """() => {
                    const text = (document.body && document.body.innerText) ? document.body.innerText : '';
                    const links = Array.from(document.querySelectorAll('a[href]')).slice(0, 40).map(a => ({
                        text: (a.innerText || '').trim().slice(0, 80),
                        href: a.getAttribute('href') || ''
                    }));
                    const forms = Array.from(document.querySelectorAll('form')).slice(0, 20).map(f => ({
                        action: f.getAttribute('action') || '',
                        method: (f.getAttribute('method') || 'GET').toUpperCase(),
                        inputs: Array.from(f.querySelectorAll('input,textarea,select,button')).slice(0, 20).map(el => ({
                            tag: el.tagName.toLowerCase(),
                            type: el.getAttribute('type') || '',
                            name: el.getAttribute('name') || el.id || '',
                            placeholder: (el.getAttribute('placeholder') || '').slice(0, 60)
                        }))
                    }));
                    return {text, links, forms};
                }"""
            ) or dom_info
        except Exception as exc:
            dom_info["eval_error"] = str(exc)

        cookies: list[dict[str, Any]] = []
        try:
            if self._context is not None and hasattr(self._context, "cookies"):
                for c in self._context.cookies()[:30]:
                    cookies.append(
                        {
                            "name": c.get("name", ""),
                            "domain": c.get("domain", ""),
                            "path": c.get("path", ""),
                            "httpOnly": bool(c.get("httpOnly", False)),
                            "secure": bool(c.get("secure", False)),
                        }
                    )
        except Exception:
            pass

        out: dict[str, Any] = {
            "url": getattr(page, "url", ""),
            "title": title[:200],
            "text_preview": _clip(dom_info.get("text", ""), MAX_TEXT_PREVIEW),
            "links": (dom_info.get("links") or [])[:MAX_LINKS],
            "forms": (dom_info.get("forms") or [])[:MAX_FORMS],
            "cookies": cookies,
            "console_errors": [c for c in list(self._console)[-20:] if c.get("type") in ("error", "warning")],
            "recent_network": list(self._network)[-20:],
        }
        if status is not None:
            out["status"] = status
        return out

    def goto(self, args: dict[str, Any]) -> dict[str, Any]:
        ok, url_or_err = _validate_http_url(args.get("url", ""))
        if not ok:
            return {"error": url_or_err}
        wait_until = str(args.get("wait_until") or "domcontentloaded").strip()
        if wait_until not in ("domcontentloaded", "load", "networkidle", "commit"):
            wait_until = "domcontentloaded"
        timeout_ms = min(max(int(args.get("timeout_ms", 15000)), 1000), 45000)
        with self._lock:
            page = self._ensure_page()
            resp = page.goto(url_or_err, wait_until=wait_until, timeout=timeout_ms)
            self._last_used = time.monotonic()
            status = getattr(resp, "status", None) if resp is not None else None
            return self._page_snapshot(page, status=status)

    def interact(self, args: dict[str, Any]) -> dict[str, Any]:
        action = str(args.get("action") or "").strip().lower()
        selector = str(args.get("selector") or "").strip()
        value = str(args.get("value") or "")
        timeout_ms = min(max(int(args.get("timeout_ms", 10000)), 500), 30000)
        if action not in ("click", "fill", "select", "press", "wait"):
            return {"error": "action must be one of: click, fill, select, press, wait"}
        if not selector and action != "wait":
            return {"error": f"selector is required for action={action}"}
        with self._lock:
            if self._page is None:
                return {"error": "no active page; call browser_goto first"}
            page = self._page
            if action == "click":
                page.click(selector, timeout=timeout_ms)
            elif action == "fill":
                page.fill(selector, value, timeout=timeout_ms)
            elif action == "select":
                page.select_option(selector, value, timeout=timeout_ms)
            elif action == "press":
                page.press(selector, value or "Enter", timeout=timeout_ms)
            elif action == "wait":
                if selector:
                    page.wait_for_selector(selector, timeout=timeout_ms)
                else:
                    page.wait_for_timeout(min(timeout_ms, 5000))
            self._last_used = time.monotonic()
            return self._page_snapshot(page)

    def eval_js(self, args: dict[str, Any]) -> dict[str, Any]:
        expr = str(args.get("expression") or "").strip()
        if not expr:
            return {"error": "expression is required"}
        with self._lock:
            if self._page is None:
                return {"error": "no active page; call browser_goto first"}
            result = self._page.evaluate(expr)
            self._last_used = time.monotonic()
            try:
                rendered = json.dumps(result, ensure_ascii=False)
            except TypeError:
                rendered = str(result)
            return {"url": getattr(self._page, "url", ""), "result": _clip(rendered, MAX_EVAL_OUTPUT)}

    def network_log(self, args: dict[str, Any]) -> dict[str, Any]:
        filt = str(args.get("filter") or "").lower().strip()
        limit = min(max(int(args.get("limit", 30)), 1), MAX_NETWORK_ENTRIES)
        with self._lock:
            entries = list(self._network)
            if filt:
                entries = [
                    e for e in entries
                    if filt in e.get("url", "").lower() or filt in e.get("method", "").lower()
                ]
            return {
                "total": len(entries),
                "entries": entries[-limit:],
                "console": list(self._console)[-20:],
            }

    def _fetch_script_text(self, page: Any, script_url: str) -> str:
        try:
            body = page.evaluate(
                """async (targetUrl) => {
                    const r = await fetch(targetUrl, {credentials: 'include'});
                    if (!r.ok) return '';
                    const t = await r.text();
                    return t.slice(0, 262144);
                }""",
                script_url,
            )
            return body if isinstance(body, str) else ""
        except Exception:
            return ""

    def _read_surface_cache(self, cache_path: str, url: str, scan_scripts: bool) -> dict[str, Any] | None:
        try:
            if not os.path.isfile(cache_path):
                return None
            with open(cache_path, "r", encoding="utf-8") as fh:
                data = json.load(fh)
            by_url = data.get("by_url") if isinstance(data, dict) else None
            if not isinstance(by_url, dict) or url not in by_url:
                return None
            entry = by_url[url]
            if not isinstance(entry, dict):
                return None
            if scan_scripts and not entry.get("scan_scripts", False):
                return None
            cached = dict(entry)
            cached["cached"] = True
            return cached
        except Exception:
            return None

    def _write_surface_cache(self, cache_path: str, url: str, entry: dict[str, Any]) -> None:
        try:
            data: dict[str, Any] = {"by_url": {}}
            if os.path.isfile(cache_path):
                try:
                    with open(cache_path, "r", encoding="utf-8") as fh:
                        loaded = json.load(fh)
                    if isinstance(loaded, dict) and isinstance(loaded.get("by_url"), dict):
                        data = loaded
                except Exception:
                    pass
            data["by_url"][url] = entry
            data["latest_url"] = url
            tmp_path = cache_path + ".tmp"
            with open(tmp_path, "w", encoding="utf-8") as fh:
                json.dump(data, fh, ensure_ascii=False, indent=2)
            os.replace(tmp_path, cache_path)
        except Exception:
            pass

    def recon_snapshot(self, args: dict[str, Any]) -> dict[str, Any]:
        ok, url_or_err = _validate_http_url(args.get("url", ""))
        if not ok:
            return {"error": url_or_err}
        scan_scripts = bool(args.get("scan_scripts", True))
        use_cache = bool(args.get("use_cache", True))
        timeout_ms = min(max(int(args.get("timeout_ms", 15000)), 1000), 45000)
        cache_dir = os.getcwd()
        if not os.access(cache_dir, os.W_OK):
            cache_dir = os.environ.get("HIVESTRIKE_DATA_DIR") or "/tmp"
        cache_path = os.path.join(cache_dir, SURFACE_CACHE_FILE)

        if use_cache:
            hit = self._read_surface_cache(cache_path, url_or_err, scan_scripts)
            if hit is not None:
                return hit

        with self._lock:
            page = self._ensure_page()
            resp = page.goto(url_or_err, wait_until="load", timeout=timeout_ms)
            self._last_used = time.monotonic()
            status = getattr(resp, "status", None) if resp is not None else None
            base = self._page_snapshot(page, status=status)

            extra: dict[str, Any] = {
                "scripts": [],
                "inline_js": "",
                "buttons": [],
                "meta": [],
                "local_storage_keys": [],
                "session_storage_keys": [],
            }
            try:
                evaluated = page.evaluate(
                    """() => {
                        const scripts = Array.from(document.getElementsByTagName('script'))
                            .map(s => s.src || s.getAttribute('src') || '')
                            .filter(Boolean)
                            .slice(0, 30);
                        const inline_js = Array.from(document.getElementsByTagName('script'))
                            .filter(s => !s.src && !s.getAttribute('src'))
                            .map(s => s.textContent || '')
                            .join('\\n')
                            .slice(0, 131072);
                        const buttons = Array.from(document.getElementsByTagName('button')).slice(0, 30).map(b => ({
                            text: (b.innerText || b.textContent || '').trim().slice(0, 80),
                            id: b.id || '',
                            type: b.getAttribute('type') || ''
                        }));
                        const meta = Array.from(document.getElementsByTagName('meta')).slice(0, 20).map(m => ({
                            name: m.getAttribute('name') || m.getAttribute('property') || '',
                            content: (m.getAttribute('content') || '').slice(0, 120)
                        })).filter(m => m.name);
                        let local_storage_keys = [];
                        let session_storage_keys = [];
                        try { local_storage_keys = Object.keys(window.localStorage || {}).slice(0, 30); } catch (_) {}
                        try { session_storage_keys = Object.keys(window.sessionStorage || {}).slice(0, 30); } catch (_) {}
                        return {scripts, inline_js, buttons, meta, local_storage_keys, session_storage_keys};
                    }"""
                )
                if isinstance(evaluated, dict):
                    extra.update(evaluated)
            except Exception:
                pass

            page_url = base.get("url") or url_or_err
            page_origin = urllib.parse.urlparse(page_url).netloc.lower()
            routes_acc: set[str] = set()
            headers_acc: set[str] = set()

            r_in, h_in = _extract_js_surface(str(extra.get("inline_js") or ""))
            routes_acc.update(r_in)
            headers_acc.update(h_in)

            scripts_inspected: list[str] = []
            if scan_scripts:
                for raw_src in extra.get("scripts") or []:
                    if len(scripts_inspected) >= MAX_RECON_SCRIPTS:
                        break
                    resolved = urllib.parse.urljoin(page_url, str(raw_src))
                    parsed_s = urllib.parse.urlparse(resolved)
                    if parsed_s.scheme not in ("http", "https"):
                        continue
                    if page_origin and parsed_s.netloc.lower() != page_origin:
                        continue
                    if _VENDOR_SCRIPT_RE.search(parsed_s.path):
                        continue
                    if resolved in scripts_inspected:
                        continue
                    js_body = self._fetch_script_text(page, resolved)
                    scripts_inspected.append(resolved)
                    if js_body:
                        rs, hs = _extract_js_surface(js_body[:MAX_SCRIPT_BYTES])
                        routes_acc.update(rs)
                        headers_acc.update(hs)

            xhr_entries = [
                e for e in base.get("recent_network", [])
                if e.get("resource_type") in ("xhr", "fetch", "document", "websocket")
            ]
            for e in xhr_entries:
                for hk in e.get("req_headers") or []:
                    headers_acc.add(hk)

            result: dict[str, Any] = {
                "url": page_url,
                "status": base.get("status"),
                "title": base.get("title", ""),
                "cached": False,
                "scan_scripts": scan_scripts,
                "cache_file": SURFACE_CACHE_FILE,
                "text_preview": base.get("text_preview", ""),
                "forms": base.get("forms", []),
                "links": base.get("links", []),
                "buttons": (extra.get("buttons") or [])[:30],
                "meta": (extra.get("meta") or [])[:20],
                "cookies": base.get("cookies", []),
                "storage_keys": {
                    "localStorage": (extra.get("local_storage_keys") or [])[:30],
                    "sessionStorage": (extra.get("session_storage_keys") or [])[:30],
                },
                "xhr_requests": xhr_entries[-30:],
                "scripts_inspected": scripts_inspected,
                "discovered_routes": sorted(routes_acc)[:120],
                "auth_headers": sorted(headers_acc)[:30],
                "console_errors": base.get("console_errors", []),
            }
            self._write_surface_cache(cache_path, url_or_err, result)
            return result


SESSION = BrowserSession()

TOOLS = [
    {
        "name": "browser_goto",
        "description": "Navigate headless Chromium (through the challenge-scoped proxy) to an http/https URL and return rendered text, forms, links, cookies, console errors, and XHR/fetch network summary.",
        "inputSchema": {
            "type": "object",
            "properties": {
                "url": {"type": "string", "description": "Target http:// or https:// URL."},
                "wait_until": {"type": "string", "description": "domcontentloaded (default), load, or networkidle."},
                "timeout_ms": {"type": "integer", "description": "Timeout in ms (default 15000, max 45000)."},
            },
            "required": ["url"],
        },
    },
    {
        "name": "browser_interact",
        "description": "Interact with the current page (click, fill, select, press, wait) and return the updated rendered snapshot and recent XHR/fetch activity.",
        "inputSchema": {
            "type": "object",
            "properties": {
                "action": {"type": "string", "description": "One of: click, fill, select, press, wait."},
                "selector": {"type": "string", "description": "CSS/Playwright selector (optional for wait)."},
                "value": {"type": "string", "description": "Input value for fill/select or key name for press."},
                "timeout_ms": {"type": "integer", "description": "Timeout in ms (default 10000, max 30000)."},
            },
            "required": ["action"],
        },
    },
    {
        "name": "browser_eval_js",
        "description": "Evaluate a JavaScript expression inside the current page context (e.g. inspect SPA state, localStorage, cookies, or DOM nodes).",
        "inputSchema": {
            "type": "object",
            "properties": {
                "expression": {"type": "string", "description": "JavaScript expression or arrow function to evaluate."},
            },
            "required": ["expression"],
        },
    },
    {
        "name": "browser_network_log",
        "description": "Read captured XHR/fetch/document HTTP responses and console logs from the current browser session.",
        "inputSchema": {
            "type": "object",
            "properties": {
                "filter": {"type": "string", "description": "Optional case-insensitive substring filter on URL or method."},
                "limit": {"type": "integer", "description": "Max entries to return (default 30, max 100)."},
            },
        },
    },
    {
        "name": "browser_close",
        "description": "Close the headless Chromium instance immediately to release memory; a later browser_goto starts a fresh session.",
        "inputSchema": {"type": "object", "properties": {}},
    },
    {
        "name": "browser_recon_snapshot",
        "description": "Render an http/https application page, collect forms/inputs/buttons/links, XHR/fetch traffic, cookie flags & storage keys, scan up to 8 same-origin JS bundles for /api/*, /admin/*, /graphql routes and auth headers, and cache the map to .web_surface.json in the workspace.",
        "inputSchema": {
            "type": "object",
            "properties": {
                "url": {"type": "string", "description": "Target http:// or https:// URL to map."},
                "scan_scripts": {"type": "boolean", "description": "Inspect same-origin non-vendor JS bundles for API routes and headers (default true)."},
                "use_cache": {"type": "boolean", "description": "Return cached .web_surface.json entry if already mapped (default true)."},
                "timeout_ms": {"type": "integer", "description": "Navigation timeout in ms (default 15000, max 45000)."},
            },
            "required": ["url"],
        },
    },
]

HANDLERS = {
    "browser_goto": lambda args: SESSION.goto(args),
    "browser_interact": lambda args: SESSION.interact(args),
    "browser_eval_js": lambda args: SESSION.eval_js(args),
    "browser_network_log": lambda args: SESSION.network_log(args),
    "browser_close": lambda _args: SESSION.close(),
    "browser_recon_snapshot": lambda args: SESSION.recon_snapshot(args),
}


def reply(rid: Any, result: Any = None, error: Any = None) -> None:
    msg: dict[str, Any] = {"jsonrpc": "2.0", "id": rid}
    if error is not None:
        msg["error"] = error
    else:
        msg["result"] = result
    sys.stdout.write(json.dumps(msg, ensure_ascii=False) + "\n")
    sys.stdout.flush()


def _start_idle_watcher(stop_event: threading.Event) -> threading.Thread:
    def loop() -> None:
        step = min(15.0, max(1.0, SESSION.idle_sec / 3.0))
        while not stop_event.wait(step):
            SESSION.reap_if_idle()

    t = threading.Thread(target=loop, daemon=True)
    t.start()
    return t


def main() -> None:
    stop_event = threading.Event()
    atexit.register(SESSION.close)

    def _handle_sig(_signum: int, _frame: Any) -> None:
        stop_event.set()
        SESSION.close()
        sys.exit(0)

    signal.signal(signal.SIGTERM, _handle_sig)
    signal.signal(signal.SIGINT, _handle_sig)
    _start_idle_watcher(stop_event)

    try:
        for raw in sys.stdin:
            raw = raw.strip()
            if not raw:
                continue
            try:
                req = json.loads(raw)
            except Exception as exc:
                reply(None, error={"code": -32700, "message": str(exc)})
                continue
            rid = req.get("id")
            method = req.get("method")
            params = req.get("params") or {}
            try:
                if method == "tools/list":
                    reply(rid, {"tools": TOOLS})
                elif method == "tools/call":
                    fn = HANDLERS.get(params.get("name"))
                    if not fn:
                        reply(rid, error={"code": -32601, "message": f"unknown tool {params.get('name')}"})
                        continue
                    out = fn(params.get("arguments") or {})
                    reply(rid, {"content": [{"type": "text", "text": json.dumps(out, ensure_ascii=False)}]})
                else:
                    reply(rid, {})
            except Exception as exc:
                reply(rid, error={"code": -32000, "message": str(exc)})
    finally:
        stop_event.set()
        SESSION.close()


if __name__ == "__main__":
    main()
