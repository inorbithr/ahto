#!/usr/bin/env bash
# lease-skips.sh makes the skips of TestLeaseFailoverDefaults visible (#1362, ADR 0070). That test
# skips a failed run when its own poll went unscheduled for L/16 or more, so a real regression
# that blocks goroutines that long would be skipped every time and CI would stay green. This
# runs the test once (its three runs are the subtests 0, 1, 2), prints every skip with the
# message that names the measured gap, and fails when more than LEASE_SKIPS_MAX (default 1)
# of the runs skipped, or when the test failed. It adds no retry.
#   scripts/lease-skips.sh                 # run the test, then count
#   LEASE_SKIPS_FROM=saved.txt scripts/lease-skips.sh   # count the skips in a saved `go test -v` run
set -uo pipefail
max="${LEASE_SKIPS_MAX:-1}"
if [ -n "${LEASE_SKIPS_FROM:-}" ]; then
  out=$(cat "$LEASE_SKIPS_FROM")
  rc=0
else
  out=$(go test -race -count=1 -v -run '^TestLeaseFailoverDefaults$' ./src/p2p/authority/)
  rc=$?
fi
# go test -v prints a subtest's t.Skipf message under its "=== RUN" line and the "--- SKIP" line
# later, so the message is kept per subtest and printed with its skip line.
skips=$(printf '%s\n' "$out" | awk '
  /^=== (RUN|NAME) +TestLeaseFailoverDefaults\// { cur = $3 }
  /^=== (RUN|NAME) +TestLeaseFailoverDefaults$/ { cur = "" }
  cur != "" && /^ +[A-Za-z0-9_]+\.go:[0-9]+: / && !(cur in msg) { msg[cur] = $0 }
  /--- SKIP: TestLeaseFailoverDefaults\// { print; if ($3 in msg) print msg[$3] }')
n=$(printf '%s\n' "$out" | grep -c -- '--- SKIP: TestLeaseFailoverDefaults/')
echo "TestLeaseFailoverDefaults: $n of 3 runs skipped (fails above $max)"
[ "$n" -eq 0 ] || printf '%s\n' "$skips"
if [ "$rc" -ne 0 ]; then printf '%s\n' "$out" | tail -n 40; echo "the test failed"; exit "$rc"; fi
if [ "$n" -gt "$max" ]; then echo "too many skips: the runs measured the machine, not the protocol; look for a real stall"; exit 1; fi
