#!/usr/bin/env bash
# health-probe.sh applies the alert rules of #1418 to a gateway's /healthz, /readyz and
# /healthz?verbose, so a failing search index, warm-up or spill cap is noticed in minutes, not
# when a person sees an error in the UI (the demo failed 155 index builds in two hours on
# 2026-12-09, #1410, with nothing outside the process able to see it). ahto-health-probe.timer
# runs it every 5 minutes and ahto-failed@ (scripts/unit-failed.sh) alerts when it exits
# non-zero; an outside monitor can run it against the public URL the same way.
#   health-probe.sh [base-url]        default http://127.0.0.1:8080 (AHTO_PROBE_URL)
# The URL may be a listen address: no host, 0.0.0.0 or [::] (":8080", "0.0.0.0:8080",
# "[::]:8080", with or without http://) probe 127.0.0.1 or [::1]. A unix socket listen value
# ("unix:/run/ahto.sock", "unix:///run/ahto.sock" or a bare "/run/ahto.sock") is probed on the
# socket itself with curl --unix-socket (it is never skipped, so a dead socket still alerts).
# The rules, each one line "health-probe: <reason>" on stderr and exit 1:
#   1. /healthz or /readyz not 200 twice, AHTO_PROBE_RECHECK seconds apart (default 60). A
#      gateway that is still starting is not failing: `ahto serve` keeps its port closed while
#      the heads of every repository load (--warm-wait, 2 minutes by default), and a gateway
#      that opens the port at once answers 503 whose backends list has an error that starts with "loading:" (#1424)
#      until they are loaded. Both, a refused or hung connection and that 503, are retried
#      every AHTO_PROBE_POLL seconds (default 5) until AHTO_PROBE_STARTUP seconds of wall
#      time have passed since the probe began (default 150: the warm-wait plus 30 s for the
#      process to start), whatever the number of polls, and only then fail. Every request has
#      a limit of AHTO_PROBE_MAXTIME seconds (default 10), so a blackholed host cannot hold
#      the probe past the unit's 5 minutes. Any other 503 is never forgiven: it is an answer,
#      a backend that is not ready, and the body names it;
#   2. a build in index_builds with 2 or more consecutive failures, or with failures and no
#      success for 15 minutes (kind and repository name only, never an error text);
#   3. spill_cap_hits_last_hour of 3 or more, or 1 with a build that is failing now.
# A warning (exit 0, "health-probe: warning: ..." on stderr): the start time changed twice in
# the last hour, or restarts_recent is 3 or more. The start times are kept in
# $AHTO_PROBE_STATE (default $STATE_DIRECTORY/starts, else none: only restarts_recent then).
# An older gateway with none of the new fields passes rules 2 and 3. curl and jq are needed.
# Proved by scripts/health-probe-test.sh.
set -uo pipefail

