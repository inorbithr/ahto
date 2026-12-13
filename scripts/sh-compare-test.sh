#!/usr/bin/env bash
# sh-compare-test.sh proves scripts/sh-compare.sh (RFC 0055 step (b)) against two stub sites on free
# loopback ports (python3 and curl): the same site passes; a different body, a different status, a
# redirect, an empty body, an error on both names and a name that does not answer each fail; the URL
# checks refuse plain http off loopback, an option-shaped value and userinfo. Run by the
# sh:compare:test entry of ci/checks.json. The servers and the temp dir are gone when it ends.
set -uo pipefail
cd "$(dirname "$0")/.." || exit 1
command -v python3 >/dev/null && command -v curl >/dev/null || {
	[[ -n ${CI:-} ]] && { echo "sh-compare-test: FAIL: python3 or curl missing in CI" >&2; exit 1; }
	echo "sh-compare-test: python3 or curl missing, skipped"; exit 0
}
w=$(mktemp -d); chmod 700 "$w"
pids=()
cleanup() { for p in "${pids[@]}"; do kill "$p" 2>/dev/null; wait "$p" 2>/dev/null; done; rm -rf "$w"; }
trap cleanup EXIT
# A site is a directory: a file per path (/api/healthz is api/healthz), <file>.status holds a status
# other than 200, <file>.location makes it a 301 to that value.
cat >"$w/srv.py" <<'P'
import http.server, os, sys
d = sys.argv[1]
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        name = self.path.split("?")[0].strip("/") or "index"
        f = os.path.join(d, name)
        def rd(suffix):
            try: return open(f + suffix).read().strip()
            except OSError: return None
        if rd(".location"):
            self.send_response(301); self.send_header("Location", rd(".location")); self.send_header("Content-Length", "0"); self.end_headers(); return
        code = int(rd(".status") or 200)
        body = open(f, "rb").read() if os.path.isfile(f) else b""
        if not os.path.isfile(f) and code == 200: code = 404
        self.send_response(code); self.send_header("Content-Length", str(len(body))); self.end_headers(); self.wfile.write(body)
    def log_message(self, *a): pass
s = http.server.HTTPServer(("127.0.0.1", 0), H)
open(os.path.join(d, ".port"), "w").write(str(s.server_port))
s.serve_forever()
P
# site <dir>: the six default paths with bodies that name the site content, not the host.
site() {
	mkdir -p "$w/$1/api"
	printf '<html>ahto front page</html>' >"$w/$1/index"
	printf '<html>docs</html>' >"$w/$1/docs"
	printf '{"status":"ok"}' >"$w/$1/api/healthz"
	printf '{"openapi":"3.1.0"}' >"$w/$1/api/openapi.json"
	printf '#!/bin/sh\necho install\n' >"$w/$1/install.sh"
	printf '# ahto\n' >"$w/$1/llms.txt"
}
start() { # start <dir> <variable>: sets the variable to the base URL (no subshell: the server must stay ours)
	python3 "$w/srv.py" "$w/$1" >/dev/null 2>&1 & pids+=($!)
	for _ in $(seq 1 50); do [[ -s $w/$1/.port ]] && break; sleep 0.1; done
	[[ -s $w/$1/.port ]] || { echo "sh-compare-test: FAIL: stub site $1 did not start" >&2; exit 1; }
	printf -v "$2" 'http://127.0.0.1:%s' "$(cat "$w/$1/.port")"
}
site a; site b
start a A; start b B
fails=0
# expect <name> <exit code> <text the output must hold> <args...>
expect() {
	local name=$1 want=$2 text=$3 out rc
	shift 3
	out=$(scripts/sh-compare.sh "$@" 2>&1); rc=$?
	if [[ $rc -ne $want ]] || ! grep -qF -- "$text" <<<"$out"; then
		echo "sh-compare-test: FAIL $name: exit $rc (want $want), want '$text' in: $out" >&2; fails=$((fails + 1))
	else
		echo "sh-compare-test: ok $name"
	fi
}
expect "the same site passes" 0 "sh-compare: ok, 6 paths" "$A" "$B"
expect "named paths only" 0 "sh-compare: ok, 1 paths" "$A" "$B" /llms.txt
printf '#!/bin/sh\necho changed\n' >"$w/b/install.sh"
expect "a different body fails" 1 "/install.sh: the bodies differ" "$A" "$B"
site b
printf '404' >"$w/b/api/healthz.status"
expect "a different status fails" 1 "/api/healthz: HTTP 200 from $A, HTTP 404 from $B" "$A" "$B"
rm "$w/b/api/healthz.status"
printf 'https://ahto.example/install.sh\n' >"$w/b/install.sh.location"
expect "a redirect on one name fails" 1 "/install.sh: HTTP 200 from $A, HTTP 301 from $B" "$A" "$B"
printf 'https://ahto.example/install.sh\n' >"$w/a/install.sh.location"
expect "a redirect on both names fails" 1 "both names redirect (HTTP 301)" "$A" "$B" /install.sh
rm "$w/a/install.sh.location" "$w/b/install.sh.location"
: >"$w/a/llms.txt"; : >"$w/b/llms.txt"
expect "an empty body on both fails" 1 "/llms.txt: empty body from both names" "$A" "$B" /llms.txt
site a; site b
expect "an error on both names fails" 1 "/nope: HTTP 404 from both names" "$A" "$B" /nope
dead=$(python3 -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1])')
expect "a name that does not answer fails" 1 "/: HTTP 200 from $A, HTTP 000 from http://127.0.0.1:$dead" "$A" "http://127.0.0.1:$dead" /
expect "http off loopback is refused" 1 "refused a plain http URL" "$A" http://ahto.example
expect "an option-shaped value is refused" 1 "refused a host or URL" "$A" --output=x
expect "userinfo is refused" 1 "refused a host or URL" "$A" "https://u@ahto.example"
expect "one base is a usage error" 2 "usage: sh-compare.sh" "$A"
expect "a path without a slash is named" 1 "path 'x' does not start with /" "$A" "$B" x
((fails == 0)) || { echo "sh-compare-test: $fails failed" >&2; exit 1; }
echo "sh-compare-test: all passed"
