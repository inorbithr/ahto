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
  if [ -z "${!n:-}" ]; then missing="$missing $n"; fi
done
if [ -n "$missing" ]; then
  echo "::warning::$label skipped: release environment secrets or variables not set:$missing"
  echo "$label skipped: release environment secrets or variables not set (names only):$missing" >>"$summary"
  echo "run=false" >>"$out"
else
  echo "run=true" >>"$out"
fi
