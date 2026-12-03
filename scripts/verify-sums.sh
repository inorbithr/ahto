#!/usr/bin/env bash
# Check release files against the release's SHA256SUMS, and fail when nothing matches.
#   scripts/verify-sums.sh <dir> <SHA256SUMS> <pattern>
# <pattern> is a fixed string (not a regex) picked from the sum lines, for example
# " ahto-linux-" (the prefix comes from scripts/assets.txt). A pattern that matches no
# line is an error: an empty `sha256sum -c` is not a failure everywhere, so a pipe
# into it could pass with nothing checked.
set -euo pipefail

dir="${1:?usage: verify-sums.sh <dir> <SHA256SUMS> <pattern>}"
sums="${2:?usage: verify-sums.sh <dir> <SHA256SUMS> <pattern>}"
pattern="${3:?usage: verify-sums.sh <dir> <SHA256SUMS> <pattern>}"

[ -f "$sums" ] || { echo "verify-sums.sh: $sums not found" >&2; exit 1; }
lines="$(grep -F -- "$pattern" "$sums" || true)"
[ -n "$lines" ] || { echo "verify-sums.sh: no line in $sums matches '$pattern'; nothing to verify" >&2; exit 1; }
cd "$dir"
printf '%s\n' "$lines" | sha256sum -c -
