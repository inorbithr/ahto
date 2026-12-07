#!/bin/sh
# Proves scripts/build.sh never writes dist/ahto in place: while two light builds run in parallel,
# a loop executes the binary, and none of them may fail with "text file busy" (ETXTBSY, CI
# 2026-12-07). Light builds need no C compiler; build() uses the same temp-file-and-rename step.
# Run by hand or on nevio-server: scripts/build-race-test.sh
set -eu
cd "$(dirname "$0")/.."
export AHTO_LIGHT=1
scripts/build.sh >/dev/null # the first binary exists, so the loop has something to run
out="$(mktemp -d)"
trap 'rm -rf "$out"' EXIT
(
	while [ ! -f "$out/stop" ]; do
		dist/ahto-light version >/dev/null 2>>"$out/exec.err" || true
	done
) &
loop=$!
scripts/build.sh >"$out/a.log" 2>&1 &
a=$!
scripts/build.sh >"$out/b.log" 2>&1 &
b=$!
rc=0
wait "$a" || rc=1
wait "$b" || rc=1
touch "$out/stop"
wait "$loop" || true
if [ "$rc" != 0 ] || grep -qi 'text file busy' "$out"/*.log "$out/exec.err"; then
	cat "$out"/*.log "$out/exec.err" >&2
	echo "FAIL: a build or an exec hit ETXTBSY or failed" >&2
	exit 1
fi
[ -z "$(ls dist/*.tmp.* 2>/dev/null)" ] || { echo "FAIL: temporary file left in dist/" >&2; exit 1; }
echo "ok: two parallel builds and an exec loop, no text file busy"
