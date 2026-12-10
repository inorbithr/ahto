#!/usr/bin/env bash
# health-probe-test.sh proves scripts/health-probe.sh (#1418) against a fake gateway on a free
# loopback port (python3, curl and jq): the healthy case, an older gateway with none of the new
# fields, and every alert rule. Run by the health:probe:test entry of ci/checks.json. The
# server and the temp dir are gone when it ends.
set -uo pipefail
cd "$(dirname "$0")/.." || exit 1
command -v python3 >/dev/null && command -v jq >/dev/null && command -v curl >/dev/null || {
	[[ -n ${CI:-} ]] && { echo "health-probe-test: FAIL: python3, curl or jq missing in CI" >&2; exit 1; }
	echo "health-probe-test: python3, curl or jq missing, skipped"; exit 0
}
w=$(mktemp -d); chmod 700 "$w"
srv=
cleanup() { [[ -n $srv ]] && { kill "$srv" 2>/dev/null; wait "$srv" 2>/dev/null; }; rm -rf "$w"; }
trap cleanup EXIT
cat >"$w/srv.py" <<'P'
import http.server, os, sys
d = sys.argv[1]
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        name = self.path.lstrip("/").split("?")[0]
        verbose = "verbose" in self.path
        code = 200
        f = os.path.join(d, name + (".verbose" if verbose else ""))
        try:
            code = int(open(os.path.join(d, name + ".status")).read())
        except OSError:
            pass
        body = open(f, "rb").read() if os.path.exists(f) else b"{}"
        self.send_response(code); self.send_header("Content-Length", str(len(body))); self.end_headers(); self.wfile.write(body)
    def log_message(self, *a): pass
if len(sys.argv) > 2:  # a unix socket
    import socketserver
    s = socketserver.UnixStreamServer(sys.argv[2], H)
    open(os.path.join(d, "sock"), "w").write(sys.argv[2])
else:
    s = http.server.HTTPServer(("127.0.0.1", 0), H)
    open(os.path.join(d, "port"), "w").write(str(s.server_port))
s.serve_forever()
P
mkdir "$w/d"
python3 "$w/srv.py" "$w/d" & srv=$!
for _ in $(seq 1 50); do [[ -s $w/d/port ]] && break; sleep 0.1; done
[[ -s $w/d/port ]] || { echo "health-probe-test: FAIL: fake gateway did not start" >&2; exit 1; }
url=http://127.0.0.1:$(cat "$w/d/port")
export AHTO_PROBE_RECHECK=0

