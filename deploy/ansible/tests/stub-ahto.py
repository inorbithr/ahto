#!/usr/bin/env python3
# Stub for the proof: answers /healthz and /readyz like ahto does on the loopback listener, and
# /healthz?verbose with the JSON scripts/health-probe.sh reads.
import http.server, sys
ANSWERS = {"/healthz": b"ok\n", "/readyz": b"{}\n", "/healthz?verbose": b"{}\n"}
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        body = ANSWERS.get(self.path)
        self.send_response(200 if body else 404); self.end_headers(); self.wfile.write(body or b"no\n")
    def log_message(self, *a): pass
http.server.HTTPServer(("127.0.0.1", 8080), H).serve_forever()
