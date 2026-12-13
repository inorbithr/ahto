#!/usr/bin/env bash
# sh-compare.sh checks that two names serve the same site (RFC 0055 step (b), the deployment
# answers under ahto.dev and ahto.sh): it fetches the same paths from both bases and fails unless
# every path has the same HTTP status and the same bytes, a 2xx answer, and a body that is not empty.
#   sh-compare.sh <base-a> <base-b> [path ...]
# A base is a host name or an https URL (the URL rules are scripts/probe-lib.sh's probe_url: https
# only, plain http on loopback for the tests, no userinfo, no option-shaped value). Paths default to
# the site and the demo: / /docs /api/healthz /api/openapi.json /install.sh /llms.txt. Run it for the
# site (ahto.dev against ahto.sh) and again for the demo (demo.ahto.dev against demo.ahto.sh).
# Nothing is followed: a redirect on either name is a difference, because RFC 0055 serves these
# paths on the old name for good. Healthy: exit 0 and one "sh-compare: ok" line. Any difference:
# exit 1 with one "sh-compare: <reason>" line each. A path whose body differs on purpose (a build
# stamp, a clock) is left out by naming the paths to check. Tested by scripts/sh-compare-test.sh.
set -uo pipefail
# shellcheck source=scripts/probe-lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/probe-lib.sh"

[[ $# -ge 2 ]] || { echo "usage: sh-compare.sh <base-a> <base-b> [path ...]" >&2; exit 2; }
a=$(probe_url "$1") || exit 1
b=$(probe_url "$2") || exit 1
shift 2
paths=("$@")
[[ ${#paths[@]} -gt 0 ]] || paths=(/ /docs /api/healthz /api/openapi.json /install.sh /llms.txt)

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
bad=0
note() { echo "sh-compare: $*" >&2; bad=$((bad + 1)); }
# get <base> <path> <out file>: the status on stdout, 000 when nothing answered.
get() { probe_curl "$1$2" -sS -o "$3" -w '%{http_code}' --max-time 30 2>/dev/null || true; }

for p in "${paths[@]}"; do
	[[ $p == /* ]] || { note "path '$p' does not start with /"; continue; }
	sa=$(get "$a" "$p" "$tmp/a"); sb=$(get "$b" "$p" "$tmp/b")
	if [[ $sa != "$sb" ]]; then note "$p: HTTP $sa from $a, HTTP $sb from $b"; continue; fi
	case $sa in
	3??) note "$p: both names redirect (HTTP $sa): these paths are served, never redirected" ; continue ;;
	2??) ;;
	*) note "$p: HTTP $sa from both names"; continue ;;
	esac
	[[ -s $tmp/a ]] || { note "$p: empty body from both names"; continue; }
	cmp -s "$tmp/a" "$tmp/b" || note "$p: the bodies differ between $a and $b ($(wc -c <"$tmp/a" | tr -d ' ') and $(wc -c <"$tmp/b" | tr -d ' ') bytes)"
done
((bad == 0)) || exit 1
echo "sh-compare: ok, ${#paths[@]} paths are the same status and bytes from $a and $b"
