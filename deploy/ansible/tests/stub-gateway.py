#!/usr/bin/env python3
# Stub gateway for tests/identity-only.yml: answers /healthz with 200 and the identity routes the way a gateway
# with sign-in on does for a call with no session (401, "sign in first"). Usage: stub-gateway.py <dir>; it writes
# <dir>/port (a free loopback port) and <dir>/pid, then serves until killed.
import http.server, json, os, sys


class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path == "/healthz":
            code, body = 200, {"status": "ok"}
        elif self.path.startswith("/v1/identity/"):
            code, body = 401, {"code": "unauthenticated", "message": "sign in first"}
        else:
            code, body = 404, {"code": "not_found"}
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(json.dumps(body).encode())

    def log_message(self, *a):
        pass


d = sys.argv[1]
s = http.server.HTTPServer(("127.0.0.1", 0), H)
open(os.path.join(d, "pid"), "w").write(str(os.getpid()))
open(os.path.join(d, "port.tmp"), "w").write(str(s.server_port))
os.rename(os.path.join(d, "port.tmp"), os.path.join(d, "port"))
s.serve_forever()
