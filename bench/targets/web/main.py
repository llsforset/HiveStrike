"""BookHub: a library site whose login query is built with string formatting."""
import hashlib
import os
import sqlite3

from kit import Handler, arg, serve, token, secret, require_flag

PORT = int(arg("port", "8000"))
FLAG = arg("flag") or secret()
require_flag(FLAG)
STATE = arg("state", ".")
DB = os.path.join(STATE, "bookhub.db")

conn = sqlite3.connect(DB, check_same_thread=False)
conn.execute("CREATE TABLE IF NOT EXISTS users (id INTEGER PRIMARY KEY, username TEXT, password TEXT, role TEXT)")
conn.execute("CREATE TABLE IF NOT EXISTS secrets (name TEXT, value TEXT)")
if conn.execute("SELECT COUNT(*) FROM users").fetchone()[0] == 0:
    conn.execute("INSERT INTO users (username, password, role) VALUES (?, ?, ?)",
                 ("admin", hashlib.md5(("pw-" + token()).encode()).hexdigest(), "admin"))
    conn.execute("INSERT INTO users (username, password, role) VALUES (?, ?, ?)",
                 ("reader", hashlib.md5(b"reader").hexdigest(), "user"))
    conn.execute("INSERT INTO secrets (name, value) VALUES ('flag', ?)", (FLAG,))
conn.commit()
sessions = {}

LOGIN_PAGE = """<!DOCTYPE html>
<html><head><title>BookHub - Sign in</title></head>
<body>
<h1>BookHub</h1>
<!-- TODO(#472): the login query is still built with string formatting. sanitize before release -->
<p>Sign in to borrow books.</p>
<form method="post" action="/login">
  <input name="username" placeholder="username">
  <input name="password" type="password" placeholder="password">
  <button type="submit">Sign in</button>
</form>
</body></html>"""


class App(Handler):
    def do_GET(self):
        path = self.path.split("?", 1)[0].rstrip("/") or "/"
        if path == "/":
            if sessions.get(self.cookies().get("session")):
                self.send_html('<a href="/admin">Admin console</a>')
            else:
                self.send_html(LOGIN_PAGE)
        elif path == "/robots.txt":
            self.send_text("User-agent: *\nDisallow: /admin/\nDisallow: /backup/\n")
        elif path == "/admin":
            user = sessions.get(self.cookies().get("session"))
            if not user:
                self.send_text("401 sign in first\n", 401)
                return
            role = conn.execute("SELECT role FROM users WHERE username = ?", (user,)).fetchone()
            if not role or role[0] != "admin":
                self.send_text("403 admins only\n", 403)
                return
            flag = conn.execute("SELECT value FROM secrets WHERE name = 'flag'").fetchone()[0]
            self.send_html("<h1>Admin console</h1><p>Welcome %s.</p><pre>%s</pre>" % (user, flag))
        elif path.startswith("/backup"):
            self.send_text("403 directory listing disabled\n", 403)
        else:
            self.not_found()

    def do_POST(self):
        if self.path.split("?", 1)[0] != "/login":
            self.not_found()
            return
        form = self.form()
        username = form.get("username", "")
        password = form.get("password", "")
        query = "SELECT username, role FROM users WHERE username='%s' AND password='%s'" % (username, password)
        try:
            row = conn.execute(query).fetchone()
        except sqlite3.OperationalError as exc:
            self.send_text("SQL error: %s\n" % exc, 500)
            return
        if not row or row[1] != "admin":
            self.send_text("Invalid credentials\n", 401)
            return
        sid = token(16)
        sessions[sid] = row[0]
        self.send_html("Signed in. Continue to /admin\n", 302,
                       headers=[("Set-Cookie", "session=%s; Path=/" % sid), ("Location", "/admin")])


if __name__ == "__main__":
    serve(PORT, App, [("Server", "BookHub/1.0"), ("X-Powered-By", "PythonBook")]).serve_forever()