ago() { date -u -d "$1 minutes ago" +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -v-"$1"M +%Y-%m-%dT%H:%M:%SZ; }
# verbose <json of the verbose body fields after started_at>
verbose() { printf '{"status":"ok","version":"t","started_at":"%s","restarts_recent":%s,"last_unclean_stop":""%s}' "${STARTED:-2026-12-09T10:00:00Z}" "${RESTARTS:-0}" "$1" >"$w/d/healthz.verbose"; }
build() { # kind name failures consecutive last_ok last_failure outcome
	printf '{"kind":"%s","name":"%s","failures_since_start":%s,"consecutive_failures":%s,"last_ok":"%s","last_failure":"%s","last_outcome":"%s"}' "$@"
}
rm -f "$w/d/readyz.status"
fails=0
# expect <name> <exit code> <text the stderr must hold> [state file]
expect() {
	local out rc
	out=$(AHTO_PROBE_STATE=${4:-} scripts/health-probe.sh "${5:-$url}" 2>&1); rc=$?
	if [[ $rc -ne $2 ]] || ! grep -qF -- "$3" <<<"$out"; then
		echo "health-probe-test: FAIL $1: exit $rc, output: $out" >&2; fails=$((fails + 1))
	else
		echo "health-probe-test: ok $1"
	fi
}
echo '{"status":"ok"}' >"$w/d/healthz"
verbose ''
expect "an older gateway with no build record" 0 "health-probe: ok"
verbose ",\"index_builds\":[$(build search_index demo 0 0 "$(ago 1)" "" ok)],\"spill_cap_hits_since_start\":0,\"spill_cap_hits_last_hour\":0"
expect "healthy" 0 "health-probe: ok"
verbose ",\"index_builds\":[$(build search_index '' 2 1 "$(ago 1)" "$(ago 0)" other)]"
expect "merged no-name entry, two repositories failing once each, is not an alert" 0 "health-probe: ok"
verbose ",\"index_builds\":[$(build search_index '' 2 2 "$(ago 1)" "$(ago 0)" other)]"
expect "merged no-name entry, one repository failing twice, alerts" 1 "search_index (2 in a row, other)"
verbose ",\"index_builds\":[$(build search_index demo 2 2 "$(ago 1)" "$(ago 0)" spill_cap)],\"spill_cap_hits_since_start\":2,\"spill_cap_hits_last_hour\":2"
expect "2 failures in a row" 1 "search_index demo (2 in a row, spill_cap)"
verbose ",\"index_builds\":[$(build warm_rust '' 1 1 "" "$(ago 0)" other)]"
expect "failed, never worked" 1 "warm_rust (1 in a row, other)"
verbose ",\"index_builds\":[$(build search_index demo 1 1 "$(ago 30)" "$(ago 0)" memory)]"
expect "failed, no success for 30 minutes" 1 "search_index demo (1 in a row, memory)"
verbose ",\"index_builds\":[$(build search_index demo 1 1 "$(ago 2)" "$(ago 0)" memory)]"
expect "one failure a minute after a success is not yet an alert" 0 "health-probe: ok"
verbose ",\"index_builds\":[],\"spill_cap_hits_since_start\":3,\"spill_cap_hits_last_hour\":3"
expect "3 spill cap hits in an hour" 1 "spill cap was hit 3 times"
verbose ",\"index_builds\":[$(build search_index demo 1 1 "$(ago 2)" "$(ago 0)" spill_cap)],\"spill_cap_hits_since_start\":1,\"spill_cap_hits_last_hour\":1"
expect "1 spill cap hit with a failing build" 1 "1 build(s) are failing"
verbose ",\"index_builds\":[$(build search_index demo 1 0 "$(ago 0)" "$(ago 5)" ok)],\"spill_cap_hits_since_start\":1,\"spill_cap_hits_last_hour\":1"
expect "1 spill cap hit, the build works again" 0 "health-probe: ok"
RESTARTS=3 verbose ''
expect "a restart loop warns" 0 "warning: restarts_recent is 3"
verbose ''
for t in 2026-12-09T10:00:00Z 2026-12-09T10:20:00Z 2026-12-09T10:40:00Z; do STARTED=$t verbose ''; expect "start $t" 0 "health-probe: ok" "$w/state"; done
STARTED=2026-12-09T10:50:00Z verbose ''
expect "the start time changed twice in an hour warns" 0 "the start time changed" "$w/state"
echo 503 >"$w/d/readyz.status"
expect "/readyz down twice" 1 "/readyz answered 503 twice"
rm -f "$w/d/readyz.status"; echo 500 >"$w/d/healthz.status"
expect "/healthz down twice" 1 "/healthz answered 500 twice"

# A listen address is probed on loopback: no host, 0.0.0.0, [::] (the last one only where IPv6
# loopback is up, so it is checked on the URL the probe builds, through a stub curl).
port=$(cat "$w/d/port")
rm -f "$w/d/healthz.status"
for l in ":$port" "0.0.0.0:$port" "http://:$port" "http://0.0.0.0:$port/" "127.0.0.1:$port"; do
	expect "listen address $l" 0 "health-probe: ok" "" "$l"
done
mkdir "$w/bin"
printf '#!/bin/sh\nfor a; do u=$a; done; echo "$u" >>"%s/urls"; echo 200; exit 0\n' "$w" >"$w/bin/curl"
chmod +x "$w/bin/curl"
PATH="$w/bin:$PATH" AHTO_PROBE_STATE= scripts/health-probe.sh "[::]:8080" >/dev/null 2>&1
grep -qxF "http://[::1]:8080/healthz" "$w/urls" && echo "health-probe-test: ok listen address [::]:8080 is [::1]" \
	|| { echo "health-probe-test: FAIL [::]:8080 was probed as: $(head -1 "$w/urls")" >&2; fails=$((fails + 1)); }

