#!/usr/bin/env bash
# wait-ready.sh waits for the ahto gateway on this machine to answer GET /readyz with 200, and
# says how long that took. scripts/deploy.sh runs it on the server right after the restart, so
# the deploy ends only once the gateway serves (atlas/studies/0007-demo-server.md). The address
# is protocol.listen from the settings in effect (`ahto config`), never written here; a
# wildcard host (empty, 0.0.0.0 or ::) is reached over localhost.
#
#   scripts/wait-ready.sh [config]    the config as `ahto --config` takes it (none: the defaults)
#
# AHTO is the binary (default ahto on PATH), READY_TIMEOUT the seconds to wait (default: the
# the heads' load time plus a margin, 300; see below).
# Exits 1 when the gateway never answers 200 in time, with the last answer. Proved by
# scripts/wait-ready-test.sh.
set -euo pipefail

ahto=${AHTO:-ahto}
# The gateway opens its port at once (`ahto serve --warm-wait` defaults to 0, ADR 0060) but
# /readyz answers 503 with a reason until the heads of every repository are loaded, so a normal
# start on a big lake is ready only after that load: 129 s on the public demo's seven large
# repositories (2026-12-09), which left 21 s under the old 150 s. WARM_WAIT is the time the
# script allows for the load (270 s, about twice what the demo needs); the margin is the one
# `ahto serve -b` adds to --warm-wait (cli/serve_background.go). The default is 300 s. A host
# with a bigger lake sets READY_TIMEOUT.
WARM_WAIT=270
MARGIN=30
timeout=${READY_TIMEOUT:-$((WARM_WAIT + MARGIN))}
args=()
[[ -n ${1:-} ]] && args=(--config "$1")

# protocol.listen from the YAML `ahto config` prints: the listen key one level under protocol.
# awk reads to the end, so ahto never writes into a closed pipe.
listen=$("$ahto" ${args[@]+"${args[@]}"} --log-level error config | awk '
	/^protocol:/ { p = 1; next }
	/^[^ ]/ { p = 0 }
	p && !done && /^  listen:/ { gsub(/["\047]/, "", $2); print $2; done = 1 }')
[[ -n $listen ]] || { echo "wait-ready.sh: no protocol.listen in the settings" >&2; exit 1; }

port=${listen##*:}
host=${listen%:*}
host=${host#[}
host=${host%]}
case $host in "" | 0.0.0.0 | ::) host=localhost ;; esac
[[ $host == *:* ]] && host="[$host]"
url="http://$host:$port/readyz"

# The time in tenths where bash has EPOCHREALTIME (5.0 and later), else in whole seconds.
now() { echo "${EPOCHREALTIME:-$SECONDS}" | tr , .; }
t0=$(now)
start=$SECONDS
last="no answer"
while ((SECONDS - start < timeout)); do
	if code=$(curl -sS -o /dev/null -w '%{http_code}' --max-time 2 "$url" 2>/dev/null); then
		[[ $code == 200 ]] && { awk -v a="$t0" -v b="$(now)" 'BEGIN { printf "gateway ready after %.1f s\n", b - a }'; exit 0; }
		last="HTTP $code"
	fi
	sleep 0.5
done
echo "wait-ready.sh: the gateway on port $port did not answer /readyz with 200 in $timeout s (last: $last)" >&2
exit 1
