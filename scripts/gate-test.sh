#!/usr/bin/env bash
# Proof for gate.sh: run=true when every named variable is set, run=false and names only
# (never values) when one is empty or unset.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
t="$(mktemp -d)"
trap 'rm -rf "$t"' EXIT
run() { GITHUB_OUTPUT="$t/out" GITHUB_STEP_SUMMARY="$t/sum" "$here/gate.sh" "$@" >"$t/log" 2>&1; }

: >"$t/out"; : >"$t/sum"
A=secret-value-a B=secret-value-b run "test gate" A B
grep -qx 'run=true' "$t/out" || { echo "FAIL: all set did not give run=true" >&2; exit 1; }
[ ! -s "$t/sum" ] || { echo "FAIL: summary written when nothing is missing" >&2; exit 1; }

: >"$t/out"
A=secret-value-a B= run "test gate" A B C
grep -qx 'run=false' "$t/out" || { echo "FAIL: missing did not give run=false" >&2; exit 1; }
grep -q 'B C' "$t/sum" || { echo "FAIL: summary lacks the missing names" >&2; exit 1; }
if grep -q 'secret-value' "$t/log" "$t/sum"; then echo "FAIL: a value was printed" >&2; exit 1; fi
echo "gate-test.sh: ok (all set runs, empty or unset skips, names only)"
