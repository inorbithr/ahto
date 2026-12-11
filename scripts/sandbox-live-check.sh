#!/usr/bin/env bash
# sandbox-live-check.sh <go test -v log> proves the live host tests of the sandbox workflow ran
# and did not skip. A top-level test must print `--- PASS: <name>`; a test that reports SKIP or is
# missing fails the run. TestLiveHostCapGateway is the child TestLiveHostParentCap starts as the
# user: run alone in the root run it skips by design, so its PASS is the one the parent echoes
# into the log (an indented line) and only an indented SKIP of it fails. Used by
# .github/workflows/sandbox.yml; proved by scripts/sandbox-live-check-test.sh.
set -euo pipefail
log=${1:?usage: sandbox-live-check.sh <log>}
fail=0
for t in TestLive TestLiveHost TestLiveHostParentCap TestLiveHostKilledSweep; do
	grep -q -- "^--- PASS: $t " "$log" || { echo "::error::$t did not pass (missing or skipped)"; fail=1; }
	if grep -E -- "^[[:space:]]*--- SKIP: $t " "$log"; then
		echo "::error::$t skipped"
		fail=1
	fi
done
t=TestLiveHostCapGateway
grep -q -E -- "^[[:space:]]+--- PASS: $t " "$log" || { echo "::error::$t did not pass (missing or skipped)"; fail=1; }
if grep -E -- "^[[:space:]]+--- SKIP: $t " "$log"; then
	echo "::error::$t skipped"
	fail=1
fi
exit "$fail"
