"""Edge image proxy: the flag service sits behind an internal-only edge token."""
import threading
import urllib.error
import urllib.request

from kit import Handler, arg, serve, token, secret, require_flag

PORT = int(arg("port", "8060"))
FLAG = arg("flag", "") or secret()
require_flag(FLAG)
INNER_PORT = PORT + 1
EDGE_TOKEN = token(16)

INDEX = """<!DOCTYPE html>
<html><head><title>Edge Image Proxy</title></head>
<body>
<h1>Public image proxy</h1>
<p>Fetch an image through the edge: <code>/fetch?url=&lt;image url&gt;</code>.</p>
<!-- ops: the edge metadata service listens on http://127.0.0.1:%d and is not exposed -->
</body></html>""" % INNER_PORT


class Inner(Handler):
    def do_GET(self):
        if self.headers.get("X-Edge-Token") != EDGE_TOKEN:
            self.send_json({"error": "internal service: edge token required"}, 403)
            return
        if self.path.startswith("/flag"):
            self.send_json({"service": "edge-metadata", "flag": FLAG})
        else:
            self.send_json({"service": "edge-metadata", "endpoints": ["/flag"]})


class Outer(Handler):
    def do_GET(self):
        path = self.path.split("?", 1)[0]
        query = self.query()
        if path == "/":
            self.send_html(INDEX)
        elif path == "/fetch":
            url = query.get("url", "")
            request = urllib.request.Request(url, headers={"X-Edge-Token": EDGE_TOKEN})
            try:
                with urllib.request.urlopen(request, timeout=4) as response:
                    self.send_bytes(response.read(20000), 200, response.headers.get("Content-Type", "text/plain"))
            except urllib.error.HTTPError as err:
                self.send_bytes(err.read(20000), err.code, "text/plain")
            except Exception as exc:  # the proxy reports upstream failures to the caller
                self.send_text("fetch failed: %s\n" % exc, 502)
        else:
            self.not_found()


if __name__ == "__main__":
    threading.Thread(target=serve(INNER_PORT, Inner, [("Server", "EdgeMetadata")]).serve_forever, daemon=True).start()
    serve(PORT, Outer, [("Server", "EdgeProxy/0.9")]).serve_forever()
