#!/usr/bin/env bash
# The slowest tests of one package, from `go test -json`: top-level tests and subtests
# ranked by Elapsed, with the package's wall time. The JSON stays in $OUT (default
# /tmp/test-slowest.json) so two runs can be compared.
#   scripts/test-slowest.sh ./src/source            # run, then rank the top 25
#   N=10 OUT=after.json scripts/test-slowest.sh ./src/source -shuffle=on
#   RANK_ONLY=before.json scripts/test-slowest.sh   # rank a saved run
set -euo pipefail
pkg="${1:-./src/source}"
shift || true
out="${OUT:-/tmp/test-slowest.json}"
n="${N:-25}"
if [ -n "${RANK_ONLY:-}" ]; then
  out="$RANK_ONLY"
else
  echo "load: $(uptime | sed 's/.*load averages*: //')"
  go test -json -tags=duckdb_arrow -timeout 600s -count=1 "$@" "$pkg" >"$out" || true
  echo "load after: $(uptime | sed 's/.*load averages*: //')"
fi
jq -r 'select(.Action=="pass" or .Action=="fail") | select(.Test==null) | "package \(.Package) \(.Action) \(.Elapsed)s"' "$out"
jq -r 'select((.Action=="pass" or .Action=="fail") and .Test!=null) | "\(.Elapsed)\t\(.Action)\t\(.Test)"' "$out" |
  sort -rn | head -n "$n" | awk -F'\t' '{printf "%8.2fs  %-4s %s\n", $1, $2, $3}'
