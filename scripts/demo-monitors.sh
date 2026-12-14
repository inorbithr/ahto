#!/usr/bin/env bash
# demo-monitors.sh makes the gateway on this machine watch the sites in scripts/demo-monitors.txt:
# it lists the monitors (`ahto monitor list`) and adds, over the gateway's own address, each name
# that is missing (`ahto monitor add`), so a second run adds nothing. scripts/deploy.sh runs it on
# the server after wait-ready.sh when DEMO_MONITORS=1; a self-hosted deploy is left as it is.
#
#   scripts/demo-monitors.sh [config]    the config as `ahto --config` takes it (none: the defaults)
#
# AHTO is the binary (default ahto on PATH), MONITORS the list (default scripts/demo-monitors.txt).
set -euo pipefail

ahto=${AHTO:-ahto}
list=${MONITORS:-$(dirname "$0")/demo-monitors.txt}
args=()
[[ -n ${1:-} ]] && args=(--config "$1")
run() { "$ahto" ${args[@]+"${args[@]}"} --log-level error "$@"; }

# The NAME column of the table, without its header.
have=$(run monitor list | awk 'NR > 1 { print $1 }')
added=0
while read -r name target flags; do
	[[ -z $name || $name == \#* ]] && continue
	if grep -qxF -- "$name" <<<"$have"; then
		continue
	fi
	# shellcheck disable=SC2086 # flags are the words of the list line
	run monitor add $flags "$name" "$target" >/dev/null
	echo "demo-monitors.sh: added $name"
	added=$((added + 1))
done <"$list"
echo "demo-monitors.sh: $added added"
