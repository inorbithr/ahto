#!/usr/bin/env bash
# dev-limits-test.sh proves the memory limits of the dev scripts (scripts/lib/dev-limits.sh): the
# defaults reach a child process, a value the caller set is kept, the line says what was applied,
# and dev-all.sh and `mise run dev` source the helper before they start the gateway. It starts no
# gateway. Run by `mise run dev:limits:test`.
set -euo pipefail
cd "$(dirname "$0")/.."

fail() { echo "dev-limits-test.sh: $*" >&2; exit 1; }
vars='GOMEMLIMIT=$GOMEMLIMIT QM=$AHTO_LAKE_LIMITS_QUERY_MEMORY SM=$AHTO_LAKE_LIMITS_SEARCH_MEMORY'

# Defaults, seen by a child process (the gateway is one).
out=$(env -u GOMEMLIMIT -u AHTO_LAKE_LIMITS_QUERY_MEMORY -u AHTO_LAKE_LIMITS_SEARCH_MEMORY \
	bash -c ". scripts/lib/dev-limits.sh; dev_limits >/dev/null; bash -c 'echo $vars'")
[ "$out" = "GOMEMLIMIT=2GiB QM=2GB SM=512MiB" ] || fail "defaults: $out"

# The caller's values win.
out=$(GOMEMLIMIT=6GiB AHTO_LAKE_LIMITS_QUERY_MEMORY=4GB AHTO_LAKE_LIMITS_SEARCH_MEMORY=1GiB \
	bash -c ". scripts/lib/dev-limits.sh; dev_limits >/dev/null; bash -c 'echo $vars'")
[ "$out" = "GOMEMLIMIT=6GiB QM=4GB SM=1GiB" ] || fail "overrides: $out"

# One line that names the limits and how to raise them.
line=$(env -u GOMEMLIMIT bash -c '. scripts/lib/dev-limits.sh; dev_limits')
[ "$(printf '%s\n' "$line" | wc -l)" -eq 1 ] || fail "the message is not one line"
case "$line" in *"GOMEMLIMIT=2GiB"*"query_memory=2GB"*"search_memory=512MiB"*"Raise"*) ;; *) fail "message: $line" ;; esac

# The scripts that start a development gateway use it, before they start it.
grep -q '^\. scripts/lib/dev-limits.sh$' scripts/dev-all.sh || fail "dev-all.sh does not source dev-limits.sh"
grep -q '^dev_limits$' scripts/dev-all.sh || fail "dev-all.sh does not call dev_limits"
grep -q 'dev_limits && go run ./entrypoint --env development' mise.toml || fail "mise run dev does not call dev_limits"

# The settings the variables name exist: ahto config reads them (a typo would be ignored).
if command -v go >/dev/null; then
	cfg=$(GOMEMLIMIT=2GiB AHTO_LAKE_LIMITS_QUERY_MEMORY=2GB AHTO_LAKE_LIMITS_SEARCH_MEMORY=512MiB \
		go run ./entrypoint --env development config 2>/dev/null) || fail "ahto config failed"
	echo "$cfg" | grep -q 'query_memory: 2GB' || fail "ahto config ignores AHTO_LAKE_LIMITS_QUERY_MEMORY"
	echo "$cfg" | grep -q 'search_memory: 512MiB' || fail "ahto config ignores AHTO_LAKE_LIMITS_SEARCH_MEMORY"
fi
echo "dev-limits-test.sh: ok"
