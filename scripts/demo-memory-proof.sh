#!/usr/bin/env bash
# demo-memory-proof.sh proves that the eight demo repositories start and run under 4 GiB
# (issue #1209, atlas/studies/0007-demo-server.md). It works on a COPY of the demo, never on the
# demo: a scratch lake of its own, its own XDG_DATA_HOME, a free loopback port. Opt-in (about an
# hour with a fresh crawl, minutes with SEED); not part of `go test` or `mise run ci`.
# Run by `mise run demo:memory:proof`, on a Linux box with systemd (nevio-server), not the Mac.
#
#   1. Build the copy: crawl the repositories into a scratch lake (outside the limit), or copy
#      SEED, a lake of an earlier run. A crawl of all eight is about 10 GB of download.
#   2. Start `ahto serve` on that lake in a transient user scope with MemoryMax=$MEM_MAX and
#      no swap (systemd-run --user --scope), the way the demo's unit limits it.
#   3. Wait for /readyz (scripts/wait-ready.sh), then until every repository has its search
#      index ("warm"), sampling the scope's memory.stat every SAMPLE seconds.
#   4. Read for READ_MINUTES: per round a search, a SQL query and an MCP tool call.
#   5. Fail when the gateway died or was OOM-killed (memory.events oom_kill), a check failed,
#      the sync of the repositories never finished, or the DuckDB spill passed SPILL_MAX_GB.
#      Print the table: peak anon, peak shmem, peak memory.current, oom kills, time to ready,
#      time to warm, checks run.
#
# Settings (environment):
#   REPOS         the crawl URLs, space separated (default the demo's eight, below). Drop one by
#                 setting this without it; the list is the demo's, kept in the study.
#   SEED          a lake directory to copy instead of crawling (cp --reflink=auto)
#   SAVE_SEED     after the crawl, move the lake there (a later run passes it as SEED)
#   MEM_MAX       the cgroup limit (default 4G); MemorySwapMax is 0
#   READ_MINUTES  minutes of reads after warm (default 20)
#   WARM_TIMEOUT  seconds to wait for every search index (default 1800)
#   SEARCHES      the search texts, separated by ; (default one or more hits in the demo's eight)
#   SAMPLE        seconds between samples (default 5)
#   SPILL_MAX_GB  fail when the lake's tmp (the DuckDB spill) passes this (default 4)
#   AHTO          the binary; default: built into the scratch dir with -o (never installed)
#   WORK          the scratch dir (default ~/scratch/demo-memproof-<pid>); removed at the end
#                 unless KEEP=1
#   Not set here, on purpose: GOMEMLIMIT and the lake limits. The gateway sets them from the
#   cgroup (setGoMemoryLimit); the settings in effect are printed. Set GOMEMLIMIT,
#   AHTO_LAKE_LIMITS_QUERY_MEMORY or AHTO_LAKE_LIMITS_SEARCH_MEMORY to try others.
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
REPOS=${REPOS:-"https://github.com/torvalds/linux https://github.com/golang/go https://github.com/rust-lang/rust https://github.com/nodejs/node https://github.com/php/php-src https://github.com/ethereum/go-ethereum https://github.com/kstevica/captain-claw https://github.com/inorbithr/ahto"}
MEM_MAX=${MEM_MAX:-4G}
READ_MINUTES=${READ_MINUTES:-20}
WARM_TIMEOUT=${WARM_TIMEOUT:-1800}
SAMPLE=${SAMPLE:-5}
SPILL_MAX_GB=${SPILL_MAX_GB:-4}
WORK=${WORK:-$HOME/scratch/demo-memproof-$$}
KEEP=${KEEP:-0}

say() { printf 'memproof: %s\n' "$*" >&2; }
die() { say "FAIL: $*"; exit 1; }
[[ $(uname -s) == Linux ]] || die "needs Linux with systemd (run it on nevio-server)"
command -v systemd-run >/dev/null || die "systemd-run not found"
command -v jq >/dev/null || die "jq not found"

mkdir -p "$WORK"
export XDG_DATA_HOME=$WORK/xdg XDG_CONFIG_HOME=$WORK/xdgc XDG_CACHE_HOME=$WORK/xdgk
export GIT_CONFIG_GLOBAL=/dev/null GIT_TERMINAL_PROMPT=0
mkdir -p "$XDG_DATA_HOME" "$XDG_CONFIG_HOME" "$XDG_CACHE_HOME"
lake=$WORK/lake
unit=ahto-memproof-$$
srv="" cg=""
cleanup() {
	rc=$?
	[[ -n $srv ]] && { kill "$srv" 2>/dev/null || true; wait "$srv" 2>/dev/null || true; }
	systemctl --user stop "$unit.scope" 2>/dev/null || true
	[[ -n ${crawl_pid:-} ]] && { kill "$crawl_pid" 2>/dev/null || true; wait "$crawl_pid" 2>/dev/null || true; }
	if [[ $KEEP != 1 ]]; then rm -rf "$WORK"; else say "kept $WORK"; fi
	exit $rc
}
trap cleanup EXIT

