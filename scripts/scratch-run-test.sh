#!/usr/bin/env bash
# scratch-run-test.sh proves scripts/scratch-run.sh with small limits and no gateway.
#  - Caps: a fast writer against a small disk cap is killed and its overshoot is measured and
#    printed; memory and time caps; the free-disk floor; a signal; a failed command keeps its status.
#  - Processes: after every kill test no process of the run is left, including a child that left
#    the process group (setsid) and, on Linux, a double-forked one.
#  - Delete safety: a symlink, a path ending in . or .., /, HOME, an ancestor of HOME or of the
#    current folder, and --reuse on a folder without the marker are refused and left alone; the
#    delete does not follow a symlink out of the folder and removes read-only and chmod 000 folders.
#  - --keep: it copies a result of a good run, refuses ../ and absolute paths, and a failed copy
#    fails the run. The summary line has its format and names the memory path that ran.
# Needs python3. About 40 s, under 400 MB written in total. Every run folder is a plain folder under
# a temporary directory; the limit on it is the one the script enforces, the test deletes the rest
# (no size-capped filesystem is used). Run by `mise run scratch:run:test` on the Mac and in CI (the
# memory path there is the Linux one the script finds; the line "mem path:" shows which).
# SCRATCH_EXPECT_MEM=<systemd-scope|cgroup-v2|ulimit-v> makes the test fail unless that path ran,
# and for the two kernel paths it asserts that the kernel, not the watcher, killed the memory test
# and that memory.events reported oom_kill >= 1. Exit 75 is proven everywhere with
# SCRATCH_RUN_NO_KERNEL_LIMIT=1 (every probe fails).
# shellcheck disable=SC2016,SC2013,SC2034,SC2012 # the commands under test are single-quoted on purpose
set -euo pipefail
cd "$(dirname "$0")/.."
command -v python3 >/dev/null || { echo "scratch-run-test.sh: python3 missing" >&2; exit 1; }
sr=$PWD/scripts/scratch-run.sh
base=$(mktemp -d "${TMPDIR:-/tmp}/scratch-run-test.XXXXXX")
base=$(cd "$base" && pwd -P)
cleanup() { chmod -R u+w "$base" 2>/dev/null || true; rm -rf "$base"; }
trap cleanup EXIT
fail() { echo "scratch-run-test.sh: $*" >&2; exit 1; }
os=$(uname -s)

# run <name> <args...>: runs the script, sets rc and line (the summary), keeps its stderr in $base/err.
run() {
    name=$1; shift
    : >"$base/pids"
    set +e
    "$sr" --dir "$base/$name" "$@" 2>"$base/err"
    rc=$?
    set -e
    line=$(grep '^scratch-run: ' "$base/err" | tail -1 || true)
    [ -n "$line" ] || fail "$name: no summary line: $(cat "$base/err")"
    [ ! -e "$base/$name" ] || fail "$name: folder still exists"
}
want() { case "$line" in *"$1"*) ;; *) fail "$name: want '$1' in: $line (stderr: $(head -c 600 "$base/err"))" ;; esac; }
# alldead: every pid the command wrote to $P is gone (a zombie counts as gone), and there was one.
alldead() {
    [ -s "$base/pids" ] || fail "$name: the command recorded no pid"
    local p s i
    for p in $(cat "$base/pids"); do
        for i in 1 2 3 4 5 6 7 8 9 10; do
            s=$(ps -p "$p" -o stat= 2>/dev/null | tr -d ' ' || true)
            [ -z "$s" ] || [ "${s#Z}" != "$s" ] && continue 2
            sleep 0.2
        done
        fail "$name: pid $p survived the run"
    done
}
peak() { printf '%s\n' "$line" | sed -n "s/.*$1=\([0-9]*\)M.*/\1/p"; }
export P="$base/pids"

