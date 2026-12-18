#!/usr/bin/env bash
# Proof for verify-statement.sh with a fake ahto: it passes the flags the check needs (upgrade
# --verify-only --from <dir> --version <tag>), passes on a build that accepts, says "not one pair"
# only for ahto's signature refusal (exit 1) and "could not run" for any other failure (exit 2),
# and writes its errors to stderr alone, as rehearse-sign reads them. That ahto's real refusal
# carries the text grepped here is proved by TestVerifyOnlyWrongKey in cli.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
t="$(mktemp -d)"
trap 'rm -rf "$t"' EXIT
printf '#!/bin/sh\necho "args: $*"\nexit 0\n' >"$t/good" && chmod +x "$t/good"
printf '#!/bin/sh\necho "the signature of RELEASE.txt is not from a key this ahto trusts (key abc) or does not match the file" >&2\nexit 1\n' >"$t/bad" && chmod +x "$t/bad"
printf '#!/bin/sh\necho "open dist/SHA256SUMS: no such file" >&2\nexit 1\n' >"$t/crash" && chmod +x "$t/crash"

out="$("$here/verify-statement.sh" "$t/good" dist v1.2.3 2>"$t/err")"
[ "$out" = "args: upgrade --verify-only --from dist --version v1.2.3" ] || { echo "FAIL: flags were: $out" >&2; exit 1; }
[ ! -s "$t/err" ] || { echo "FAIL: a pass wrote to stderr" >&2; exit 1; }

# the signature refusal: exit 1, stdout empty, stderr has ahto's words and "not one pair"
rc=0; "$here/verify-statement.sh" "$t/bad" dist v1.2.3 >"$t/out" 2>"$t/err" || rc=$?
[ "$rc" = 1 ] || { echo "FAIL: a signature refusal exited $rc" >&2; exit 1; }
[ ! -s "$t/out" ] || { echo "FAIL: a refusal wrote to stdout" >&2; exit 1; }
{ grep -q 'is not from a key this ahto trusts' "$t/err" && grep -q 'not one pair' "$t/err"; } || { echo "FAIL: refusal stderr: $(cat "$t/err")" >&2; exit 1; }

# any other failure: exit 2, ahto's message, "could not run", and no claim about the pair
rc=0; "$here/verify-statement.sh" "$t/crash" dist v1.2.3 >"$t/out" 2>"$t/err" || rc=$?
[ "$rc" = 2 ] || { echo "FAIL: a crash exited $rc" >&2; exit 1; }
[ ! -s "$t/out" ] || { echo "FAIL: a crash wrote to stdout" >&2; exit 1; }
{ grep -q 'no such file' "$t/err" && grep -q 'could not run' "$t/err"; } || { echo "FAIL: crash stderr: $(cat "$t/err")" >&2; exit 1; }
if grep -q 'not one pair' "$t/err"; then echo "FAIL: a crash was called a wrong pair" >&2; exit 1; fi

if "$here/verify-statement.sh" "$t/good" dist 2>/dev/null; then echo "FAIL: a missing tag passed" >&2; exit 1; fi
echo "verify-statement-test: ok"