port() { python3 -I -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1])'; }

A=${AHTO:-}
if [[ -z $A ]]; then
	say "building the binary into the scratch dir"
	A=$WORK/ahto
	(cd "$root" && CGO_ENABLED=1 mise exec -- go build -tags duckdb_arrow -trimpath -o "$A" ./entrypoint)
fi

# 1. the copy
if [[ -n ${SEED:-} ]]; then
	say "copying the seed lake"
	cp -a --reflink=auto "$SEED" "$lake"
else
	say "crawling $(wc -w <<<"$REPOS") repositories (multi-GB download; GIT blobs full, no filter: the lake needs them)"
	t0=$SECONDS
	# shellcheck disable=SC2086
	"$A" --lake "$lake" --log-level warn crawl --sync-every 720h $REPOS
	say "crawl done in $((SECONDS - t0)) s, lake $(du -sh "$lake" | cut -f1)"
	[[ -n ${SAVE_SEED:-} ]] && { cp -a --reflink=auto "$lake" "$SAVE_SEED"; say "seed saved"; }
fi

# 2. serve under the limit
p=$(port)
base=http://127.0.0.1:$p
cfg=$WORK/ahto.yaml
cat >"$cfg" <<EOF
log: {format: json}
lake: {dir: $lake}
protocol: {listen: "127.0.0.1:$p"}
EOF
say "starting the gateway in a scope with MemoryMax=$MEM_MAX, no swap, on $base"
t_start=$(date +%s.%N)
systemd-run --user --scope --quiet --unit="$unit" -p MemoryMax="$MEM_MAX" -p MemorySwapMax=0 \
	"$A" --config "$cfg" --log-level info serve --no-ui --otlp-listen off >"$WORK/serve.log" 2>&1 &
srv=$!
for _ in $(seq 100); do
	cgp=$(cut -d: -f3 "/proc/$srv/cgroup" 2>/dev/null || true)
	[[ $cgp == *"$unit.scope" ]] && break
	sleep 0.1
done
cg=/sys/fs/cgroup$cgp
[[ -r $cg/memory.max ]] || die "no cgroup for the scope ($cgp)"
[[ $(cat "$cg/memory.max") == "$(numfmt --from=iec "$MEM_MAX")" ]] || die "memory.max is $(cat "$cg/memory.max"), not $MEM_MAX"
say "settings in effect: $(grep -m1 -o 'go_memory_limit[^}]*' "$WORK/serve.log" | head -1 || true)"

# Samples: peaks of anon, shmem and memory.current, the spill size, the last oom_kill count.
peak_anon=0 peak_shmem=0 peak_cur=0 peak_spill=0 oom=0
sample() {
	[[ -r $cg/memory.stat ]] || return 0
	local a s c sp
	a=$(awk '$1=="anon"{print $2}' "$cg/memory.stat" 2>/dev/null) || return 0
	s=$(awk '$1=="shmem"{print $2}' "$cg/memory.stat" 2>/dev/null) || return 0
	c=$(cat "$cg/memory.current" 2>/dev/null) || return 0
	oom=$(awk '$1=="oom_kill"{print $2}' "$cg/memory.events" 2>/dev/null || echo "$oom")
	sp=$(du -sb "$lake/tmp" 2>/dev/null | cut -f1 || echo 0)
	((a > peak_anon)) && peak_anon=$a
	((s > peak_shmem)) && peak_shmem=$s
	((c > peak_cur)) && peak_cur=$c
	((${sp:-0} > peak_spill)) && peak_spill=${sp:-0}
	return 0
}
alive() { kill -0 "$srv" 2>/dev/null || die "the gateway died (oom_kill=$oom); tail of its log: $(tail -n 5 "$WORK/serve.log" | cut -c1-300)"; }
check_spill() { ((peak_spill <= SPILL_MAX_GB * 1073741824)) || die "DuckDB spill reached $((peak_spill >> 20)) MiB, over $SPILL_MAX_GB GB"; }
mib() { echo $(($1 >> 20)); }

# 3. ready, then warm
ready=0
while ((ready == 0)); do
	sample; alive
	if [[ $(curl -s -o /dev/null -w '%{http_code}' --max-time 2 "$base/readyz" || true) == 200 ]]; then ready=1; else sleep "$SAMPLE"; fi
	(($(date +%s) - ${t_start%.*} > 600)) && [[ $ready == 0 ]] && die "not ready after 600 s"
