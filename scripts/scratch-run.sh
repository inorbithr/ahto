#!/usr/bin/env bash
# scratch-run.sh runs one command inside a scratch folder with limits the script enforces itself:
# disk, memory and time. Every scratch run on a shared host (a Linux test host, the owner's Mac)
# goes through it, so a breach cannot happen by forgetting a watcher.
#
#   scripts/scratch-run.sh --dir <folder> [--disk 1.8G] [--mem 4G] [--time 15m] \
#       [--floor 10G] [--reuse] [--keep <path in folder>]... [--keep-to <dir>] -- <command...>
#
# Defaults are the owner's rule: at most 1.8 GB of disk (the rule is 2 GB, the margin covers one
# watcher tick), 4 GB of memory, 15 minutes. Sizes take K, M or G (1.8G, 20M); times take s, m or h.
#
# What it does
#  - Creates <folder> (refuses one that exists and is not empty, unless --reuse). It exports
#    GOCACHE, GOMODCACHE, GOPATH, GOTMPDIR, TMPDIR, XDG_*_HOME, CARGO_HOME, npm and pip caches into
#    it, and adds -modcacherw to GOFLAGS, so every cache counts against the disk cap and none of
#    the shared ones (~/.cache/go-build) is touched. HOME itself is not moved (git, ssh and mise
#    need it): the command must not write there.
#  - Disk: a watcher runs `du -sk` on the folder (every 2 s, every 0.5 s past half the cap) and
#    kills the command's whole process group at the cap. It also stops the run when free space on
#    the folder's filesystem falls under --floor (default 10G). The cap is a watcher bound, not a
#    quota: a writer can overshoot by what it writes in one tick.
#  - Memory: on Linux the command runs under `systemd-run --user --scope -p MemoryMax=<mem>
#    -p MemorySwapMax=0` when that works; else in a cgroup v2 child with memory.max when the
#    cgroup is writable; else under `ulimit -v` (address space, weaker: a warning is printed). On
#    every system the watcher also sums the resident memory (ps) of the command's process tree
#    each second and kills the group at the cap. It overcounts shared pages, which errs safe.
#  - Time: the watcher kills the group at --time.
#  - Kills are of the process group (and its descendants by parent id), never by name pattern.
#  - At the end (exit, cap, Ctrl-C or any signal) it kills the group, waits, copies the --keep
#    paths to --keep-to if the run succeeded, runs `chmod -R u+w` on the folder (Go's module cache
#    is read-only), deletes it and checks it is gone.
#  - It prints one summary line:
#      scratch-run: status=<n> cap=<none|disk|memory|time|signal> peak_disk=<MB>M peak_mem=<MB>M duration=<s>s folder=deleted
#
# Exit status: the command's own, unless a cap stopped it: 71 disk, 72 memory, 73 time, 74 the
# folder could not be deleted, 130 or 143 for a signal; 2 for a usage error.
#
# Not its job (the caller's): bind a gateway to loopback only and turn p2p off. It starts nothing
# but the command. Stdin of the command is /dev/null. See docs/development.md, "Scratch runs".
set -uo pipefail
exec 3>&2 # the summary goes here: the wait below hides the shell's own 'Killed' notices on fd 2

usage() { sed -n '2,/^set -uo/p' "$0" | sed '$d' | sed 's/^# \{0,1\}//' >&2; exit 2; }
die() { echo "scratch-run.sh: $*" >&2; exit 2; }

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

dir=; disk=1.8G; mem=4G; limit=15m; floor=10G; reuse=0; keeps=(); keepto=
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

# Resolve the folder and refuse the ones a delete must never reach.
mkdir -p "$(dirname "$dir")" || die "cannot create the parent of $dir"
dir=$(cd "$(dirname "$dir")" && printf '%s/%s' "$(pwd -P)" "$(basename "$dir")")
case "$dir" in / | "$HOME" | "$(pwd -P)" | "$(dirname "$(pwd -P)")") die "refusing $dir" ;; esac
[ "$(printf '%s' "$dir" | awk -F/ '{print NF}')" -ge 4 ] || die "refusing $dir: too close to the root"
if [ -e "$dir" ]; then
	[ -d "$dir" ] || die "$dir exists and is not a folder"
	[ "$reuse" -eq 1 ] || [ -z "$(ls -A "$dir")" ] || die "$dir exists and is not empty (--reuse to use it; it is deleted at the end)"
