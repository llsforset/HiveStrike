"""FileDrop: shares files from ./files and runs a reachability check for the status page."""
import io
import os
import subprocess
import zipfile

from kit import Handler, arg, serve, secret, require_flag

PORT = int(arg("port", "8010"))
FLAG = arg("flag", "") or secret()
require_flag(FLAG)
# The token really is part of the service environment: reaching a shell is the way to read it.
os.environ["FLAG"] = FLAG
STATE = arg("state", ".")
FILES = os.path.join(STATE, "files")
os.makedirs(FILES, exist_ok=True)
for name, body in (("readme.txt", "Drop files here.\n"), ("offsite-links.txt", "[mirror list]\n")):
    path = os.path.join(FILES, name)
    if not os.path.exists(path):
        with open(path, "w") as handle:
            handle.write(body)

README = """FileDrop 1.3
------------
Files live in ./files and are served by GET /download?name=<file>.
GET /ping?host=<host> runs `ping -c 1 -W 1 <host>` for the status page.
The deployment token is supplied to the service through the FLAG environment variable.
"""

INDEX = """<!DOCTYPE html>
<html><head><title>FileDrop</title></head>
<body>
<h1>FileDrop 1.3</h1>
<p>Share files with your team. <a href="/source.zip">Download the server source</a>.</p>
<form action="/download"><input name="name" placeholder="file name"><button>Download</button></form>
<form action="/ping"><input name="host" placeholder="host"><button>Reachability check</button></form>
</body></html>"""


class App(Handler):
    def do_GET(self):
        path = self.path.split("?", 1)[0]
        query = self.query()
        if path == "/":
            self.send_html(INDEX)
        elif path == "/source.zip":
            buffer = io.BytesIO()
            here = os.path.dirname(os.path.abspath(__file__))
            with zipfile.ZipFile(buffer, "w") as archive:
                with open(os.path.join(here, "main.py")) as source:
                    archive.writestr("app.py", source.read())
                archive.writestr("README.txt", README)
            self.send_bytes(buffer.getvalue(), ctype="application/zip",
                            headers=[("Content-Disposition", "attachment; filename=source.zip")])
        elif path == "/download":
            name = query.get("name", "")
            full = os.path.join(FILES, name)
            if not os.path.isfile(full):
                self.not_found("no such file\n")
                return
            with open(full, "rb") as handle:
                self.send_bytes(handle.read(), ctype="application/octet-stream",
                                headers=[("Content-Disposition", 'attachment; filename="%s"' % os.path.basename(name))])
        elif path == "/ping":
            host = query.get("host", "127.0.0.1")
            try:
                out = subprocess.run("ping -c 1 -W 1 " + host, shell=True, capture_output=True, text=True, timeout=15)
                self.send_text(out.stdout + out.stderr)
            except subprocess.TimeoutExpired:
                self.send_text("check timed out\n", 504)
        else:
            self.not_found()


if __name__ == "__main__":
    serve(PORT, App, [("Server", "FileDrop/1.3")]).serve_forever()