done
t_ready=$(date +%s.%N)
say "ready after $(awk -v a="$t_start" -v b="$t_ready" 'BEGIN{printf "%.1f", b-a}') s"

n_repos=$(wc -w <<<"$REPOS")
repos_json=$(curl -fsS "$base/v1/source/repositories")
got=$(jq '[.repositories // . | .[]?] | length' <<<"$repos_json")
((got >= n_repos)) || die "the gateway lists $got repositories, expected $n_repos"
# Warm is done when every repository has logged "source: search index built".
warm_done() {
	local n
	n=$(grep -c 'source: search index built' "$WORK/serve.log" || true)
	[[ $n -ge $got ]]
}
tw=$SECONDS
until warm_done; do
	sample; alive; check_spill
	((SECONDS - tw > WARM_TIMEOUT)) && die "warm-up did not finish in $WARM_TIMEOUT s"
	sleep "$SAMPLE"
done
t_warm=$(date +%s.%N)
say "warm after $(awk -v a="$t_start" -v b="$t_warm" 'BEGIN{printf "%.0f", b-a}') s; peak anon so far $(mib "$peak_anon") MiB"

# 4. reads
mcp() { # mcp <tool> <json args> prints the text of the result, fails on an error result
	local sid body
	sid=$(curl -fsS -D - -o /dev/null -X POST "$base/mcp" -H 'content-type: application/json' -H 'accept: application/json, text/event-stream' \
		-d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"memproof","version":"1"}}}' |
		tr -d '\r' | awk -F': ' 'tolower($1)=="mcp-session-id"{print $2}')
	sid_h=(); [[ -n $sid ]] && sid_h=(-H "mcp-session-id: $sid")
	curl -fsS -o /dev/null -X POST "$base/mcp" -H 'content-type: application/json' -H 'accept: application/json, text/event-stream' "${sid_h[@]}" \
		-d '{"jsonrpc":"2.0","method":"notifications/initialized"}' || true
	body=$(curl -fsS --max-time 120 -X POST "$base/mcp" -H 'content-type: application/json' -H 'accept: application/json, text/event-stream' "${sid_h[@]}" \
		-d "$(jq -nc --arg t "$1" --argjson a "$2" '{jsonrpc:"2.0",id:2,method:"tools/call",params:{name:$t,arguments:$a}}')" | sed -n 's/^data: //p;/^{/p' | tail -n1)
	jq -e '.result and (.result.isError != true)' <<<"$body" >/dev/null || die "mcp $1 failed: $(cut -c1-300 <<<"$body")"
}
IFS=';' read -ra searches <<<"${SEARCHES:-func main;ListenAndServe;struct file_operations;impl Iterator;PHP_FUNCTION;EventEmitter;func NewBlockChain;Engine}"
checks=0
end=$((SECONDS + READ_MINUTES * 60))
round=0
while ((SECONDS < end)); do
	q=${searches[$((round % ${#searches[@]}))]}
	hits=$(curl -fsS --max-time 120 -G "$base/v1/source/search" --data-urlencode "text=$q" --data-urlencode limit=3 | jq '[.groups[]?.hits[]?] | length') || die "search '$q' failed"
	((hits > 0)) || die "search '$q' found nothing"
	mcp source_run_query '{"sql":"SELECT author_name, count(*) AS commits FROM commits GROUP BY 1 ORDER BY 2 DESC LIMIT 20","timeout":"60s"}'
	mcp source_search "$(jq -nc --arg t "$q" '{text:$t,limit:3}')"
	mcp source_list_repositories '{}'
	checks=$((checks + 4)); round=$((round + 1))
	for _ in 1 2 3 4 5 6; do sample; alive; check_spill; sleep "$SAMPLE"; done
done
sample
alive
((oom == 0)) || die "oom_kill=$oom"
mem_events=$(tr '\n' ' ' <"$cg/memory.events")

# 5. the report
cat <<EOF

memproof result (limit $MEM_MAX, no swap, $n_repos repositories, $READ_MINUTES min of reads)
| measure | value |
|---|---|
| time to ready | $(awk -v a="$t_start" -v b="$t_ready" 'BEGIN{printf "%.1f s", b-a}') |
| time to warm (every search index) | $(awk -v a="$t_start" -v b="$t_warm" 'BEGIN{printf "%.0f s", b-a}') |
| peak anon | $(mib "$peak_anon") MiB |
| peak shmem | $(mib "$peak_shmem") MiB |
| peak memory.current (page cache included) | $(mib "$peak_cur") MiB |
| peak DuckDB spill on disk | $(mib "$peak_spill") MiB |
| oom kills | $oom |
| checks passed | $checks |
| memory.events | $mem_events |
EOF
say "PASS"