# Disk: a fast writer (10 MB every 0.1 s, at most 300 MB) against a 50 MB cap. The watcher polls
# every 0.5 s; the overshoot is what the writer wrote after the cap, measured and printed.
run disk --disk 50M --time 30s -- bash -c 'echo $$ >>"$P"; for i in $(seq 1 30); do dd if=/dev/zero of="$TMPDIR/f$i" bs=1048576 count=10 2>/dev/null; sleep 0.1; done'
want "cap=disk"; want "folder=deleted"; [ "$rc" -eq 71 ] || fail "disk: exit $rc"
over=$(($(peak peak_disk) - 50))
echo "disk overshoot: ${over} MB past a 50 MB cap (writer ~100 MB/s, poll 0.5 s)"
[ "$over" -le 150 ] || fail "disk: overshoot $over MB is more than 3 ticks of the writer"
alldead
# Linux only, two parts. (1) The script applies RLIMIT_FSIZE at the disk cap on every path: the
# command prints its own limit (`ulimit -f`, in KB, and /proc/self/limits, in bytes) from inside the
# scope or cgroup. (2) A write that hits a per-file limit dies of SIGXFSZ: status 128 + 25 = 153,
# cap=disk. The limit in part 2 is set by the command itself (20 MB) and is far below the disk cap
# (200 MB), so the 0.5 s disk watcher can never fire first; with the limit equal to the cap the
# directory's own blocks push du over the cap and the watcher races SIGXFSZ (status 137 or 153).
if [ "$os" = Linux ]; then
    rm -f "$P.lim"
    run fsizeset --disk 50M --time 30s -- bash -c 'echo $$ >>"$P"; { ulimit -f; awk "/^Max file size/ {print \$4}" /proc/self/limits; } >"$P.lim"'
    [ "$(sed -n 1p "$P.lim")" = 51200 ] || fail "fsizeset: ulimit -f is '$(sed -n 1p "$P.lim")', want 51200 (KB)"
    [ "$(sed -n 2p "$P.lim")" = 52428800 ] || fail "fsizeset: /proc/self/limits has '$(sed -n 2p "$P.lim")', want 52428800"
    run fsize --disk 200M --time 30s -- bash -c 'echo $$ >>"$P"; ulimit -f 20480; exec dd if=/dev/zero of="$TMPDIR/big" bs=1048576 count=100 2>/dev/null'
    want "status=153"; want "cap=disk"; [ "$rc" -eq 71 ] || fail "fsize: exit $rc"
    [ "$(peak peak_disk)" -le 21 ] || fail "fsize: the per-file limit did not hold: $line"
fi

# Memory: allocates 300 MB in 10 MB steps with no pause, against a 100 MB cap, then writes the
# marker "reached" and sleeps. Under a kernel limit (systemd scope, cgroup v2) the kernel kills it
# inside the loop, so the marker never appears (status 137). Under ulimit -v the allocation stops
# with MemoryError, and with the watcher alone the loop ends inside a tick; both write the marker
# and the 0.5 s RSS watcher kills the sleeper. Either way the result is cap=memory and exit 72,
# with no timing race: the command cannot finish by itself.
rm -f "$P.reached"
run mem --mem 100M --time 30s -- python3 -I -c '
import os, time
open(os.environ["P"], "a").write("%d\n" % os.getpid())
b = []
try:
    for _ in range(30):
        b.append(b"x" * 10_000_000)
except MemoryError:
    pass  # keep what was allocated: the watcher must still see it
open(os.environ["P"] + ".reached", "w").write("1")
time.sleep(60)'
want "cap=memory"; want "folder=deleted"; [ "$rc" -eq 72 ] || fail "mem: exit $rc"
alldead
memrun=$(printf '%s\n' "$line" | sed -n 's/.* mem=\([a-z0-9-]*\) .*/\1/p')
echo "mem test ran under: $memrun"
echo "mem test summary: $line"
case "$memrun" in
    systemd-scope | cgroup-v2)
        [ ! -e "$P.reached" ] || fail "mem: the command got past the cap under $memrun; the kernel did not kill it"
        want "status=137" ;;
esac

