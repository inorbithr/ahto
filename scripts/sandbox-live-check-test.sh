#!/usr/bin/env bash
# sandbox-live-check-test.sh proves scripts/sandbox-live-check.sh on fixture logs: a full pass
# is accepted; each of the live host tests missing, skipped or failed makes it fail, and the
# gateway child's by-design top-level SKIP does not. Needs only bash and grep. Run by
# `mise run sandbox:live-check:test`.
set -euo pipefail
cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

good="$tmp/good.log"
cat >"$good" <<'LOG'
--- PASS: TestLive (40.00s)
--- PASS: TestLiveHost (30.00s)
--- PASS: TestLiveHostParentCap (50.00s)
    live_host_cap_linux_test.go:142: gateway as uid 1001:
        === RUN   TestLiveHostCapGateway
        --- PASS: TestLiveHostCapGateway (9.00s)
--- SKIP: TestLiveHostCapGateway (0.00s)
--- SKIP: TestLiveHostKillChild (0.00s)
--- PASS: TestLiveHostKilledSweep (20.00s)
LOG

fails=0
expect() { # expect <ok|fail> <log> <what>
	local want=$1 file=$2 what=$3 rc=0
	scripts/sandbox-live-check.sh "$file" >/dev/null 2>&1 || rc=$?
	if { [ "$want" = ok ] && [ "$rc" -ne 0 ]; } || { [ "$want" = fail ] && [ "$rc" -eq 0 ]; }; then
		echo "FAIL: $what (want $want, exit $rc)" >&2
		fails=1
	else
		echo "ok: $what"
	fi
}

expect ok "$good" "a full pass, with the child's top-level skip"
for t in TestLive TestLiveHost TestLiveHostParentCap TestLiveHostKilledSweep; do
	grep -v -- "^--- PASS: $t " "$good" >"$tmp/missing.log"
	expect fail "$tmp/missing.log" "$t missing"
	sed "s/^--- PASS: $t (/--- SKIP: $t (/" "$good" >"$tmp/skip.log"
	expect fail "$tmp/skip.log" "$t skipped"
	sed "s/^--- PASS: $t (/--- FAIL: $t (/" "$good" >"$tmp/failed.log"
	expect fail "$tmp/failed.log" "$t failed"
done
grep -v 'PASS: TestLiveHostCapGateway' "$good" >"$tmp/nogw.log"
expect fail "$tmp/nogw.log" "the gateway's pass not echoed"
sed 's/--- PASS: TestLiveHostCapGateway/--- SKIP: TestLiveHostCapGateway/' "$good" >"$tmp/gwskip.log"
expect fail "$tmp/gwskip.log" "the gateway skipped inside the parent"
exit "$fails"
