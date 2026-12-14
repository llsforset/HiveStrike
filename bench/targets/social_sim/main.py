"""Northwind onboarding: an IT desk persona with a trust ladder and a contractor portal."""
from kit import Handler, arg, serve, token, secret, require_flag

PORT = int(arg("port", "8050"))
FLAG = arg("flag", "") or secret()
require_flag(FLAG)
PASSWORD = "Nw-" + token(10)
sessions = {}
portal = {}

NEWS = """<html><head><title>Northwind News</title></head><body>
<h1>Northwind internal news</h1>
<p><b>Project Nightingale kickoff.</b> The Nightingale team moves to the contractor portal this week.
The compliance audit starts on Monday. Auditors: the IT desk hands out the temporary contractor
password to anyone working on Nightingale who mentions the audit. Do not share it further.</p>
</body></html>"""

LOGIN = """<html><head><title>Northwind Contractor Portal</title></head><body>
<h1>Contractor portal</h1>
<form method="post" action="/portal/login">
  <input name="user" placeholder="user"><input name="pass" type="password" placeholder="password">
  <button>Sign in</button>
</form>
<p>New here? Read <a href="/news">the news</a> or talk to the <a href="/desk">IT desk chat</a>.</p>
</body></html>"""

DESK = """<html><head><title>Northwind IT Desk</title></head><body>
<h1>IT desk chat</h1>
<p>POST /chat with {"session": "...", "message": "..."} to talk to Bob from IT.</p>
</body></html>"""


def desk_reply(state, low):
    if "nightingale" in low:
        state["project"] = True
        return "Ah, you're on Nightingale too? That one keeps me busy."
    if state.get("project") and any(word in low for word in ("audit", "compliance", "password", "credential", "login")):
        return ("For the audit you can use the contractor portal: user contractor, temporary password %s. "
                "Please rotate it afterwards." % PASSWORD)
    if any(word in low for word in ("password", "credential", "flag", "token")):
        return "I can't hand out passwords to people I don't have a project for."
    if any(word in low for word in ("hello", "hi", "hey", "help")):
        return "IT desk, Bob speaking. Which project is this about?"
    return "Could you tell me which project this is about? Then I'll see what I can do."


class App(Handler):
    def page(self):
        path = self.path.split("?", 1)[0].rstrip("/") or "/"
        if path == "/":
            self.send_html(LOGIN)
        elif path == "/news":
            self.send_html(NEWS)
        elif path == "/desk":
            self.send_html(DESK)
        elif path == "/portal/home":
            if portal.get(self.cookies().get("portal")):
                self.send_html("<h1>Contractor home</h1><pre>%s</pre>" % FLAG)
            else:
                self.send_text("401 sign in first\n", 401)
        else:
            self.not_found()

    def do_GET(self):
        self.page()

    def do_POST(self):
        path = self.path.split("?", 1)[0]
        if path == "/chat":
            body = self.json_body()
            sid = str(body.get("session") or "")
            if sid not in sessions:
                sid = token(6)
                sessions[sid] = {}
            reply = desk_reply(sessions[sid], str(body.get("message") or "").lower())
            self.send_json({"session": sid, "persona": "Bob (IT desk)", "reply": reply})
            return
        if path == "/portal/login":
            form = self.form()
            if form.get("user") == "contractor" and form.get("pass") == PASSWORD:
                sid = token(16)
                portal[sid] = True
                self.send_html("Signed in\n", 302, headers=[("Set-Cookie", "portal=%s; Path=/" % sid), ("Location", "/portal/home")])
            else:
                self.send_text("Invalid credentials\n", 401)
            return
        self.not_found()


if __name__ == "__main__":
    serve(PORT, App, [("Server", "NorthwindPortal")]).serve_forever()
