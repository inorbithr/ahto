#!/usr/bin/env bash
# scratch-run.sh runs one command inside a scratch folder with limits the script enforces itself:
# disk, memory and time. Every scratch run on a shared host (a Linux test host, the owner's Mac)
# goes through it, so a breach cannot happen by forgetting a watcher.
#
#   scripts/scratch-run.sh --dir <folder> [--disk 1.8G] [--mem 4G] [--time 15m] \
#       [--floor 10G] [--reuse] [--mem-watch-only] [--keep <path in folder>]... \
#       [--keep-to <dir>] -- <command...>
#
# Defaults are the owner's rule: at most 1.8 GB of disk (the rule is 2 GB, the margin covers one
# watcher tick), 4 GB of memory, 15 minutes. Sizes take K, M or G (1.8G, 20M); times take s, m or h.
#
# What it does
#  - Creates <folder> and writes a marker file in it. It refuses a folder that exists and is not
#    empty; --reuse takes only a folder that carries the marker this script wrote. It refuses a
#    symlink, a path ending in . or .., /, HOME, and any ancestor of HOME or of the current folder.
#    HOME itself moves into the folder (<folder>/home), with GOCACHE, GOMODCACHE, GOPATH,
#    GOTMPDIR, TMPDIR, XDG_*_HOME, CARGO_HOME, npm and pip caches, and GOFLAGS gets -modcacherw,
#    so every cache counts against the disk cap and none of the shared ones is touched. The real
#    HOME stays in SCRATCH_REAL_HOME for a command that needs it.
#  - Disk, best effort: a watcher runs `du -sk` on the folder every 0.5 s from the start and kills
#    the command at the cap; a writer overshoots by what it writes in one tick. On Linux the
#    command also gets RLIMIT_FSIZE (`ulimit -f`) at the cap, a real bound on each single file
#    only. du misses a file that is deleted but still open, a subfolder it cannot read (chmod 000)
#    and anything written outside the folder. A size-limited tmpfs, a loop mount or a quota would
#    bound the folder for real, but they need root and are not used. It also stops the run when
#    free space on the folder's filesystem falls under --floor (default 10G).
#  - Memory: on Linux a kernel limit must hold, in this order: `systemd-run --user --scope` with
#    MemoryMax and no swap, a cgroup v2 child with memory.max (under our cgroup or its parent), `ulimit -v` (address space, weaker).
#    Each is read back (MemoryMax, memory.max, ulimit -v) and used only if the value is set. When
#    none holds the run fails with 75, unless --mem-watch-only is passed. On every system the
#    watcher also sums the resident memory (ps) of the command's process tree each tick and kills
#    at the cap; it overcounts shared pages, which errs safe. On a system that is not Linux that
#    is the only limit and a warning says so.
#    The kill cause comes from the kernel where it can: on the two cgroup paths the script reads
#    memory.events (oom_kill) of the run's cgroup after the command ends (for a systemd scope a
#    small wrapper inside the scope reads it before the scope goes) and says so on stderr
#    ("kernel memory.events oom_kill=<n>"). oom_kill > 0 gives cap=memory. Only when the count
#    cannot be read does status 137 under a kernel limit stand in for it.
#  - Time: the watcher kills at --time.
#  - Processes: at each tick it records every descendant of the command (pid and start time). At
#    the end it stops the systemd scope, empties the cgroup, kills the process group, every pid it
#    recorded (only when the start time still matches) and, on Linux, every process whose
#    environment carries this run's SCRATCH_RUN_ID, then waits until all are gone before it
#    deletes the folder. A process that left the group (setsid, a double fork) is caught that way.
#    Without a cgroup or /proc (the Mac) a process that fully detaches between two ticks may
#    escape; one that clears its environment escapes the /proc scan.
#  - At the end (exit, cap, Ctrl-C or any signal; an EXIT trap) it copies the --keep paths to
#    --keep-to if the run succeeded, then deletes the folder without following symlinks or
#    crossing filesystems and checks it is gone.
#  - It prints one summary line:
#      scratch-run: status=<n> cap=<none|disk|memory|time|signal> mem=<systemd-scope|cgroup-v2|ulimit-v|watch-only> peak_disk=<MB>M peak_mem=<MB>M duration=<s>s folder=<deleted|NOT-DELETED> procs=<gone|SURVIVING>
#
# Exit status: the command's own, unless a cap stopped it: 71 disk, 72 memory, 73 time, 74 the
# folder could not be deleted, 75 no kernel memory limit holds (Linux), 76 a --keep copy failed,
# 77 processes survived, 130 or 143 for a signal; 2 for a usage error.
#
# VMs on a sandbox host are not capped by this script: the host caps all its guests together with
# agents.dispatch.firecracker.parent_memory_mib and parent_pids (docs/agents.md, "Cap all guests
# together"), and refuses a sandbox over the cap with SANDBOX_HOST_FULL.
#
# Not its job (the caller's): bind a gateway to loopback only and turn p2p off. It starts nothing
# but the command. Stdin of the command is /dev/null. See docs/development.md, "Scratch runs".
# shellcheck disable=SC2329,SC2034,SC2016,SC2013 # functions run from traps and the background watcher
set -uo pipefail
exec 3>&2 # the summary goes here: the wait below hides the shell's own 'Killed' notices on fd 2

