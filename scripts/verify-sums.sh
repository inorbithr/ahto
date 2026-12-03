#!/usr/bin/env bash
# Check release files against the release's SHA256SUMS, and fail when nothing matches.
#   scripts/verify-sums.sh [--exact] <dir> <SHA256SUMS> <pattern>
# Without --exact, <pattern> is a fixed string (not a regex) picked from the sum lines, for
# example " ahto-linux-". It also matches longer names (" ahto-linux-amd64" matches
# ahto-linux-amd64.tar.gz), so use it for a group of files only.
# With --exact, <pattern> is one file name and only the line for exactly that name counts:
# use it for any file that is run, installed or fed to the next step.
# A pattern that matches no line is an error: an empty `sha256sum -c` is not a failure
# everywhere, so a pipe into it could pass with nothing checked.
set -euo pipefail

usage='usage: verify-sums.sh [--exact] <dir> <SHA256SUMS> <pattern>'
exact=0
if [ "${1:-}" = "--exact" ]; then exact=1; shift; fi
dir="${1:?$usage}"
sums="${2:?$usage}"
pattern="${3:?$usage}"

[ -f "$sums" ] || { echo "verify-sums.sh: $sums not found" >&2; exit 1; }
if [ "$exact" = 1 ]; then
  # sha256sum lines are "<hash>  <name>" or "<hash> *<name>" (binary mode).
  lines="$(awk -v n="$pattern" '{ f = $2; sub(/^\*/, "", f); if (NF == 2 && f == n) print }' "$sums")"
else
  lines="$(grep -F -- "$pattern" "$sums" || true)"
fi
[ -n "$lines" ] || { echo "verify-sums.sh: no line in $sums matches '$pattern'; nothing to verify" >&2; exit 1; }
if [ "$exact" = 1 ]; then
  [ -f "$dir/$pattern" ] || { echo "verify-sums.sh: $dir/$pattern is listed in $sums but missing" >&2; exit 1; }
fi
cd "$dir"
printf '%s\n' "$lines" | sha256sum -c -
