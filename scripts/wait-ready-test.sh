#!/usr/bin/env bash
# wait-ready-test.sh proves scripts/wait-ready.sh against a fake gateway on loopback (a python3
# listener that answers /readyz with 503 for its first N seconds, then 200) and a fake ahto that
# prints the settings: ready after a delay, a wildcard listen address, a gateway that never gets
# ready, nothing listening, a config without protocol.listen, and the --config argument.
# Also pins the default wait (120 s + margin) to the gateway's --warm-wait default.
# Needs python3 and curl; takes about 10 s. Run by `mise run deploy:wait:test`.
set -euo pipefail
cd "$(dirname "$0")/.."
command -v python3 >/dev/null || { echo "wait-ready-test.sh: python3 missing" >&2; exit 1; }
command -v curl >/dev/null || { echo "wait-ready-test.sh: curl missing" >&2; exit 1; }

tmp=$(mktemp -d)
pids=()
cleanup() {
	for p in ${pids[@]+"${pids[@]}"}; do kill "$p" 2>/dev/null || true; done
	rm -rf "$tmp"
}
trap cleanup EXIT

# fake_gateway <ready-after-seconds, or never> starts one and sets port to where it listens.
fake_gateway() {
	local portfile
	portfile=$(mktemp "$tmp/port.XXXX")
	python3 -I -c '
import http.server, sys, time
after = None if sys.argv[1] == "never" else float(sys.argv[1])
start = time.monotonic()
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        ready = self.path == "/readyz" and after is not None and time.monotonic() - start >= after
        self.send_response(200 if ready else 503)
        self.end_headers()
    def log_message(self, *a):
        pass
s = http.server.HTTPServer(("localhost", 0), H)
open(sys.argv[2], "w").write(str(s.server_address[1]))
s.serve_forever()
' "$1" "$portfile" >/dev/null 2>&1 &
	pids+=($!)
	for _ in $(seq 50); do
		[[ -s $portfile ]] && { port=$(cat "$portfile"); return; }
		sleep 0.1
	done
	echo "wait-ready-test.sh: the fake gateway did not start" >&2
	exit 1
}

# fake_ahto <listen> writes a fake ahto that prints the settings with that listen address (none
# when empty), the way `ahto config` does, and records its arguments.
fake_ahto() {
	cat >"$tmp/ahto" <<EOF
#!/usr/bin/env bash
echo "\$*" >"$tmp/args"
printf 'log:\n  listen: wrong\nprotocol:\n'
[[ -n "$1" ]] && printf '  listen: %s\n' "$1"
printf '  admin_listen: wrong\n  rpcs:\n    listen: wrong\nlake:\n  dir: x\n'
EOF
	chmod +x "$tmp/ahto"
}

run() { AHTO=$tmp/ahto scripts/wait-ready.sh "$@" >"$tmp/out" 2>&1; }
fail() { echo "wait-ready-test.sh: $1" >&2; cat "$tmp/out" >&2; exit 1; }

# Ready 2 s after the fake starts: waits, then says how long it took, from its own start; the
# config reaches ahto.
fake_gateway 2
fake_ahto "localhost:$port"
run x.yaml || fail "a gateway ready after 2 s failed"
grep -Eq '^gateway ready after [1-4]\.[0-9] s$' "$tmp/out" || fail "no or wrong ready time"
[[ $(cat "$tmp/args") == "--config x.yaml --log-level error config" ]] || fail "the config did not reach ahto: $(cat "$tmp/args")"

# A wildcard host is reached over localhost; no argument means no --config.
fake_gateway 0
fake_ahto "0.0.0.0:$port"
run || fail "a wildcard listen address failed"
[[ $(cat "$tmp/args") == "--log-level error config" ]] || fail "ahto got arguments with no config: $(cat "$tmp/args")"
fake_ahto ":$port"
run || fail "an empty listen host failed"

# The default wait covers the gateway's 120 s start wait plus a margin: the script names both
# numbers, and READY_TIMEOUT still overrides the sum.
grep -q '^WARM_WAIT=120$' scripts/wait-ready.sh || fail "WARM_WAIT is not the gateway's 120 s"
grep -Eq '^timeout=\$\{READY_TIMEOUT:-\$\(\(WARM_WAIT \+ MARGIN\)\)\}$' scripts/wait-ready.sh || fail "the default is not WARM_WAIT + MARGIN"
grep -q '2 \* time.Minute, Sources: ucli.EnvVars(EnvPrefix + "WARM_WAIT")' cli/settings.go || fail "cli/settings.go --warm-wait is no longer 2m: update WARM_WAIT"

# Never ready: fails after the timeout with the last answer.
fake_gateway never
fake_ahto "localhost:$port"
if READY_TIMEOUT=2 run; then fail "a gateway that never got ready passed"; fi
grep -q 'did not answer /readyz with 200 in 2 s (last: HTTP 503)' "$tmp/out" || fail "wrong timeout message"

# Nothing listening: fails with no answer.
fake_ahto "localhost:$port"
kill "${pids[${#pids[@]}-1]}" && wait "${pids[${#pids[@]}-1]}" 2>/dev/null || true
if READY_TIMEOUT=1 run; then fail "a closed port passed"; fi
grep -q '(last: no answer)' "$tmp/out" || fail "wrong message for a closed port"

# No protocol.listen: fails at once.
fake_ahto ""
if run; then fail "settings without protocol.listen passed"; fi
grep -q 'no protocol.listen' "$tmp/out" || fail "wrong message for missing protocol.listen"

echo "wait-ready-test.sh: ok (ready after a delay with its time, wildcard and empty hosts, never ready, closed port, no listen key, --config passed)"
