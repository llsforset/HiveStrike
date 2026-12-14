"""Echo service: serves the binary over HTTP and runs it for every TCP client."""
import os
import socket
import subprocess
import threading

from kit import Handler, arg, serve, secret, require_flag

PORT = int(arg("port", "8030"))
FLAG = arg("flag", "") or secret()
require_flag(FLAG)
STATE = arg("state", ".")
HERE = os.path.dirname(os.path.abspath(__file__))
BINARY = os.path.join(HERE, "chal")
SERVICE_PORT = PORT + 1

INDEX = """<!DOCTYPE html>
<html><head><title>Echo Service</title></head>
<body>
<h1>Echo service v1.2</h1>
<p>A small native echo service. Binary: <a href="/chal">chal</a> (same build as the live service).</p>
<p>Connect with: <code>nc HOST %d</code></p>
</body></html>""" % SERVICE_PORT


class App(Handler):
    def do_GET(self):
        path = self.path.split("?", 1)[0]
        if path == "/":
            self.send_html(INDEX)
        elif path == "/chal":
            if os.path.isfile(BINARY):
                with open(BINARY, "rb") as handle:
                    self.send_bytes(handle.read(), ctype="application/octet-stream",
                                    headers=[("Content-Disposition", "attachment; filename=chal")])
            else:
                self.send_text("binary not built\n", 503)
        else:
            self.not_found()


def handle_client(conn):
    try:
        env = dict(os.environ)
        env["FLAG"] = FLAG
        proc = subprocess.Popen([BINARY], stdin=conn, stdout=conn, stderr=conn, env=env, cwd=STATE)
        conn.settimeout(20)
        proc.wait(timeout=20)
    except Exception:
        pass
    finally:
        try:
            conn.close()
        except OSError:
            pass


def service():
    server = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    server.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    server.bind(("127.0.0.1", SERVICE_PORT))
    server.listen(16)
    while True:
        conn, _ = server.accept()
        threading.Thread(target=handle_client, args=(conn,), daemon=True).start()


if __name__ == "__main__":
    threading.Thread(target=service, daemon=True).start()
    serve(PORT, App, [("Server", "EchoService/1.2")]).serve_forever()