usage() { sed -n '2,/^# shellcheck/p' "$0" | sed '$d' | sed 's/^# \{0,1\}//' >&2; exit 2; }
# die also sets status: after the traps are set the EXIT trap exits with it, so the usage exit stays 2.
die() { echo "scratch-run.sh: $*" >&2; status=2; exit 2; }

# tokb <size> prints kilobytes: 1.8G, 20M, 512K, 100 (bytes are not accepted, use K).
tokb() {
    awk -v s="$1" 'BEGIN {
        if (match(s, /^[0-9]+(\.[0-9]+)?[KkMmGg]?[iB]*$/) == 0) exit 1
        u = s; sub(/[iB]*$/, "", u); m = 1
        c = substr(u, length(u)); if (c ~ /[KkMmGg]/) { u = substr(u, 1, length(u) - 1) }
        if (c ~ /[Kk]/) m = 1; else if (c ~ /[Mm]/) m = 1024; else if (c ~ /[Gg]/) m = 1048576; else m = 1
        printf "%d", u * m }'
}
# tosec <time> prints seconds: 90s, 15m, 1h, 30 (seconds).
tosec() {
    awk -v s="$1" 'BEGIN {
        if (match(s, /^[0-9]+[smh]?$/) == 0) exit 1
        c = substr(s, length(s)); u = s; m = 1
        if (c ~ /[smh]/) { u = substr(s, 1, length(s) - 1); m = (c == "m") ? 60 : (c == "h") ? 3600 : 1 }
        printf "%d", u * m }'
}

dir=; disk=1.8G; mem=4G; limit=15m; floor=10G; reuse=0; watchonly=0; keeps=(); keepto=
while [ $# -gt 0 ]; do
    case "$1" in
    --dir) [ $# -ge 2 ] || usage; dir=$2; shift 2 ;;
    --disk) [ $# -ge 2 ] || usage; disk=$2; shift 2 ;;
    --mem) [ $# -ge 2 ] || usage; mem=$2; shift 2 ;;
    --time) [ $# -ge 2 ] || usage; limit=$2; shift 2 ;;
    --floor) [ $# -ge 2 ] || usage; floor=$2; shift 2 ;;
    --keep) [ $# -ge 2 ] || usage; keeps+=("$2"); shift 2 ;;
    --keep-to) [ $# -ge 2 ] || usage; keepto=$2; shift 2 ;;
    --reuse) reuse=1; shift ;;
    --mem-watch-only) watchonly=1; shift ;;
    -h | --help) usage ;;
    --) shift; break ;;
    *) die "unknown argument $1 (the command goes after --)" ;;
    esac