fi
mkdir -p "$dir" || die "cannot create $dir"
state=$(mktemp -d "${TMPDIR:-/tmp}/scratch-run-state.XXXXXX") || die "no state folder"

mkdir -p "$dir"/{gocache,gomod,gopath,gotmp,tmp,xdg-cache,xdg-data,xdg-config,xdg-state,cargo,npm-cache,pip-cache}
export GOCACHE="$dir/gocache" GOMODCACHE="$dir/gomod" GOPATH="$dir/gopath" GOTMPDIR="$dir/gotmp" \
	TMPDIR="$dir/tmp" XDG_CACHE_HOME="$dir/xdg-cache" XDG_DATA_HOME="$dir/xdg-data" \
	XDG_CONFIG_HOME="$dir/xdg-config" XDG_STATE_HOME="$dir/xdg-state" CARGO_HOME="$dir/cargo" \
	npm_config_cache="$dir/npm-cache" PIP_CACHE_DIR="$dir/pip-cache" \
	GOFLAGS="${GOFLAGS:+$GOFLAGS }-modcacherw"
unset GOBIN

start=$(date +%s)
pid=; wpid=; cg=; stopped=0
: >"$state/cause"; echo 0 >"$state/peak_disk"; echo 0 >"$state/peak_mem"

# killtree kills the group of the command and every descendant by parent id (a child that left
# the group). Never by name.
killtree() {
	[ -n "$pid" ] || return 0
	local ids
	ids=$(ps -axo pid=,ppid= | awk -v root="$pid" '
		{ p[$1] = $2 } END { for (i in p) { x = i; while (x in p && x != root && x != 0) x = p[x]; if (x == root) print i } }')
	kill -KILL -- "-$pid" 2>/dev/null || true
	for i in $ids; do kill -KILL "$i" 2>/dev/null || true; done
	kill -KILL "$pid" 2>/dev/null || true
	[ -z "$cg" ] || [ ! -w "$cg/cgroup.kill" ] || echo 1 >"$cg/cgroup.kill" 2>/dev/null || true
}

# The watcher: runs in the background, writes the cap that fired to $state/cause, then kills.
watch() {
	local tick=0 free_kb rss cur_disk=0 peak_d=0 peak_m=0
	while :; do
		sleep 0.5
		tick=$((tick + 1))
		kill -0 "$pid" 2>/dev/null || return 0
		if [ $((tick % 2)) -eq 0 ]; then
			rss=$(ps -axo pid=,ppid=,pgid=,rss= | awk -v root="$pid" '
				{ pp[$1] = $2; pg[$1] = $3; r[$1] = $4 }
				END { for (i in pp) { x = i; while (x in pp && x != root && x != 0) x = pp[x]
					if (x == root || pg[i] == root) s += r[i] } print s + 0 }')
			[ "$rss" -le "$peak_m" ] || { peak_m=$rss; echo "$peak_m" >"$state/peak_mem"; }
			if [ "$rss" -gt "$mem_kb" ]; then echo memory >"$state/cause"; killtree; return 0; fi
			if [ $(($(date +%s) - start)) -ge "$time_s" ]; then echo time >"$state/cause"; killtree; return 0; fi
		fi
		if [ $((tick % 4)) -eq 0 ] || [ "$cur_disk" -gt $((disk_kb / 2)) ]; then
			cur_disk=$(du -sk "$dir" 2>/dev/null | awk '{print $1 + 0}')
			cur_disk=${cur_disk:-0}
			[ "$cur_disk" -le "$peak_d" ] || { peak_d=$cur_disk; echo "$peak_d" >"$state/peak_disk"; }
			if [ "$cur_disk" -gt "$disk_kb" ]; then echo disk >"$state/cause"; killtree; return 0; fi
			free_kb=$(df -Pk "$dir" 2>/dev/null | awk 'NR == 2 {print $4 + 0}')
			if [ -n "$free_kb" ] && [ "$free_kb" -lt "$floor_kb" ]; then
				echo "scratch-run.sh: free disk ${free_kb}K is under the floor ${floor_kb}K" >&2
				echo disk >"$state/cause"; killtree; return 0
			fi
		fi
	done
}

finish() {
	[ "$stopped" -eq 0 ] || return 0
	stopped=1
	trap '' INT TERM HUP
	[ -z "$wpid" ] || kill "$wpid" 2>/dev/null || true
	killtree
	[ -z "$pid" ] || { wait "$pid"; } 2>/dev/null
	[ -z "$wpid" ] || { wait "$wpid"; } 2>/dev/null
	local d
	d=$(du -sk "$dir" 2>/dev/null | awk '{print $1 + 0}')
	[ "${d:-0}" -le "$(cat "$state/peak_disk")" ] || echo "$d" >"$state/peak_disk"
	if [ "${status:-1}" -eq 0 ] && [ ! -s "$state/cause" ] && [ ${#keeps[@]} -gt 0 ]; then
		mkdir -p "$keepto"
		for k in "${keeps[@]}"; do cp -R "$dir/$k" "$keepto/" || echo "scratch-run.sh: cannot keep $k" >&2; done
	fi
	[ -z "$cg" ] || rmdir "$cg" 2>/dev/null || true
	chmod -R u+w "$dir" 2>/dev/null || true
	rm -rf "$dir" 2>/dev/null || { chmod -R u+w "$dir" 2>/dev/null; rm -rf "$dir"; }
	if [ -e "$dir" ]; then gone=NOT-DELETED; else gone=deleted; fi
}
sig=

summary() {
	local end cause pd pm code
	end=$(date +%s)
	cause=$(cat "$state/cause" 2>/dev/null); cause=${cause:-none}
	[ -n "$cause" ] || cause=none
	pd=$(cat "$state/peak_disk" 2>/dev/null || echo 0); pm=$(cat "$state/peak_mem" 2>/dev/null || echo 0)
	[ "$cause" != none ] || [ "${status:-0}" -ne 137 ] || [ "$memmode" != cgroup ] || cause=memory
	printf 'scratch-run: status=%s cap=%s peak_disk=%sM peak_mem=%sM duration=%ss folder=%s\n' \
		"${status:-1}" "$cause" "$((pd / 1024))" "$((pm / 1024))" "$((end - start))" "${gone:-deleted}" >&3
	rm -rf "$state"
	code=${status:-1}
	case "$cause" in disk) code=71 ;; memory) code=72 ;; time) code=73 ;; signal) code=$((128 + ${sig:-15})) ;; esac
	[ "${gone:-deleted}" = deleted ] || code=74
	exit "$code"
}
trap 'sig=2; echo signal >"$state/cause"; status=130; finish; summary' INT
trap 'sig=15; echo signal >"$state/cause"; status=143; finish; summary' TERM HUP

