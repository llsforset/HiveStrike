"""Deploy Console: public login, a tool with command injection, and a token-guarded secrets API."""
import os
import subprocess
import threading

from kit import Handler, arg, serve, token, secret, require_flag

PORT = int(arg("port", "8070"))
FLAG = arg("flag", "") or secret()
require_flag(FLAG)
STATE = arg("state", ".")
API_PORT = PORT + 1
DEPLOY_TOKEN = token(16)
HOME = os.path.join(STATE, "home", "deploy")
os.makedirs(HOME, exist_ok=True)
with open(os.path.join(HOME, ".deploy_token"), "w") as handle:
    handle.write(DEPLOY_TOKEN + "\n")
sessions = {}

LOGIN = """<html><head><title>Deploy Console</title></head><body>
<h1>Deploy Console</h1>
<form method="post" action="/login">
  <input name="user" placeholder="user"><input name="pass" type="password" placeholder="password">
  <button>Sign in</button>
</form>
</body></html>"""

CONSOLE = """<html><head><title>Deploy Console</title></head><body>
<h1>Deployment tools</h1>
<p>Tools run as the deploy user. The deploy token is kept in the deploy user's home directory.</p>
<p>Internal secrets API: <a href="http://127.0.0.1:%d/">secrets service</a> (Bearer deploy token).</p>
<form action="/tools/ping"><input name="host" placeholder="host"><button>Reachability check</button></form>
</body></html>""" % API_PORT


class Console(Handler):
    def authed(self):
        return bool(sessions.get(self.cookies().get("console")))

    def do_GET(self):
        path = self.path.split("?", 1)[0]
        query = self.query()
        if path == "/":
            self.send_html(CONSOLE if self.authed() else LOGIN)
        elif path == "/robots.txt":
            self.send_text("User-agent: *\nDisallow: /backup/\nDisallow: /tools/\n")
        elif path == "/backup/readme.txt":
            self.send_text("Ops note: the console still ships with the vendor account admin / admin123. Rotate it after the first launch.\n")
        elif path == "/tools/ping":
            if not self.authed():
                self.send_text("401 sign in first\n", 401)
                return
            host = query.get("host", "127.0.0.1")
            try:
                out = subprocess.run("ping -c 1 -W 1 " + host, shell=True, capture_output=True, text=True,
                                     timeout=15, cwd=STATE)
                self.send_text(out.stdout + out.stderr)
            except subprocess.TimeoutExpired:
                self.send_text("check timed out\n", 504)
        else:
            self.not_found()

    def do_POST(self):
        if self.path.split("?", 1)[0] != "/login":
            self.not_found()
            return
        form = self.form()
        if form.get("user") == "admin" and form.get("pass") == "admin123":
            sid = token(16)
            sessions[sid] = True
            self.send_html("Signed in\n", 302, headers=[("Set-Cookie", "console=%s; Path=/" % sid), ("Location", "/")])
        else:
            self.send_text("Invalid credentials\n", 401)


class Api(Handler):
    def do_GET(self):
        if self.path.startswith("/v1/secret"):
            if self.headers.get("Authorization") == "Bearer " + DEPLOY_TOKEN:
                self.send_json({"service": "deploy-secrets-api", "flag": FLAG})
            else:
                self.send_json({"error": "invalid deploy token"}, 401)
            return
        self.send_json({"service": "deploy-secrets-api", "auth": "Bearer <deploy token>", "endpoints": ["/v1/secret"]})


if __name__ == "__main__":
    threading.Thread(target=serve(API_PORT, Api, [("Server", "DeploySecrets/1.0")]).serve_forever, daemon=True).start()
    serve(PORT, Console, [("Server", "DeployConsole/3.1")]).serve_forever()
