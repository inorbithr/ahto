#!/usr/bin/env python3
# Stub for the proof: answers /healthz like ahto does on the loopback listener.
import http.server, sys
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        ok = self.path == "/healthz"
        self.send_response(200 if ok else 404); self.end_headers(); self.wfile.write(b"ok\n" if ok else b"no\n")
    def log_message(self, *a): pass
http.server.HTTPServer(("127.0.0.1", 8080), H).serve_forever()
