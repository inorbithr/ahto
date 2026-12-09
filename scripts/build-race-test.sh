#!/bin/sh
# Proves scripts/build.sh never writes dist/ahto in place: while parallel light builds run
# (rounds of two) and exec loops run the binary, none may fail with "text file busy" (ETXTBSY,
# CI 2026-12-07: write-gate:probe and ingest-gate:probe exec dist/ahto while another task's
# build writes it). Light builds need no C compiler; build() uses the same temp-file-and-rename
# step, into its own AHTO_DIST. On the old `go build -o dist/ahto-light` this fails within a few rounds.
#   scripts/build-race-test.sh [rounds]     default 15
set -eu
cd "$(dirname "$0")/.."
export AHTO_LIGHT=1
rounds="${1:-15}"

# Part 1, the web app copy (#1163): scripts/build.sh puts the built web app into src/webui/dist
# with sync_webui, while other builds run it too and go vet / go build embed that directory. It
# must never leave a gap: a reader that lists the directory and opens each file (what the embed
# does) may not find a file gone, and a parallel copy may not fail. Run on scratch directories.
. scripts/lib/webui-sync.sh
web="$(mktemp -d)"
trap 'rm -rf "$web"' EXIT
mkdir -p "$web/dist" "$web/embed"
: >"$web/embed/.keep"
mkwebapp() { # mkwebapp <n> : a built app whose files keep their names and change their content
	rm -rf "$web/dist"
	mkdir -p "$web/dist/assets"
	echo "<html>$1</html>" >"$web/dist/index.html"
	for f in favicon.ico llms.txt assets/index.js assets/app.css assets/stable.js; do echo "$f $1" >"$web/dist/$f"; done
}
mkwebapp 0
sync_webui "$web/dist" "$web/embed"
web_loops=""
for n in 1 2 3; do
	(
		while [ ! -f "$web/stop" ]; do
			(cd "$web/embed" && find . -type f | while IFS= read -r f; do cat "$f" >/dev/null 2>&1 || echo "reader: $f vanished" >>"$web/read$n.err"; done)
			[ -f "$web/embed/index.html" ] || echo "reader: index.html missing" >>"$web/read$n.err"
		done
	) &
	web_loops="$web_loops $!"
done
wrc=0
w=0
while [ "$w" -lt "$rounds" ]; do
	w=$((w + 1))
	# a UI rebuild: Vite empties ui/app/dist first, and a build.sh that starts then finds no
	# index.html; it must leave the embedded app alone
	rm -rf "$web/dist"
	mkdir -p "$web/dist"
	sync_webui "$web/dist" "$web/embed" 2>"$web/sync0.$w.err"
	mkwebapp "$w"
	sync_webui "$web/dist" "$web/embed" 2>"$web/sync1.$w.err" &
	s1=$!
	sync_webui "$web/dist" "$web/embed" 2>"$web/sync2.$w.err" &
	s2=$!
	wait "$s1" || wrc=1
	wait "$s2" || wrc=1
done
touch "$web/stop"
# shellcheck disable=SC2086
wait $web_loops || true
if [ "$wrc" != 0 ] || cat "$web"/read*.err "$web"/sync*.err 2>/dev/null | grep -q .; then
	cat "$web"/read*.err "$web"/sync*.err 2>/dev/null | sort | uniq -c | head >&2
	echo "FAIL: copying the web app into src/webui/dist left a gap or failed" >&2
	exit 1
fi
# a file the new build no longer has goes, and the directory then equals the app
echo stale >"$web/embed/assets/old-1.js"
mkwebapp x
sync_webui "$web/dist" "$web/embed"
want="$(cd "$web/dist" && find . -type f | sort)"
got="$(cd "$web/embed" && find . -type f ! -name .keep | sort)"
if [ "$want" != "$got" ] || ! diff -r -x .keep "$web/dist" "$web/embed" >/dev/null; then
	echo "FAIL: sync_webui left a stale file or a missing one" >&2
	exit 1
fi
echo "ok: $rounds rounds of two parallel web app copies with reader loops, no gap"

out="$(mktemp -d)"
trap 'rm -rf "$out" "$web"' EXIT
# Build into an output directory of our own (AHTO_DIST, scripts/build.sh): other tasks of the
# same `ahto check` run build into dist/ meanwhile, and their in-flight temp files are not ours
# (#1378). The final check looks only here.
export AHTO_DIST="$out/dist"
scripts/build.sh >/dev/null # the first binary exists, so the loops have something to run
leftover_tmp() { # leftover_tmp <dir> : succeeds when a build temp file is left in <dir>
	ls "$1"/*.tmp.* >/dev/null 2>&1
}
# the check itself: quiet on a clean directory, loud on a planted temp file
mkdir "$out/plant"
if leftover_tmp "$out/plant"; then echo "FAIL: leftover check fires on an empty directory" >&2; exit 1; fi
: >"$out/plant/ahto-light.tmp.1"
if ! leftover_tmp "$out/plant"; then echo "FAIL: leftover check misses a planted temp file" >&2; exit 1; fi
# go build -o renames its result into place only when its work dir is on the same filesystem as
# the target, else it copies over the target in place (the CI case: /tmp and the checkout are
# different mounts). Put the work dir on another filesystem when /dev/shm exists, to hit that case.
if [ -d /dev/shm ] && [ -z "${GOTMPDIR:-}" ]; then
	GOTMPDIR="$(mktemp -d /dev/shm/ahto-build-race.XXXXXX)"
	export GOTMPDIR
	trap 'rm -rf "$out" "$web" "$GOTMPDIR"' EXIT
fi
loops=""
for n in 1 2 3 4; do
	(
		while [ ! -f "$out/stop" ]; do
			"$AHTO_DIST/ahto-light" --help >/dev/null 2>>"$out/exec$n.err" || true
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
if [ "$rc" != 0 ] || grep -qi 'text file busy' "$out"/*.log "$out"/*.err; then
	grep -i -h 'busy\|fail\|error\|cannot\|no such' "$out"/*.log "$out"/*.err | sort | uniq -c >&2
	echo "FAIL: a build or an exec hit ETXTBSY or failed" >&2
	exit 1
fi
if leftover_tmp "$AHTO_DIST"; then
	echo "FAIL: temporary file left in $AHTO_DIST" >&2
	exit 1
fi
echo "ok: $rounds rounds of two parallel builds with exec loops, no text file busy"
