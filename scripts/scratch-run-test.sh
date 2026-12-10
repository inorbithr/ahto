#!/usr/bin/env bash
# scratch-run-test.sh proves scripts/scratch-run.sh with small limits and no gateway: a command
# that writes past --disk is killed and reported as disk, one that allocates past --mem as memory,
# a sleep past --time as time, the free-disk floor stops a run, a signal is reported as signal, a
# normal command succeeds and the folder is deleted, a read-only module cache in the folder is
# deleted, the caches point into the folder, a non-empty folder is refused, --keep copies an
# artifact of a good run, and the summary line has its format. Needs python3. About 25 s. Run by
# `mise run scratch:run:test` on the Mac and in CI (the memory limit there is the Linux path the
# script finds: a systemd user scope, a cgroup, or ulimit plus the RSS watcher).
set -euo pipefail
cd "$(dirname "$0")/.."
command -v python3 >/dev/null || { echo "scratch-run-test.sh: python3 missing" >&2; exit 1; }
sr=$PWD/scripts/scratch-run.sh
base=$(mktemp -d "${TMPDIR:-/tmp}/scratch-run-test.XXXXXX")
base=$(cd "$base" && pwd -P)
cleanup() { chmod -R u+w "$base" 2>/dev/null || true; rm -rf "$base"; }
trap cleanup EXIT
fail() { echo "scratch-run-test.sh: $*" >&2; exit 1; }

# run <name> <args...>: runs the script, sets rc and line (the summary), keeps its stderr in $base/err.
run() {
	local name=$1; shift
	set +e
	"$sr" --dir "$base/$name" "$@" 2>"$base/err"
	rc=$?
	set -e
	line=$(grep '^scratch-run: ' "$base/err" | tail -1 || true)
	[ -n "$line" ] || fail "$name: no summary line: $(cat "$base/err")"
	[ ! -e "$base/$name" ] || fail "$name: folder still exists"
}
want() { case "$line" in *"$1"*) ;; *) fail "$name: want '$1' in: $line" ;; esac; }

# Disk: writes 5 MB every 0.3 s past a 20 MB cap.
name=disk
run disk --disk 20M --time 30s -- bash -c 'i=0; while :; do i=$((i+1)); dd if=/dev/zero of="$TMPDIR/f$i" bs=1048576 count=5 2>/dev/null; sleep 0.3; done'
want "cap=disk"; want "folder=deleted"; [ "$rc" -eq 71 ] || fail "disk: exit $rc"

# Memory: holds more and more bytes past a 100 MB cap.
run mem --mem 100M --time 30s -- python3 -I -c '
import time
b = []
while True:
    b.append(bytearray(b"x" * 10_000_000))
    time.sleep(0.1)'
want "cap=memory"; want "folder=deleted"; [ "$rc" -eq 72 ] || fail "mem: exit $rc"

# Time.
run time --time 3s -- sleep 60
want "cap=time"; [ "$rc" -eq 73 ] || fail "time: exit $rc"

# Free-disk floor far above any real disk.
run floor --floor 99999G --time 30s -- sleep 60
want "cap=disk"; grep -q "under the floor" "$base/err" || fail "floor: no message"; [ "$rc" -eq 71 ] || fail "floor: exit $rc"

# A normal command: succeeds, caches are in the folder, a read-only module cache goes too.
run ok -- bash -c '
	for v in GOCACHE GOMODCACHE GOTMPDIR TMPDIR XDG_CACHE_HOME XDG_DATA_HOME; do
		case "${!v}" in "'"$base"'/ok/"*) ;; *) echo "$v=${!v}" >&2; exit 3 ;; esac
	done
	mkdir -p "$GOMODCACHE/example.com/m@v1" && echo x >"$GOMODCACHE/example.com/m@v1/f.go"
	chmod -R a-w "$GOMODCACHE"
	echo hello'
want "status=0"; want "cap=none"; want "folder=deleted"; [ "$rc" -eq 0 ] || fail "ok: exit $rc"
printf '%s\n' "$line" | grep -Eq '^scratch-run: status=[0-9]+ cap=(none|disk|memory|time|signal) peak_disk=[0-9]+M peak_mem=[0-9]+M duration=[0-9]+s folder=(deleted|NOT-DELETED)$' || fail "format: $line"

# The command's own failure keeps its status and is not a cap.
run bad -- bash -c 'exit 7'
want "status=7"; want "cap=none"; [ "$rc" -eq 7 ] || fail "bad: exit $rc"

# A signal to the script: the group is killed, the folder deleted, cap=signal.
set +e
"$sr" --dir "$base/sig" --time 60s -- sleep 60 2>"$base/err" &
spid=$!
set -e
for _ in 1 2 3 4 5 6 7 8 9 10; do [ -d "$base/sig" ] && break; sleep 0.2; done
sleep 1
kill -TERM "$spid"
set +e; wait "$spid"; rc=$?; set -e
line=$(grep '^scratch-run: ' "$base/err" | tail -1)
name=sig; want "cap=signal"; want "folder=deleted"; [ "$rc" -eq 143 ] || fail "sig: exit $rc"
[ ! -e "$base/sig" ] || fail "sig: folder still exists"

# A folder that is not empty is refused (and left alone); --reuse takes it.
mkdir -p "$base/full" && echo keep >"$base/full/file"
set +e; "$sr" --dir "$base/full" -- true 2>"$base/err"; rc=$?; set -e
[ "$rc" -eq 2 ] && [ -f "$base/full/file" ] || fail "non-empty folder was not refused (exit $rc)"
run full --reuse -- true
want "status=0"

# --keep copies an artifact of a good run.
run keep --keep out.txt --keep-to "$base/kept" -- bash -c 'echo artifact >"$TMPDIR/../out.txt"'
[ "$(cat "$base/kept/out.txt")" = artifact ] || fail "keep: artifact missing"

# Usage errors.
for args in "--dir" "--dir $base/u --disk 12Q -- true" "--dir $base/u"; do
	set +e; # shellcheck disable=SC2086
	"$sr" $args >/dev/null 2>&1; rc=$?; set -e
	[ "$rc" -eq 2 ] || fail "usage '$args': exit $rc"
done
echo "scratch-run-test.sh: ok"
