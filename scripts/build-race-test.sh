#!/bin/sh
# Proves scripts/build.sh never writes dist/ahto in place: while parallel light builds run
# (rounds of two) and exec loops run the binary, none may fail with "text file busy" (ETXTBSY,
# CI 2026-12-07: write-gate:probe and ingest-gate:probe exec dist/ahto while another task's
# build writes it). Light builds need no C compiler; build() uses the same temp-file-and-rename
# step. On the old `go build -o dist/ahto-light` this fails within a few rounds.
#   scripts/build-race-test.sh [rounds]     default 15
set -eu
cd "$(dirname "$0")/.."
export AHTO_LIGHT=1
rounds="${1:-15}"
scripts/build.sh >/dev/null # the first binary exists, so the loops have something to run
out="$(mktemp -d)"
trap 'rm -rf "$out"' EXIT
# go build -o renames its result into place only when its work dir is on the same filesystem as
# the target, else it copies over the target in place (the CI case: /tmp and the checkout are
# different mounts). Put the work dir on another filesystem when /dev/shm exists, to hit that case.
if [ -d /dev/shm ] && [ -z "${GOTMPDIR:-}" ]; then
	GOTMPDIR="$(mktemp -d /dev/shm/ahto-build-race.XXXXXX)"
	export GOTMPDIR
	trap 'rm -rf "$out" "$GOTMPDIR"' EXIT
fi
loops=""
for n in 1 2 3 4; do
	(
		while [ ! -f "$out/stop" ]; do
			dist/ahto-light --help >/dev/null 2>>"$out/exec$n.err" || true
		done
	) &
	loops="$loops $!"
done
rc=0
i=0
while [ "$i" -lt "$rounds" ]; do
	i=$((i + 1))
	# a different stamped key per build, so each one links a new file: go build leaves an
	# unchanged output alone, and only a changed one is written over the target.
	AHTO_BUNDLE_KEY="ed25519:a$i" scripts/build.sh >"$out/a$i.log" 2>&1 &
	a=$!
	AHTO_BUNDLE_KEY="ed25519:b$i" scripts/build.sh >"$out/b$i.log" 2>&1 &
	b=$!
	wait "$a" || rc=1
	wait "$b" || rc=1
done
touch "$out/stop"
# shellcheck disable=SC2086
wait $loops || true
if [ "$rc" != 0 ] || grep -qi 'text file busy' "$out"/*; then
	grep -i -h 'busy\|fail\|error' "$out"/* | sort | uniq -c >&2
	echo "FAIL: a build or an exec hit ETXTBSY or failed" >&2
	exit 1
fi
if ls dist/*.tmp.* >/dev/null 2>&1; then
	echo "FAIL: temporary file left in dist/" >&2
	exit 1
fi
echo "ok: $rounds rounds of two parallel builds with exec loops, no text file busy"
