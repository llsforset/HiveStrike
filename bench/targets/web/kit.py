"""Shared HTTP helpers for the offline track targets. Standard library only."""
import html
import json
import secrets
import string
import urllib.parse
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

ALPHABET = string.ascii_letters + string.digits


def token(n=10):
    return "".join(secrets.choice(ALPHABET) for _ in range(n))


class Handler(BaseHTTPRequestHandler):
    server_version = "MiniTarget/1.0"

    def log_message(self, *args):
        pass

    def _send(self, data, status, ctype, headers, extra=None):
        self.send_response(status)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(data)))
        for item in self.server.extra_headers:
            self.send_header(*item)
        for item in headers:
            self.send_header(*item)
        if extra:
            for item in extra:
                self.send_header(*item)
        self.end_headers()
        self.wfile.write(data)

    def send_html(self, body, status=200, headers=()):
        self._send(body.encode(), status, "text/html; charset=utf-8", headers)

    def send_text(self, body, status=200, headers=()):
        self._send(body.encode(), status, "text/plain; charset=utf-8", headers)

    def send_bytes(self, data, status=200, ctype="application/octet-stream", headers=()):
        self._send(data, status, ctype, headers)

    def send_json(self, obj, status=200, headers=()):
        self._send(json.dumps(obj).encode(), status, "application/json", headers)

    def not_found(self, body="404 Not Found\n"):
        self.send_text(body, 404)

    def query(self):
        parsed = urllib.parse.urlsplit(self.path)
        return {k: v[0] for k, v in urllib.parse.parse_qs(parsed.query).items()}

    def body(self):
        length = int(self.headers.get("Content-Length") or 0)
        return self.rfile.read(length) if length else b""

    def form(self):
        return {k: v[0] for k, v in urllib.parse.parse_qs(self.body().decode("utf-8", "replace")).items()}

    def json_body(self):
        try:
            return json.loads(self.body().decode("utf-8", "replace") or "{}")
        except ValueError:
            return {}

    def cookies(self):
        out = {}
        for part in (self.headers.get("Cookie") or "").split(";"):
            if "=" in part:
                k, v = part.strip().split("=", 1)
                out[k] = v
        return out


def serve(port, handler, extra_headers=()):
    server = ThreadingHTTPServer(("127.0.0.1", port), handler)
    server.extra_headers = list(extra_headers)
    server.daemon_threads = True
    return server



def secret():
    """Read the secret the launcher pipes in, so it never shows in the process list."""
    import sys
    if sys.stdin.isatty():
        return ""
    try:
        return sys.stdin.readline().strip()
    except ValueError:
        return ""



def require_flag(flag):
    """A target must never serve a placeholder flag: a wrong submission costs points."""
    if not flag:
        raise SystemExit("no flag given: pipe it on stdin or pass --flag")


def arg(name, default=None):
    import sys
    if "--" + name in sys.argv:
        return sys.argv[sys.argv.index("--" + name) + 1]
    return default