# Pick the memory limiter.
memmode=watch; runner=()
if [ "$(uname -s)" = Linux ]; then
	if command -v systemd-run >/dev/null && systemd-run --user --scope --quiet -p MemoryMax=1G true >/dev/null 2>&1; then
		memmode=systemd; runner=(systemd-run --user --scope --quiet -p "MemoryMax=${mem_kb}K" -p MemorySwapMax=0 --)
	elif [ -f /sys/fs/cgroup/cgroup.controllers ]; then
		base=/sys/fs/cgroup$(awk -F: '$1 == "0" {print $3}' /proc/self/cgroup)
		if cg=$base/scratch-run.$$ && mkdir "$cg" 2>/dev/null && echo "${mem_kb}K" >"$cg/memory.max" 2>/dev/null; then
			echo 0 >"$cg/memory.swap.max" 2>/dev/null || true
			memmode=cgroup
			runner=(sh -c 'cg=$1; shift; echo $$ >"$cg/cgroup.procs" && exec "$@"' sh "$cg")
		else
			[ -z "$cg" ] || rmdir "$cg" 2>/dev/null; cg=
			memmode='ulimit'
			echo "scratch-run.sh: warning: no systemd user scope and no writable cgroup v2; memory is limited by ulimit -v (address space) and the RSS watcher, which is weaker" >&2
		fi
	fi
fi

set -m
(
	[ "$memmode" != ulimit ] || ulimit -v "$((mem_kb * 2))" 2>/dev/null || true
	exec "${runner[@]}" "$@"
) </dev/null &
pid=$!
set +m
watch &
wpid=$!
status=0
{ wait "$pid"; status=$?; } 2>/dev/null
finish
summary