# jq missing: the probe fails at once and says so (it reads the readyz "loading:" errors with jq).
mkdir "$w/nojq"
printf '#!/bin/sh\nexit 0\n' >"$w/nojq/curl"
chmod +x "$w/nojq/curl"
out=$(PATH="$w/nojq" AHTO_PROBE_STATE= /bin/bash scripts/health-probe.sh 2>&1) && rc=0 || rc=$?
if ((rc != 0)) && [[ $out == *"jq is required"* ]]; then echo "health-probe-test: ok no jq fails with a clear message"
else echo "health-probe-test: FAIL no jq: rc=$rc out=$out" >&2; fails=$((fails + 1)); fi

# Starting: the port is closed while the heads load, so a refused connection waits (up to
# AHTO_PROBE_STARTUP) and is not an alert; a gateway that never listens still fails; a 503
# answer is never forgiven.
free=$(python3 -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])')
python3 - "$w/srv.py" "$w/late.py" "$free" <<'P'
import sys
src = open(sys.argv[1]).read().replace('("127.0.0.1", 0)', '("127.0.0.1", ' + sys.argv[3] + ')')
open(sys.argv[2], "w").write("import time; time.sleep(2)\n" + src)
P
python3 "$w/late.py" "$w/d" & late=$!
AHTO_PROBE_POLL=1 AHTO_PROBE_STARTUP=15 expect "a gateway that is still starting is not an alert" 0 "health-probe: ok" "" "http://127.0.0.1:$free"
kill "$late" 2>/dev/null; wait "$late" 2>/dev/null
AHTO_PROBE_POLL=1 AHTO_PROBE_STARTUP=2 expect "a gateway that never listens fails" 1 "/healthz answered 000 twice" "" "http://127.0.0.1:$free"
echo 503 >"$w/d/readyz.status"
AHTO_PROBE_POLL=1 AHTO_PROBE_STARTUP=15 expect "a real /readyz 503 still alerts" 1 "/readyz answered 503 twice"
rm -f "$w/d/readyz.status"
# Starting, as #1424 will answer it: the port is open at once and /readyz is 503 with a backend
# error that starts with "loading:" until the heads are loaded. It is starting within the startup
# time, in wall time; once that has passed it is an alert; any other 503 body alerts at once.
echo 503 >"$w/d/readyz.status"; echo '{"backends":[{"name":"base","error":"loading: reading the heads of the repositories (3 of 40)"}]}' >"$w/d/readyz"
( sleep 2; rm -f "$w/d/readyz.status" "$w/d/readyz" ) & flip=$!
AHTO_PROBE_POLL=1 AHTO_PROBE_STARTUP=15 expect "a 503 loading: answer is starting, not an alert" 0 "health-probe: ok"
wait "$flip"
echo 503 >"$w/d/readyz.status"; echo '{"backends":[{"name":"base","error":"loading: reading the heads of the repositories (3 of 40)"}]}' >"$w/d/readyz"
SECONDS=0
AHTO_PROBE_POLL=1 AHTO_PROBE_STARTUP=2 expect "a 503 loading: answer that never ends fails after the startup time" 1 "/readyz answered 503 twice"
((SECONDS >= 2 && SECONDS < 8)) && echo "health-probe-test: ok the loading wait took $SECONDS s" || { echo "health-probe-test: FAIL the loading wait took $SECONDS s, want 2 to 7" >&2; fails=$((fails + 1)); }
echo '{"backend":"search is down"}' >"$w/d/readyz"
SECONDS=0
AHTO_PROBE_POLL=1 AHTO_PROBE_STARTUP=30 expect "a 503 with another body alerts without waiting" 1 "/readyz answered 503 twice"
((SECONDS < 5)) && echo "health-probe-test: ok that took $SECONDS s" || { echo "health-probe-test: FAIL a plain 503 waited $SECONDS s" >&2; fails=$((fails + 1)); }
rm -f "$w/d/readyz.status" "$w/d/readyz"

