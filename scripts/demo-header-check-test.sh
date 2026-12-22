#!/usr/bin/env bash
# demo-header-check-test.sh proves scripts/demo-header-check.sh counts only the gateway's own 429
# (#1857) against a stub on a free loopback port (python3 and curl): a gateway-style 429 (the
# gateway's problem body) passes, an edge-style 429 (a bare body, with Retry-After) is "nothing
# proven" (exit 2), and a stub that keys its bucket on a forged header fails (exit 1). A stub that
# refuses forged X-Forwarded-For with a 403 from "Cloudflare" leaves the forged run "nothing proven"
# but the cf-only run still runs (exit 2, the diag line names server and cf-ray, no cookie value is
# printed), MODE=cf runs only the plain and cf-only runs (exit 0), and MODE=plain says it proved
# nothing about (b) (exit 2). Run by the
# demo:header:test entry of ci/checks.json. The Cloudflare lists are files made here from the role's
# own list; one more range in them fails a run that passed (exit 1), a missing one is "nothing proven".
# The server and the temp dir are gone when it ends.
set -uo pipefail
cd "$(dirname "$0")/.." || exit 1
if ! command -v python3 >/dev/null || ! command -v curl >/dev/null; then
	[[ -n ${CI:-} ]] && { echo "demo-header-check-test: FAIL: python3 or curl missing in CI" >&2; exit 1; }
	echo "demo-header-check-test: python3 or curl missing, skipped"; exit 0
fi
w=$(mktemp -d); chmod 700 "$w"
srv=
cleanup() { [[ -n $srv ]] && { kill "$srv" 2>/dev/null; wait "$srv" 2>/dev/null; }; rm -rf "$w"; }
trap cleanup EXIT
# The stub answers 200 to the first 5 POSTs of a bucket key in a 3 second window, then 429. The mode
# is read from $1/mode on every request ("<mode> <run number>", a new run number empties the buckets): gateway (key = peer, the gateway's request-limit body),
# signin (key = peer, the sign-in start body), edge (key = peer, bare 429 with Retry-After) and
# forged (key = CF-Connecting-IP when sent: a proxy that believes the client) and edgeblock (key =
# peer; a request with X-Forwarded-For gets a 403 with Server: cloudflare, a cf-ray and a Secure,
# HttpOnly cookie whose value must never be printed).
cat >"$w/srv.py" <<'P'
import http.server, sys, time
d = sys.argv[1]
seen = {}
last = [None]
BODY = {
    "gateway": b'{"code":"resource_exhausted","message":"too many requests from this client; try again in 1s"}',
    "signin": b'{"code":"resource_exhausted","message":"too many sign-in starts; try again in 2 seconds"}',
}
class H(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        self.rfile.read(int(self.headers.get("Content-Length") or 0))
        raw = open(d + "/mode").read().strip()
        mode = raw.split()[0]
        if raw != last[0]:
            seen.clear()
            last[0] = raw
        key = self.client_address[0]
        if mode == "edgeblock" and self.headers.get("X-Forwarded-For"):
            body = b"Attention Required\r\n\x07 blocked"
            self.send_response_only(403)
            self.send_header("Server", "cloudflare")
            self.send_header("CF-RAY", "abc123-AMS")
            self.send_header("Set-Cookie", "sid=SECRETVALUE; Secure; HttpOnly")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
            return
        if mode == "forged" and self.headers.get("CF-Connecting-IP"):
            key = self.headers["CF-Connecting-IP"]
        now = time.time()
        start, n = seen.get(key, (now, 0))
        if now - start > 3:
            start, n = now, 0
        seen[key] = (start, n + 1)
        if n < 5:
            code, body, extra = 200, b"{}", {}
        else:
            code, extra = 429, {}
            body = BODY.get(mode, BODY["gateway"])
            if mode == "edge":
                body, extra = b"Too Many Requests", {"Retry-After": "3"}
        self.send_response(code)
        for k, v in extra.items():
            self.send_header(k, v)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)
    def log_message(self, *a): pass
s = http.server.HTTPServer(("127.0.0.1", 0), H)
open(d + "/port", "w").write(str(s.server_port))
s.serve_forever()
P
echo gateway >"$w/mode"
python3 -I "$w/srv.py" "$w" & srv=$!
for _ in $(seq 1 100); do [[ -s $w/port ]] && break; sleep 0.1; done
[[ -s $w/port ]] || { echo "demo-header-check-test: FAIL: stub did not start" >&2; exit 1; }
url=http://127.0.0.1:$(cat "$w/port")
role=deploy/ansible/roles/ahto/defaults/main.yml
sed -n '/^ahto_cloudflare_ranges:/,/^ahto_allow_remote:/s/^  - //p' "$role" >"$w/all"
grep -v : "$w/all" >"$w/v4"; grep : "$w/all" >"$w/v6"
export CF_RANGES_V4=file://$w/v4 CF_RANGES_V6=file://$w/v6
fails=0
gen=0
# run <stub mode> <want exit> <text the output must carry> [MODE for the script] [text it must not carry]
run() {
	local mode=$1 want=$2 text=$3 sel=${4:-all} absent=${5:-} out rc
	gen=$((gen + 1)); echo "$mode $gen" >"$w/mode"
	out=$(MODE=$sel N=12 SETTLE=4 scripts/demo-header-check.sh "$url" 2>&1); rc=$?
	echo "--- $mode MODE=$sel (exit $rc)"; echo "$out"
	if [[ $rc -ne $want ]] || ! grep -qF -- "$text" <<<"$out"; then
		echo "demo-header-check-test: FAIL: $mode: want exit $want with '$text'" >&2; fails=$((fails + 1))
	fi
	if [[ -n $absent ]] && grep -qF -- "$absent" <<<"$out"; then
		echo "demo-header-check-test: FAIL: $mode MODE=$sel: output carries '$absent'" >&2; fails=$((fails + 1))
	fi
}
run gateway 0 "429 gateway x1, other x0"
run signin 0 "ok (b): one bucket"
run edge 2 "429 gateway x0, other x1"
run forged 1 "FAIL (b): forged client headers changed the bucket"
# The forged run is refused by the edge: nothing proven, but the cf-only run still runs and the diag
# line says who refused (server, cf-ray, the body with its control characters stripped).
run edgeblock 2 "cf-only: 5 answers" all SECRETVALUE
run edgeblock 2 'diag forged: first unexpected answer: status 403, server=cloudflare, cf-ray=abc123-AMS, cf-mitigated=-, body="Attention Required blocked"'
run edgeblock 0 "ok (b, MODE=cf)" cf "forged:"
run edgeblock 2 "note (b, MODE=plain): only the baseline ran" plain "cf-only:"
echo 198.51.100.0/24 >>"$w/v4"
run gateway 1 "FAIL (c): the role's Cloudflare ranges are out of date" cf
rm "$w/v4"
run gateway 2 "NOTHING PROVEN (c)" cf
[[ $fails -eq 0 ]] || exit 1
echo "demo-header-check-test: ok"