# The kill cause comes from the kernel: on the two kernel paths memory.events (oom_kill) was read
# and is at least 1; on the others nothing is claimed.
case "$memrun" in
    systemd-scope | cgroup-v2)
        grep -Eq 'kernel memory.events oom_kill=[1-9][0-9]*' "$base/err" || fail "mem: no kernel oom_kill count under $memrun: $(head -c 600 "$base/err")" ;;
    *) ! grep -q 'kernel memory.events' "$base/err" || fail "mem: an oom_kill count under $memrun" ;;
esac
# A command that ends without a memory kill reports no oom_kill above 0 and no memory cap.
run nooom -- true
want "cap=none"; ! grep -Eq 'oom_kill=[1-9]' "$base/err" || fail "nooom: oom_kill reported for a quiet command"

# Exit 75: no kernel memory limit holds and --mem-watch-only is not given. SCRATCH_RUN_NO_KERNEL_LIMIT=1
# makes every probe fail on any system (the Mac too), so the decision itself runs. The command must
# not start; with --mem-watch-only the same run goes through on the watcher alone.
rm -f "$base/started"
export STARTED="$base/started"
SCRATCH_RUN_NO_KERNEL_LIMIT=1 run nolimit -- bash -c 'echo x >"$STARTED"'
[ "$rc" -eq 75 ] || fail "nolimit: exit $rc, want 75: $line"
want "status=75"; want "folder=deleted"; want "mem=watch-only"
grep -q "no kernel memory limit holds" "$base/err" || fail "nolimit: no message"
[ ! -e "$base/started" ] || fail "nolimit: the command started"
SCRATCH_RUN_NO_KERNEL_LIMIT=1 run watchonly --mem-watch-only -- bash -c 'echo x >"$STARTED"'
[ "$rc" -eq 0 ] || fail "watchonly: exit $rc: $line"
want "status=0"; want "mem=watch-only"; [ -e "$base/started" ] || fail "watchonly: the command did not run"
grep -q "warning: --mem-watch-only" "$base/err" || fail "watchonly: no warning"

# Time: a leader and a child that both sleep.
run time --time 3s -- bash -c 'echo $$ >>"$P"; sleep 60 & echo $! >>"$P"; wait'
want "cap=time"; [ "$rc" -eq 73 ] || fail "time: exit $rc"
alldead

# Free-disk floor far above any real disk.
run floor --floor 99999G --time 30s -- bash -c 'echo $$ >>"$P"; sleep 60'
want "cap=disk"; grep -q "under the floor" "$base/err" || fail "floor: no message"; [ "$rc" -eq 71 ] || fail "floor: exit $rc"
alldead

# A normal command: succeeds, HOME and the caches are in the folder, a read-only module cache goes too.
run ok -- bash -c '
    for v in HOME GOCACHE GOMODCACHE GOTMPDIR TMPDIR XDG_CACHE_HOME XDG_DATA_HOME; do
        case "${!v}" in "'"$base"'/ok/"*) ;; *) echo "$v=${!v}" >&2; exit 3 ;; esac
    done
    [ -n "$SCRATCH_REAL_HOME" ] || exit 4
    mkdir -p "$GOMODCACHE/example.com/m@v1" && echo x >"$GOMODCACHE/example.com/m@v1/f.go"
    chmod -R a-w "$GOMODCACHE"
    echo hello'
want "status=0"; want "cap=none"; want "folder=deleted"; want "procs=gone"; [ "$rc" -eq 0 ] || fail "ok: exit $rc"
printf '%s\n' "$line" | grep -Eq '^scratch-run: status=[0-9]+ cap=(none|disk|memory|time|signal) mem=(systemd-scope|cgroup-v2|ulimit-v|watch-only) peak_disk=[0-9]+M peak_mem=[0-9]+M duration=[0-9]+s folder=(deleted|NOT-DELETED) procs=(gone|SURVIVING)$' || fail "format: $line"
mempath=$(printf '%s\n' "$line" | sed -n 's/.* mem=\([a-z0-9-]*\) .*/\1/p')
echo "mem path: $mempath ($os)"
if [ "$os" = Linux ]; then
    [ "$mempath" != watch-only ] || fail "Linux ran with the watcher alone, without --mem-watch-only: $line"
