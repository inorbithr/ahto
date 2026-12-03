#!/usr/bin/env bash
# merge-markers.sh fails when a tracked file holds a leftover git merge marker: a line that
# starts with seven "<", "|" or ">" characters and a space (the start, base and end markers).
# The "=======" line is not checked: Markdown and RST use it as an underline.
# Binary files are skipped. A file that holds a marker on purpose goes in ALLOW, by exact path.
# Prints file:line for each hit. Exit 0 clean, 1 on a hit.
set -euo pipefail
cd "$(dirname "$0")/.."

ALLOW=() # none today

pathspec=(.)
for p in "${ALLOW[@]}"; do pathspec+=(":(exclude)$p"); done

if hits=$(git grep -nIE '^(<{7}|\|{7}|>{7}) ' -- "${pathspec[@]}"); then
	echo "$hits" | awk -F: '{ printf "%s:%s: leftover merge marker\n", $1, $2 }'
	exit 1
fi
