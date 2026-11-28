#!/usr/bin/env bash
# docs-public.sh fails when a line of README.md or docs/*.md outside a private block names
# the private repository or its preview host. The UI's docs build throws on the same lines
# (stripPrivate and NEVER_PUBLIC in ui/app/src/docs-data.ts; keep the two patterns the
# same), but CI has no node, so this is the check that catches them before a merge.
set -euo pipefail
cd "$(dirname "$0")/.."

awk '
FNR == 1 { private = 0 }
/^[[:space:]]*<!--[[:space:]]*private:start[[:space:]]*-->[[:space:]]*$/ { private = 1; next }
/^[[:space:]]*<!--[[:space:]]*private:end[[:space:]]*-->[[:space:]]*$/ { private = 0; next }
!private && tolower($0) ~ /inorbithr\/ahto|0x19\/|\.pages\.dev/ {
	printf "%s:%d: names the private repository; put it in a private block\n", FILENAME, FNR
	bad = 1
}
END { exit bad }
' README.md docs/*.md