base=${1:-${AHTO_PROBE_URL:-http://127.0.0.1:8080}}
# A unix socket is probed with curl --unix-socket; the URL then only carries the path.
via=()
if [[ $base =~ ^(unix:(//)?)?(/.*)$ ]]; then
	via=(--unix-socket "${BASH_REMATCH[3]}")
	base=http://localhost
fi
base=${base%/}
[[ $base == *://* ]] || base=http://$base
# A listen address that binds every interface is probed on loopback.
base=$(sed -E 's#^([a-z]+://)\[::\]#\1[::1]#; s#^([a-z]+://)0\.0\.0\.0#\1127.0.0.1#; s#^([a-z]+://):#\1127.0.0.1:#' <<<"$base")
recheck=${AHTO_PROBE_RECHECK:-60}
startup=${AHTO_PROBE_STARTUP:-150}
poll=${AHTO_PROBE_POLL:-5}
maxtime=${AHTO_PROBE_MAXTIME:-10}
state=${AHTO_PROBE_STATE:-${STATE_DIRECTORY:+$STATE_DIRECTORY/starts}}
fail() { echo "health-probe: $*" >&2; exit 1; }
command -v curl >/dev/null 2>&1 || fail "curl is required"
# jq reads the readyz backend errors (the "loading:" 503 of a gateway that is starting, #1424):
# without it that 503 cannot be told from a failure, so the probe stops here.
command -v jq >/dev/null 2>&1 || fail "jq is required (apt-get install jq)"

# fetch <path> sets code and body (the first line, at most 200 bytes). curl prints 000 itself
# when nothing answers; the fallback is for a curl that prints nothing.
fetch() {
	local out
	out=$(curl -sS ${via[@]+"${via[@]}"} --max-time "$maxtime" -w '\n%{http_code}' "$base/$1" 2>/dev/null)
	code=${out##*$'\n'}
	[[ $code =~ ^[0-9]{3}$ ]] || code=000
	body=${out%$'\n'*}
	# The 503 of a gateway that is loading its heads lists its backends as JSON, one of them with
	# an error that starts with "loading:" (what /readyz answers, #1424). Read it before the
	# body is cut.
	loading=
	[[ $code == 503 ]] && jq -e '[.backends[]? | (.error // "") | startswith("loading:")] | any' <<<"$body" >/dev/null 2>&1 && loading=1
	body=${body:0:200}
}
# starting: nothing answers yet, or the gateway says it is loading its heads (#1424).
starting() { [[ $code == 000 ]] || { [[ -n $loading ]]; }; }
t0=$SECONDS
for p in healthz readyz; do
	fetch "$p"
	# Starting: the heads are loading (see rule 1). The wait is wall time, not a count of polls.
	while starting && ((SECONDS - t0 < startup)); do
		sleep "$poll"
		fetch "$p"
	done
	if [[ $code != 200 ]]; then
		sleep "$recheck"
		fetch "$p"
		[[ $code == 200 ]] || fail "/$p answered $code twice"
	fi
done

v=$(curl -fsS ${via[@]+"${via[@]}"} --max-time "$maxtime" "$base/healthz?verbose" 2>/dev/null) || fail "/healthz?verbose did not answer"
jq -e . >/dev/null 2>&1 <<<"$v" || fail "/healthz?verbose did not answer JSON"

# A build is failing now when its last run failed (consecutive_failures > 0); it is stuck when
# no run worked for 15 minutes (never worked, or last_ok is older than that).
bad=$(jq -r '[.index_builds[]? | select(.consecutive_failures >= 2
	or (.consecutive_failures > 0 and (.last_ok == "" or (now - (.last_ok | fromdateiso8601)) >= 900)))
	| "\(.kind)\(if .name != "" and .name != null then " " + .name else "" end) (\(.consecutive_failures) in a row, \(.last_outcome))"] | join(", ")' <<<"$v")
[[ -z $bad ]] || fail "builds failing: $bad"

hits=$(jq -r '.spill_cap_hits_last_hour // 0' <<<"$v")
failing=$(jq -r '[.index_builds[]? | select(.consecutive_failures > 0)] | length' <<<"$v")
((hits < 3)) || fail "the spill cap was hit $hits times in the last hour"
((hits == 0 || failing == 0)) || fail "the spill cap was hit $hits time(s) in the last hour and $failing build(s) are failing"

# Warnings: a restart loop shows as restarts_recent, or as a start time that keeps changing.
warn=
[[ $(jq -r '.restarts_recent // 0' <<<"$v") -lt 3 ]] || warn="restarts_recent is $(jq -r .restarts_recent <<<"$v")"
if [[ -n $state ]]; then
	now=$(date -u +%s)
	started=$(jq -r '.started_at // ""' <<<"$v")
	{ cat "$state" 2>/dev/null; echo "$now $started"; } | awk -v now="$now" '$1 > now - 3600 && !seen[$2]++ && $2 != ""' >"$state.new" 2>/dev/null \
		&& mv "$state.new" "$state" 2>/dev/null
	n=$(wc -l <"$state" 2>/dev/null | tr -d ' ')
	((${n:-0} < 3)) || warn="${warn:+$warn; }the start time changed $((n - 1)) times in the last hour"
fi
[[ -z $warn ]] || echo "health-probe: warning: $warn" >&2
echo "health-probe: ok"