else
    [ "$mempath" = watch-only ] || fail "$os: mem path $mempath"
    grep -q "warning: not Linux" "$base/err" || fail "no watch-only warning on $os"
fi
[ -z "${SCRATCH_EXPECT_MEM:-}" ] || [ "$mempath" = "$SCRATCH_EXPECT_MEM" ] || fail "expected mem path $SCRATCH_EXPECT_MEM, got $mempath"

# A dollar sign in an argument reaches the command as it is (systemd-run would expand it unescaped).
run dollar -- bash -c 'want=\$HOME\ \${X}\ \$\$\ \$\(id\); if [ "$1" = "$want" ]; then exit 0; fi; echo "got: $1" >&2; exit 9' _ '$HOME ${X} $$ $(id)'
want "status=0"

# The command's own failure keeps its status and is not a cap.
run bad -- bash -c 'exit 7'
want "status=7"; want "cap=none"; [ "$rc" -eq 7 ] || fail "bad: exit $rc"

# A signal to the script: the group and the child are killed, the folder deleted, cap=signal.
: >"$base/pids"
set +e
"$sr" --dir "$base/sig" --time 60s -- bash -c 'echo $$ >>"$P"; sleep 60 & echo $! >>"$P"; wait' 2>"$base/err" &
spid=$!
set -e
for _ in 1 2 3 4 5 6 7 8 9 10; do [ -s "$base/pids" ] && break; sleep 0.2; done
sleep 1
kill -TERM "$spid"
set +e; wait "$spid"; rc=$?; set -e
line=$(grep '^scratch-run: ' "$base/err" | tail -1)
name=sig; want "cap=signal"; want "folder=deleted"; [ "$rc" -eq 143 ] || fail "sig: exit $rc"
[ ! -e "$base/sig" ] || fail "sig: folder still exists"
alldead

# Escape: a child in its own session (setsid) must be dead after the run. The leader lives 1.5 s,
# so a tick sees the child; a second case has the leader exit at once with a plain background child.
run escape -- python3 -I -c '
import os, subprocess, time
p = subprocess.Popen(["sleep", "300"], start_new_session=True)
open(os.environ["P"], "a").write("%d\n%d\n" % (os.getpid(), p.pid))
time.sleep(1.5)'
want "status=0"; want "procs=gone"; alldead
run orphan -- bash -c 'echo $$ >>"$P"; sleep 300 & echo $! >>"$P"'
want "status=0"; alldead
if command -v setsid >/dev/null; then
    run setsid -- bash -c 'echo $$ >>"$P"; setsid sleep 300 & echo $! >>"$P"; sleep 1.5'
    want "status=0"; alldead
fi
# A double fork that leaves the tree before the first tick: found by the run id in its
# environment, which only Linux shows (/proc). The Mac relies on the tick walk (cases above).
if [ "$os" = Linux ]; then
    run dfork -- python3 -I -c '
import os, time
if os.fork() == 0:
    os.setsid()
    if os.fork() == 0:
        open(os.environ["P"], "a").write("%d\n" % os.getpid())
        os.execvp("sleep", ["sleep", "300"])
    os._exit(0)
os.wait()
time.sleep(0.3)'
    want "status=0"; alldead
else
    echo "dfork: skipped on $os (no environment scan)"
fi

# Delete safety: the folder holds a link out of it, a read-only folder and a chmod 000 one.
mkdir -p "$base/outside" && echo keep >"$base/outside/f" && chmod 555 "$base/outside"
export OUT="$base/outside"
run del -- bash -c '
    ln -s "$OUT" "$TMPDIR/dirlink"; ln -s "$OUT/f" "$TMPDIR/filelink"
    mkdir "$TMPDIR/locked" "$TMPDIR/ro"; echo x >"$TMPDIR/locked/f"; echo y >"$TMPDIR/ro/f"
    chmod 000 "$TMPDIR/locked"; chmod 555 "$TMPDIR/ro"'
