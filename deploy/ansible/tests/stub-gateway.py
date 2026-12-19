#!/usr/bin/env python3
# Stub gateway for tests/identity-only.yml and tests/identity-admin-invite.yml: answers like a gateway with sign-in
# on. A call with no session is refused (401, "sign in first"); /healthz is 200; a visitor reads the shared
# repositories; /api/... is the same as /... (the proxy path). The stub "node key" session is SESSIONSECRET123: with
# it POST /v1/identity/invites answers an invite (the stub token is TOKENSECRET456) and records the request body;
# POST /v1/identity/signout ends it. POST /v1/identity/invites/peek answers like an unknown token (404, "no such
# invite") and counts each call in <dir>/peeks; a file <dir>/peek-mode holding "500" or "name" makes it answer a 500
# or a refusal that names a person. Usage: stub-gateway.py <dir>; it writes <dir>/port and <dir>/pid, then serves.
import http.server, json, os, sys

D = sys.argv[1]
SESSION = "SESSIONSECRET123"
REPOS = {"repositories": [{"name": "github.com/acme/widget"}, {"name": "github.com/inorbit/docs"}]}


def live(h):
    return h.headers.get("ahto-session") == SESSION and not os.path.exists(os.path.join(D, "signedout"))


class H(http.server.BaseHTTPRequestHandler):
    def send(self, code, body):
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(json.dumps(body).encode())

    def path_(self):
        p = self.path.split("?")[0]
        return p[4:] if p.startswith("/api/") else p

    def do_GET(self):
        p = self.path_()
        if p == "/healthz":
            self.send(200, {"status": "ok"})
        elif p == "/v1/identity/session" and live(self):
            self.send(200, {"person": "owner"})
        elif p.startswith("/v1/identity/"):
            self.send(401, {"code": "unauthenticated", "message": "sign in first"})
        elif p == "/v1/p2p/networks":
            self.send(404, {"code": "not_found"})
        elif p == "/v1/source/repositories":
            self.send(200, REPOS)
        elif p == "/v1/source/refs":
            self.send(200, {"refs": []})
        else:
            self.send(404, {"code": "not_found"})

    def do_POST(self):
        p = self.path_()
        body = self.rfile.read(int(self.headers.get("Content-Length") or 0))
        if p == "/v1/identity/invites/peek":
            open(os.path.join(D, "peeks"), "a").write("x\n")
            mode = open(os.path.join(D, "peek-mode")).read().strip() if os.path.exists(os.path.join(D, "peek-mode")) else ""
            if mode == "500":
                self.send(500, {"code": "internal", "message": "boom"})
            elif mode == "name":
                self.send(404, {"code": "not_found", "message": "no such invite", "display_name": "Dana"})
            else:
                self.send(404, {"code": "not_found", "message": "no such invite"})
        elif p == "/v1/identity/invites" and live(self):
            open(os.path.join(D, "invite-body"), "wb").write(body)
            self.send(200, {"invite": {"expires_at": "2026-12-18T10:00:00Z"}, "token": "TOKENSECRET456"})
        elif p == "/v1/identity/signout" and live(self):
            if not os.path.exists(os.path.join(D, "no-signout")):  # a test makes the sign-out do nothing
                open(os.path.join(D, "signedout"), "w").write("1")
            self.send(200, {})
        else:
            self.send(401, {"code": "unauthenticated", "message": "sign in first"})

    def log_message(self, *a):
        pass


s = http.server.HTTPServer(("127.0.0.1", 0), H)
open(os.path.join(D, "pid"), "w").write(str(os.getpid()))
open(os.path.join(D, "port.tmp"), "w").write(str(s.server_port))
os.rename(os.path.join(D, "port.tmp"), os.path.join(D, "port"))
s.serve_forever()
