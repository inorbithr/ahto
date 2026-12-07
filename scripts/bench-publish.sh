#!/usr/bin/env bash
# bench-publish.sh runs the History bench against the demo (lookup and cross_repo tasks) and
# puts its report where the site reads bench/latest.json. It mirrors scripts/speed-publish.sh:
# the document is written to a temporary name, checked, then renamed over the old one, so the
# site never reads half a file or a failed run (atlas/rfc/0010, atlas/adr/0065).
#
#   LAKE=/var/lib/ahto/lake MCP=http://127.0.0.1:8080/mcp BENCH=/usr/local/bin/bench \
#   ARCHIVE=/var/lib/ahto-bench/runs OUT=/srv/ahto-site/bench/latest.json scripts/bench-publish.sh
#
# Settings (environment):
#   OUT       write latest.json here (required)
#   ARCHIVE   the raw runs of every night go to <ARCHIVE>/<UTC date>/runs.jsonl; an old day is
#             never touched (required)
#   LAKE      the lake whose mirrors give the clones and the truths (required)
#   MCP       ahto's MCP URL, as the bench's -mcp (required)
#   BENCH     the bench binary (default bench)
#   ONLY      families or task ids, comma separated (default lookup,cross_repo)
#   SEEDS, PARALLEL, MAX_USD   runs per task and arm (3), runs at once (4), the dollar cap (3.5)
#   WORK      where the plain git clones go (default <ARCHIVE>/../work)
#
# No key or token is read or written here: the claude CLI takes its credentials from the
# unit's EnvironmentFile. A run that stops at MAX_USD still reports what it has.
set -euo pipefail

: "${OUT:?set OUT}" "${ARCHIVE:?set ARCHIVE}" "${LAKE:?set LAKE}" "${MCP:?set MCP}"
BENCH=${BENCH:-bench}
ONLY=${ONLY:-lookup,cross_repo}
SEEDS=${SEEDS:-3}
PARALLEL=${PARALLEL:-4}
MAX_USD=${MAX_USD:-3.5}
WORK=${WORK:-$ARCHIVE/../work}

say() { printf 'bench-publish: %s\n' "$*" >&2; }

day=$ARCHIVE/$(date -u +%F)
mkdir -p "$day" "$WORK"
runs=$day/runs.jsonl # a rerun the same day resumes: the bench skips runs already in it
say "runs go to $runs, capped at \$$MAX_USD"

"$BENCH" history run -lake "$LAKE" -mcp "$MCP" -only "$ONLY" -seeds "$SEEDS" \
	-parallel "$PARALLEL" -max-usd "$MAX_USD" -work "$WORK" -out "$runs"

tmp=$(mktemp "$(dirname "$OUT")/latest.XXXXXX")
trap 'rm -f "$tmp"' EXIT
"$BENCH" history report -in "$runs" -mcp "$MCP" -json >"$tmp" # -mcp adds the baseline configuration

# A clean report: the schema, a whole-second UTC measured_at (the site hides a file whose
# measured_at is not, atlas/studies/0007, 2026-12-05), and the checks speed-publish.sh makes.
python3 - "$tmp" <<'PY'
import json, re, sys
d = json.load(open(sys.argv[1]))
assert d.get("schema") == "ahto.bench.history/v1", "schema"
assert re.fullmatch(r"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z", d.get("measured_at") or ""), "measured_at"
PY
"$(cd "$(dirname "$0")" && pwd)/lib/clean-json.py" "$tmp"

chmod 644 "$tmp"
mv -f "$tmp" "$OUT"
trap - EXIT
say "wrote $OUT"
