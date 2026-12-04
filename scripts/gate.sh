#!/usr/bin/env bash
# The secret gate of the release jobs (bundle, tap, apt): which of the named environment
# variables are empty. Presence only: the values are tested and never printed.
#   scripts/gate.sh <label> <VAR>...
# Writes run=true or run=false to $GITHUB_OUTPUT. When any is empty it also warns and writes
# the names (never values) to the step summary, so the job skips its later steps instead of
# failing before the owner has created the secrets. Each VAR must be in the env of the step.
set -euo pipefail

label="${1:?usage: gate.sh <label> <VAR>...}"
shift
out="${GITHUB_OUTPUT:-/dev/null}"
summary="${GITHUB_STEP_SUMMARY:-/dev/null}"

missing=""
for n in "$@"; do
  # A name that is not an identifier (a stray space or backslash from a folded YAML line) must
  # fail loudly, not crash bash in the indirect expansion. The name is not a value; print it.
  if ! [[ "$n" =~ ^[A-Za-z_][A-Za-z0-9_]*$ ]]; then
    echo "::error::gate.sh: '$n' is not a valid variable name (check the run: line in the workflow)" >&2
    exit 2
  fi
  if [ -z "${!n:-}" ]; then missing="$missing $n"; fi
done
if [ -n "$missing" ]; then
  echo "::warning::$label skipped: release environment secrets or variables not set:$missing"
  echo "$label skipped: release environment secrets or variables not set (names only):$missing" >>"$summary"
  echo "run=false" >>"$out"
else
  echo "run=true" >>"$out"
fi