# The startup time is wall time, not a count of polls: a host that accepts the connection and
# never answers (a blackhole) makes every request hang until its limit, and the probe still
# ends near AHTO_PROBE_STARTUP, not after STARTUP polls of (limit + poll) each.
python3 - "$w/hang.port" <<'P' &
import socket, sys, time
s = socket.socket(); s.bind(("127.0.0.1", 0)); s.listen(8)
open(sys.argv[1], "w").write(str(s.getsockname()[1]))
time.sleep(60)
P
hang=$!
for _ in $(seq 1 50); do [[ -s $w/hang.port ]] && break; sleep 0.1; done
SECONDS=0
AHTO_PROBE_POLL=1 AHTO_PROBE_STARTUP=4 AHTO_PROBE_MAXTIME=1 expect "a host that never answers fails" 1 "/healthz answered 000 twice" "" "http://127.0.0.1:$(cat "$w/hang.port")"
((SECONDS >= 4 && SECONDS < 8)) && echo "health-probe-test: ok the hung host took $SECONDS s" || { echo "health-probe-test: FAIL the hung host took $SECONDS s, want 4 to 7 (wall time, not polls)" >&2; fails=$((fails + 1)); }
kill "$hang" 2>/dev/null; wait "$hang" 2>/dev/null

# A unix socket listen value is probed on the socket (curl --unix-socket), in the three forms,
# and a socket that is not there is starting, then an alert: it is never skipped and never
# probed as a TCP host name.
sock="$w/ahto.sock"
python3 "$w/srv.py" "$w/d" "$sock" & usrv=$!
for _ in $(seq 1 50); do [[ -S $sock ]] && break; sleep 0.1; done
for l in "unix:$sock" "unix://$sock" "$sock"; do
	expect "unix socket $l" 0 "health-probe: ok" "" "$l"
done
verbose ",\"index_builds\":[$(build search_index demo 2 2 "$(ago 1)" "$(ago 0)" spill_cap)]"
expect "a rule alerts over the unix socket too" 1 "search_index demo (2 in a row, spill_cap)" "" "unix:$sock"
kill "$usrv" 2>/dev/null; wait "$usrv" 2>/dev/null
AHTO_PROBE_POLL=1 AHTO_PROBE_STARTUP=2 expect "a dead unix socket alerts" 1 "/healthz answered 000 twice" "" "unix:$sock"
# The Ansible unit passes AHTO_PROBE_URL as http://<listen> only for a bare host:port; a listen
# value that has a scheme (http://, https://) or is a unix socket (unix:, /path) goes unchanged.
# The test reads the pattern out of the template, so the template is what is checked.
tpl=deploy/ansible/roles/ahto/templates/ahto-health-probe.service.j2
pat=$(sed -n "s/.*is match('\(.*\)') else.*/\1/p" "$tpl")
if [[ -z $pat ]]; then
	echo "health-probe-test: FAIL no scheme pattern in $tpl" >&2; fails=$((fails + 1))
else
	for l in "http://127.0.0.1:8080:keep" "https://ahto.example:443:keep" "unix:/run/ahto.sock:keep" "unix:///run/ahto.sock:keep" "/run/ahto.sock:keep" "127.0.0.1:8080:prefix" ":8080:prefix" "[::]:8080:prefix"; do
		v=${l%:*}; want=${l##*:}; got=prefix
		[[ $v =~ $pat ]] && got=keep
		[[ $got == "$want" ]] && echo "health-probe-test: ok unit URL for listen $v is $want" \
			|| { echo "health-probe-test: FAIL unit URL for listen $v: $got, want $want" >&2; fails=$((fails + 1)); }
	done
fi
((fails == 0)) || { echo "health-probe-test: $fails failed" >&2; exit 1; }
echo "health-probe-test: all passed"