want "folder=deleted"; [ "$rc" -eq 0 ] || fail "del: exit $rc: $line"
[ "$(cat "$base/outside/f")" = keep ] || fail "del: the delete reached a file outside the folder"
[ "$(ls -ld "$base/outside" | cut -c1-10)" = dr-xr-xr-x ] || fail "del: chmod followed a symlink out of the folder"
chmod 755 "$base/outside"

# Refusals: each leaves its target alone and exits 2.
refuse() { # refuse <what> <args...>
    local what=$1; shift
    set +e; "$sr" "$@" -- true >/dev/null 2>"$base/err"; local r=$?; set -e
    [ "$r" -eq 2 ] || fail "refuse $what: exit $r: $(cat "$base/err")"
}
mkdir -p "$base/real" && echo keep >"$base/real/f"
ln -s "$base/real" "$base/lnk"
refuse symlink --dir "$base/lnk"; [ -f "$base/real/f" ] || fail "symlink target touched"
mkdir -p "$base/dots/sub" && echo keep >"$base/dots/f"
refuse dotdot --dir "$base/dots/sub/.."; refuse dot --dir "$base/dots/."; refuse dotdot-end --dir "$base/dots/sub/../"
[ -f "$base/dots/f" ] || fail "dots target touched"
refuse root --dir /
mkdir -p "$base/hm/home" && echo keep >"$base/hm/home/f"
(export HOME="$base/hm/home"; refuse home --dir "$base/hm/home"; refuse home-ancestor --dir "$base/hm")
[ -f "$base/hm/home/f" ] || fail "home touched"
mkdir -p "$base/cw/sub" && echo keep >"$base/cw/f"
(cd "$base/cw/sub" && refuse cwd-ancestor --dir "$base/cw"; refuse cwd --dir "$base/cw/sub")
[ -f "$base/cw/f" ] || fail "cwd ancestor touched"
mkdir -p "$base/full" && echo keep >"$base/full/file"
refuse non-empty --dir "$base/full"
refuse reuse-no-marker --dir "$base/full" --reuse
[ -f "$base/full/file" ] || fail "unmarked folder was touched"
touch "$base/full/.scratch-run-marker"
run full --reuse -- true
want "status=0"
refuse keep-dotdot --dir "$base/k1" --keep ../x --keep-to "$base/kept"
refuse keep-abs --dir "$base/k1" --keep /etc/hosts --keep-to "$base/kept"
refuse keep-mid --dir "$base/k1" --keep a/../../x --keep-to "$base/kept"
[ ! -e "$base/k1" ] || fail "a refused --keep created the folder"

# --keep copies an artifact of a good run; a failed copy fails the run.
run keep --keep out.txt --keep-to "$base/kept" -- bash -c 'echo artifact >"$TMPDIR/../out.txt"'
[ "$(cat "$base/kept/out.txt")" = artifact ] || fail "keep: artifact missing"
run keepfail --keep missing.txt --keep-to "$base/kept2" -- true
want "status=0"; [ "$rc" -eq 76 ] || fail "keepfail: exit $rc, want 76"

# A fatal error after the traps are set (the folder cannot be created) still exits 2, as documented,
# and prints the summary. Not as root: root can write into a read-only parent.
if [ "$(id -u)" -ne 0 ]; then
    mkdir "$base/ro" && chmod 555 "$base/ro"
    set +e; "$sr" --dir "$base/ro/x" --time 5s -- true 2>"$base/err"; rc=$?; set -e
    [ "$rc" -eq 2 ] || fail "die after the traps: exit $rc, want 2: $(cat "$base/err")"
    grep -q "cannot create" "$base/err" || fail "die after the traps: wrong message"
    grep -q '^scratch-run: status=2 ' "$base/err" || fail "die after the traps: no summary with status=2"
    chmod 755 "$base/ro"
fi

# Usage errors.
for args in "--dir" "--dir $base/u --disk 12Q -- true" "--dir $base/u"; do
    set +e; # shellcheck disable=SC2086
    "$sr" $args >/dev/null 2>&1; rc=$?; set -e
    [ "$rc" -eq 2 ] || fail "usage '$args': exit $rc"
done
echo "scratch-run-test.sh: ok"