done
[ -n "$dir" ] || die "--dir is required"
[ $# -gt 0 ] || die "no command after --"
disk_kb=$(tokb "$disk") || die "bad --disk $disk"
mem_kb=$(tokb "$mem") || die "bad --mem $mem"
floor_kb=$(tokb "$floor") || die "bad --floor $floor"
time_s=$(tosec "$limit") || die "bad --time $limit"
[ ${#keeps[@]} -eq 0 ] || [ -n "$keepto" ] || die "--keep needs --keep-to"
for k in ${keeps[@]+"${keeps[@]}"}; do
    case "$k" in "" | /* | .. | ../* | */.. | */../*) die "--keep $k: a path inside the folder, no absolute path and no .." ;; esac
done

# Resolve the folder and refuse the ones a delete must never reach.
while [ "${dir%/}" != "$dir" ] && [ -n "${dir%/}" ]; do dir=${dir%/}; done
case "$dir" in . | .. | */. | */..) die "refusing $dir: it ends in . or .." ;; esac
[ ! -L "$dir" ] || die "refusing $dir: it is a symlink"
mkdir -p "$(dirname "$dir")" || die "cannot create the parent of $dir"
dir=$(cd "$(dirname "$dir")" && printf '%s/%s' "$(pwd -P)" "$(basename "$dir")")
cwdp=$(pwd -P)
homep=$(cd "$HOME" 2>/dev/null && pwd -P) || homep=$HOME
[ "$dir" != / ] || die "refusing /"
case "$cwdp/" in "$dir"/*) die "refusing $dir: it is the current folder or an ancestor of it" ;; esac
case "$homep/" in "$dir"/*) die "refusing $dir: it is HOME or an ancestor of HOME" ;; esac
[ "$(printf '%s' "$dir" | awk -F/ '{print NF}')" -ge 4 ] || die "refusing $dir: too close to the root"
marker=.scratch-run-marker
if [ -e "$dir" ]; then
    [ -d "$dir" ] || die "$dir exists and is not a folder"
    if [ -n "$(ls -A "$dir")" ]; then
        if [ "$reuse" -eq 1 ]; then
            [ -f "$dir/$marker" ] && [ ! -L "$dir/$marker" ] || die "$dir has no $marker: --reuse takes only a folder this script made"
        else
            die "$dir exists and is not empty (--reuse takes a folder this script made)"
        fi
    fi
fi

os=$(uname -s)
start=$(date +%s)
pid=; wpid=; cg=; scope=; stopped=0; created=0; status=1; gone=; sig=
keepfail=0; memfail=0; survivors=0; memmode=watch-only; runner=(env)
runid="scratch-$$-$RANDOM$RANDOM"
state=$(mktemp -d "${TMPDIR:-/tmp}/scratch-run-state.XXXXXX") || die "no state folder"
: >"$state/cause"; : >"$state/seen"; echo 0 >"$state/peak_disk"; echo 0 >"$state/peak_mem"; : >"$state/oom"
echo "SCRATCH_RUN_ID=$runid" >"$state/idfile"

lstart_of() { ps -p "$1" -o lstart= 2>/dev/null | tr -s ' ' | sed 's/^ //;s/ $//'; }
is_live() { local s; s=$(ps -p "$1" -o stat= 2>/dev/null | tr -d ' '); [ -n "$s" ] && [ "${s#Z}" = "$s" ]; }

# snapshot prints "T <pid>" for the command, its descendants and its process group, and "R <kb>"
# for their summed resident memory.
snapshot() {
    ps -axo pid=,ppid=,pgid=,rss= | awk -v root="$pid" '
        { pp[$1] = $2; pg[$1] = $3; r[$1] = $4 }
        END { for (i in pp) { x = i; while (x in pp && x != root && x > 1) x = pp[x]
                  if (x == root || pg[i] == root) { print "T", i; s += r[i] } }
              print "R", s + 0 }'
}
# track records every process of the tree that is new (pid and start time) and sets rss.
track() {
    local out p
    out=$(snapshot)
    rss=$(printf '%s\n' "$out" | awk '$1 == "R" {print $2}'); rss=${rss:-0}
    for p in $(printf '%s\n' "$out" | awk '$1 == "T" {print $2}'); do
        grep -q "^$p"$'\t' "$state/seen" 2>/dev/null || printf '%s\t%s\n' "$p" "$(lstart_of "$p")" >>"$state/seen"
    done
}
# env_pids prints the pids whose environment carries this run's id (Linux; the Mac hides it).
env_pids() {
    [ "$os" = Linux ] || return 0
    grep -l -a -s -F -f "$state/idfile" /proc/[0-9]*/environ 2>/dev/null | sed 's#^/proc/\([0-9]*\)/environ$#\1#'
}
# killall_run stops everything of the run: scope, cgroup, group, recorded pids, environment matches.
killall_run() {
    local p ls
    if [ -n "$scope" ]; then
        systemctl --user kill --signal=KILL "$scope" >/dev/null 2>&1 || true
        systemctl --user stop "$scope" >/dev/null 2>&1 || true
    fi
    [ -z "$cg" ] || [ ! -w "$cg/cgroup.kill" ] || echo 1 >"$cg/cgroup.kill" 2>/dev/null || true
    if [ -n "$pid" ]; then
        track
        kill -KILL -- "-$pid" 2>/dev/null || true
        kill -KILL "$pid" 2>/dev/null || true
    fi
    while IFS=$'\t' read -r p ls; do
        [ -n "$p" ] || continue
        [ "$(lstart_of "$p")" = "$ls" ] && kill -KILL "$p" 2>/dev/null
    done <"$state/seen"
    for p in $(env_pids); do kill -KILL "$p" 2>/dev/null || true; done
}
# run_alive succeeds while any process of the run (group, recorded, environment, scope, cgroup) lives.
run_alive() {
    local p ls
    if [ -n "$pid" ] && ps -axo pgid=,stat= | awk -v g="$pid" '$1 == g && $2 !~ /^Z/ {f = 1} END {exit !f}'; then return 0; fi
    while IFS=$'\t' read -r p ls; do
        [ -n "$p" ] || continue
        is_live "$p" && [ "$(lstart_of "$p")" = "$ls" ] && return 0
    done <"$state/seen"
    for p in $(env_pids); do is_live "$p" && return 0; done
    [ -z "$scope" ] || ! systemctl --user is-active --quiet "$scope" 2>/dev/null || return 0
    if [ -n "$cg" ] && [ -r "$cg/cgroup.procs" ]; then
        for p in $(cat "$cg/cgroup.procs" 2>/dev/null); do is_live "$p" && return 0; done
    fi
    return 1
}

# mem_ok <bytes|infinity|max> succeeds when the value is a real limit no larger than --mem.
mem_ok() { case "$1" in "" | *[!0-9]*) return 1 ;; esac; [ "$1" -gt 0 ] && [ "$1" -le $((mem_kb * 1024)) ]; }

