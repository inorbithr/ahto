#!/usr/bin/env bash
# merge-markers.sh fails when a tracked file holds a leftover git merge marker: a line that
# starts with seven "<", "|" or ">" characters and a space (the start, base and end markers).
# The "=======" line is not checked: Markdown and RST use it as an underline.
# Binary files are skipped. A file that holds a marker on purpose goes in ALLOW, by exact path.
# A bare marker with no label, and a marker with a CRLF line end, also match.
# Prints file:line for each hit. Exit 0 clean, 1 on a hit, 2 on error (it fails closed).
set -euo pipefail
cd "$(dirname "$0")/.."

ALLOW=() # none today

pathspec=(.)
for p in ${ALLOW[@]+"${ALLOW[@]}"}; do pathspec+=(":(exclude)$p"); done

rc=0
cr=$'\r' # git grep -E has no \r escape
hits=$(git grep -nIE "^(<{7}|\\|{7}|>{7})( |${cr}?\$)" -- "${pathspec[@]}") || rc=$?
case $rc in
0)
	echo "$hits" | awk -F: '{ printf "%s:%s: leftover merge marker\n", $1, $2 }'
	exit 1
	;;
1) exit 0 ;;
*)
	echo "merge-markers: git grep failed (exit $rc)" >&2
	exit 2
	;;
esac