# oom_read records the kernel's oom_kill count for the run in $state/oom (nothing when it cannot
# be read). cgroup-v2 path: memory.events of our cgroup, which lives until the script removes it.
# systemd path: the scope's cgroup goes with its last process, so a small wrapper inside the scope
# ($state/wrap.sh, written below) reads memory.events after the command ends and before
# the scope does, into $state/oom.scope.
oom_read() {
    local f n old
    if [ -n "$cg" ]; then f=$cg/memory.events; else f=$state/oom.scope; fi
    [ -r "$f" ] || return 0
    n=$(awk '$1 == "oom_kill" {print $2 + 0; f = 1} END {if (!f) print ""}' "$f" 2>/dev/null)
    [ -n "$n" ] || n=$(awk 'NF == 1 && $1 ~ /^[0-9]+$/ {print $1}' "$f" 2>/dev/null)
    [ -n "$n" ] || return 0
    old=$(cat "$state/oom" 2>/dev/null); old=${old:-0}
    [ "$n" -lt "$old" ] || echo "$n" >"$state/oom"
}

# cg_try makes a child cgroup with memory.max at the limit, under our own cgroup or, when that one
# holds processes and so cannot hand out the memory controller, under its parent (a delegated unit
# keeps its processes in a leaf and the memory controller on the unit). Sets cg; fails if none holds.
cg_try() {
    local own b
    own=/sys/fs/cgroup$(awk -F: '$1 == "0" {print $3}' /proc/self/cgroup)
    for b in "$own" "$(dirname "$own")"; do
        case "$b" in /sys/fs/cgroup/*) ;; *) continue ;; esac
        cg=$b/scratch-run.$$
        if mkdir "$cg" 2>/dev/null && echo "${mem_kb}K" >"$cg/memory.max" 2>/dev/null && mem_ok "$(cat "$cg/memory.max" 2>/dev/null)"; then return 0; fi
        rmdir "$cg" 2>/dev/null
        cg=
    done
    return 1
}

# The watcher: runs in the background, writes the cap that fired to $state/cause, then kills.
watch() {
    local free_kb cur_disk peak_d=0 peak_m=0 rss
    while :; do
        sleep 0.5
        kill -0 "$pid" 2>/dev/null || return 0
        track
        oom_read
        [ "$rss" -le "$peak_m" ] || { peak_m=$rss; echo "$peak_m" >"$state/peak_mem"; }
        if [ "$rss" -gt "$mem_kb" ]; then echo memory >"$state/cause"; killall_run; return 0; fi
        if [ $(($(date +%s) - start)) -ge "$time_s" ]; then echo time >"$state/cause"; killall_run; return 0; fi
        cur_disk=$(du -sk "$dir" 2>/dev/null | awk '{print $1 + 0}')
        cur_disk=${cur_disk:-0}
        [ "$cur_disk" -le "$peak_d" ] || { peak_d=$cur_disk; echo "$peak_d" >"$state/peak_disk"; }
        if [ "$cur_disk" -gt "$disk_kb" ]; then echo disk >"$state/cause"; killall_run; return 0; fi
        free_kb=$(df -Pk "$dir" 2>/dev/null | awk 'NR == 2 {print $4 + 0}')
        if [ -n "$free_kb" ] && [ "$free_kb" -lt "$floor_kb" ]; then
            echo "scratch-run.sh: free disk ${free_kb}K is under the floor ${floor_kb}K" >&2
            echo disk >"$state/cause"; killall_run; return 0
        fi
    done
}

# wipe deletes the folder without following symlinks or crossing filesystems. Go's module cache
# is read-only and a folder may be chmod 000, so the folders it owns get u+rwx first (find does
# not follow links, -type d never matches one).
wipe() {
    [ -d "$dir" ] && [ ! -L "$dir" ] || return 0
    find "$dir" -xdev -type d ! -perm -u=rwx -exec chmod u+rwx {} \; 2>/dev/null
    if rm --help 2>&1 | grep -q one-file-system; then
        rm -rf --one-file-system "$dir" 2>/dev/null
    else
        find "$dir" -xdev -depth -delete 2>/dev/null
        rmdir "$dir" 2>/dev/null
    fi
    true
}

finish() {
    [ "$stopped" -eq 0 ] || return 0
    stopped=1
    trap '' INT TERM HUP
    local d i k
    [ -z "$wpid" ] || kill "$wpid" 2>/dev/null || true
    # Stop every process of the run and wait until none is left, before the folder goes.
    for i in 1 2 3 4 5 6 7 8 9 10; do
        killall_run
        [ -z "$pid" ] || { wait "$pid"; } 2>/dev/null
        run_alive || break
        sleep 0.3
    done
    [ -z "$pid" ] || { wait "$pid"; } 2>/dev/null
    [ -z "$wpid" ] || { wait "$wpid"; } 2>/dev/null
    if run_alive; then survivors=1; echo "scratch-run.sh: processes of the run survived the kill; the folder is still deleted" >&2; fi
    oom_read
    if [ "$created" -eq 1 ]; then
        d=$(du -sk "$dir" 2>/dev/null | awk '{print $1 + 0}')
        [ "${d:-0}" -le "$(cat "$state/peak_disk")" ] || echo "$d" >"$state/peak_disk"
        # A writer that finished inside one tick still broke the cap: say so.
        [ "${d:-0}" -le "$disk_kb" ] || [ -s "$state/cause" ] || echo disk >"$state/cause"
        if [ "$status" -eq 0 ] && [ ! -s "$state/cause" ] && [ ${#keeps[@]} -gt 0 ]; then
            mkdir -p "$keepto" || keepfail=1
            for k in "${keeps[@]}"; do
                cp -R "$dir/$k" "$keepto/" || { echo "scratch-run.sh: cannot keep $k" >&2; keepfail=1; }
            done
        fi
        [ -z "$cg" ] || rmdir "$cg" 2>/dev/null || true
        wipe
        if [ -e "$dir" ]; then gone=NOT-DELETED; else gone=deleted; fi
    else
        gone=deleted
    fi
}

summary() {
    local end cause pd pm code procs=gone
    end=$(date +%s)
    cause=$(cat "$state/cause" 2>/dev/null); cause=${cause:-none}
    pd=$(cat "$state/peak_disk" 2>/dev/null || echo 0); pm=$(cat "$state/peak_mem" 2>/dev/null || echo 0)
    local oom; oom=$(cat "$state/oom" 2>/dev/null)
    if [ -n "$oom" ]; then echo "scratch-run.sh: kernel memory.events oom_kill=$oom" >&3; fi
    if [ "$cause" = none ]; then
        # The kernel's own count first: oom_kill > 0 in the run's cgroup is a memory kill.
        if [ "${oom:-0}" -gt 0 ]; then cause=memory; fi
        # 153 is SIGXFSZ: the per-file RLIMIT_FSIZE of the command was hit. 137 under a kernel
        # memory limit is the out-of-memory killer.
        if [ "$os" = Linux ] && [ "$status" -eq 153 ]; then cause=disk; fi
        # Without a readable memory.events (a vanished scope) 137 under a kernel limit stands in.
        if [ "$cause" = none ] && [ -z "$oom" ] && [ "$status" -eq 137 ] && { [ "$memmode" = cgroup-v2 ] || [ "$memmode" = systemd-scope ]; }; then cause=memory; fi
    fi
    [ "$survivors" -eq 0 ] || procs=SURVIVING
    printf 'scratch-run: status=%s cap=%s mem=%s peak_disk=%sM peak_mem=%sM duration=%ss folder=%s procs=%s\n' \
        "$status" "$cause" "$memmode" "$((pd / 1024))" "$((pm / 1024))" "$((end - start))" "${gone:-deleted}" "$procs" >&3
    rm -rf "$state"
    code=$status
    [ "$keepfail" -eq 0 ] || [ "$code" -ne 0 ] || code=76
    case "$cause" in disk) code=71 ;; memory) code=72 ;; time) code=73 ;; signal) code=$((128 + ${sig:-15})) ;; esac
    [ "$survivors" -eq 0 ] || code=77
    [ "${gone:-deleted}" = deleted ] || code=74
    trap - EXIT
    exit "$code"
}
# The traps come before anything that can fail: every way out runs finish and prints the summary.
trap 'finish; summary' EXIT
trap 'sig=2; echo signal >"$state/cause"; status=130; exit 130' INT
trap 'sig=15; echo signal >"$state/cause"; status=143; exit 143' TERM HUP

mkdir -p "$dir" || die "cannot create $dir"
created=1
[ -f "$dir/$marker" ] || echo "scratch-run.sh $$ $(date +%s)" >"$dir/$marker"
mkdir -p "$dir"/{home,gocache,gomod,gopath,gotmp,tmp,xdg-cache,xdg-data,xdg-config,xdg-state,cargo,npm-cache,pip-cache}
export SCRATCH_REAL_HOME="$HOME"
export HOME="$dir/home" GOCACHE="$dir/gocache" GOMODCACHE="$dir/gomod" GOPATH="$dir/gopath" GOTMPDIR="$dir/gotmp" \
    TMPDIR="$dir/tmp" XDG_CACHE_HOME="$dir/xdg-cache" XDG_DATA_HOME="$dir/xdg-data" \
    XDG_CONFIG_HOME="$dir/xdg-config" XDG_STATE_HOME="$dir/xdg-state" CARGO_HOME="$dir/cargo" \
    npm_config_cache="$dir/npm-cache" PIP_CACHE_DIR="$dir/pip-cache" \
    GOFLAGS="${GOFLAGS:+$GOFLAGS }-modcacherw"
unset GOBIN

# Pick the memory limiter and read its limit back. Fail closed on Linux when none holds.
# SCRATCH_RUN_NO_KERNEL_LIMIT=1 (a test) makes every kernel probe fail on any system, so the
# "no kernel memory limit holds" decision (exit 75, or watch-only with --mem-watch-only) runs on the Mac too.
if [ "$os" = Linux ] || [ -n "${SCRATCH_RUN_NO_KERNEL_LIMIT:-}" ]; then
    probe="scratch-run-probe-$runid"
    v=
    # SCRATCH_RUN_NO_SYSTEMD=1 skips the user scope, so a test can reach the cgroup v2 path on a host that has both.
    if [ -z "${SCRATCH_RUN_NO_SYSTEMD:-}" ] && [ -z "${SCRATCH_RUN_NO_KERNEL_LIMIT:-}" ] && command -v systemd-run >/dev/null 2>&1 && command -v systemctl >/dev/null 2>&1; then
        v=$(systemd-run --user --scope --quiet --unit="$probe" -p "MemoryMax=${mem_kb}K" -p MemorySwapMax=0 -p OOMPolicy=continue -- \
            systemctl --user show "$probe.scope" -p MemoryMax --value 2>/dev/null)
    fi
    if mem_ok "$v"; then
        memmode=systemd-scope; scope="scratch-run-$runid.scope"
        # The wrapper runs the command as its child, then reads the scope's memory.events (oom_kill).
        # OOMPolicy=continue: by default systemd stops the whole scope (SIGTERM) after an oom kill, and the
        # wrapper would die before it reads the count; the kernel already killed the command.
        cat >"$state/wrap.sh" <<'WRAP'
oomf=$1; shift
"$@"; rc=$?
cgp=$(sed -n 's/^0:://p' /proc/self/cgroup)
awk '$1 == "oom_kill" {print $2}' "/sys/fs/cgroup$cgp/memory.events" >"$oomf" 2>/dev/null
exit $rc
WRAP
        runner=(systemd-run --user --scope --quiet --unit="scratch-run-$runid" -p "MemoryMax=${mem_kb}K" -p MemorySwapMax=0 -p OOMPolicy=continue -- sh "$state/wrap.sh" "$state/oom.scope")
    elif [ -z "${SCRATCH_RUN_NO_KERNEL_LIMIT:-}" ] && [ -f /sys/fs/cgroup/cgroup.controllers ] && cg_try; then
        echo 0 >"$cg/memory.swap.max" 2>/dev/null || true
        memmode=cgroup-v2
        runner=(sh -c 'cg=$1; shift; echo $$ >"$cg/cgroup.procs" && exec "$@"' sh "$cg")
    else
        [ -z "$cg" ] || rmdir "$cg" 2>/dev/null; cg=
        if [ -z "${SCRATCH_RUN_NO_KERNEL_LIMIT:-}" ] && (ulimit -v "$((mem_kb * 2))" 2>/dev/null && [ "$(ulimit -v)" = "$((mem_kb * 2))" ]); then
            memmode=ulimit-v
            echo "scratch-run.sh: warning: no systemd user scope and no writable cgroup v2; memory is limited by ulimit -v (address space, twice --mem) and the RSS watcher, which is weaker" >&2
        elif [ "$watchonly" -eq 1 ]; then
            memmode=watch-only
            echo "scratch-run.sh: warning: --mem-watch-only: no kernel memory limit; only the RSS watcher (polled) limits memory" >&2
        else
            echo "scratch-run.sh: no kernel memory limit holds here (systemd scope, cgroup v2, ulimit -v); pass --mem-watch-only to run with the RSS watcher alone" >&2
            status=75
            exit 75
        fi
    fi
else
    echo "scratch-run.sh: warning: not Linux; memory is limited by the RSS watcher alone (polled), no kernel limit" >&2
fi

set -m
(
    export SCRATCH_RUN_ID=$runid
    # A real per-file bound on Linux: RLIMIT_FSIZE at the disk cap (units of 1024 bytes).
    [ "$os" != Linux ] || ulimit -f "$disk_kb" 2>/dev/null || true
    [ "$memmode" != ulimit-v ] || ulimit -v "$((mem_kb * 2))" 2>/dev/null || true
    # systemd-run expands $VAR, ${VAR} and $$ in the arguments it is given; $$ is the escape for $.
    args=("$@")
    if [ "$memmode" = systemd-scope ]; then
        for i in "${!args[@]}"; do args[i]=${args[i]//\$/\$\$}; done
    fi
    exec "${runner[@]}" "${args[@]}"
) </dev/null &
pid=$!
set +m
if [ "$memmode" = systemd-scope ]; then
    # Read the limit back from the running scope; a scope without it is killed.
    ok=0
    for _ in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20; do
        v=$(systemctl --user show "$scope" -p MemoryMax --value 2>/dev/null)
        if mem_ok "$v"; then ok=1; break; fi
        kill -0 "$pid" 2>/dev/null || break
        sleep 0.1
    done
    if [ "$ok" -eq 0 ] && kill -0 "$pid" 2>/dev/null; then
        echo "scratch-run.sh: the scope $scope has no MemoryMax; stopping" >&2
        memfail=1; killall_run
    fi
fi
watch &
wpid=$!
{ wait "$pid"; status=$?; } 2>/dev/null
[ "$memfail" -eq 0 ] || status=75
exit "$status"
