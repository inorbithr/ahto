#!/usr/bin/env bash
# Proof for verify-statement.sh with a fake ahto: it passes the flags the check needs (upgrade
# --verify-only --from <dir> --version <tag>), passes on a build that accepts, and on a refusal
# fails with the wrong-pair message after ahto's own words. The real wrong-pair case, with real
# keys, is the rehearse-sign job of release.yml.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
t="$(mktemp -d)"
trap 'rm -rf "$t"' EXIT
printf '#!/bin/sh\necho "args: $*"\nexit 0\n' >"$t/good" && chmod +x "$t/good"
printf '#!/bin/sh\necho "statement signature does not verify" >&2\nexit 1\n' >"$t/bad" && chmod +x "$t/bad"
out="$("$here/verify-statement.sh" "$t/good" dist v1.2.3)"
[ "$out" = "args: upgrade --verify-only --from dist --version v1.2.3" ] || { echo "FAIL: flags were: $out" >&2; exit 1; }
if err="$("$here/verify-statement.sh" "$t/bad" dist v1.2.3 2>&1)"; then echo "FAIL: a refusal passed" >&2; exit 1; fi
case "$err" in *"signature does not verify"*"not one pair"*) ;; *) echo "FAIL: the refusal said: $err" >&2; exit 1 ;; esac
if "$here/verify-statement.sh" "$t/good" dist 2>/dev/null; then echo "FAIL: a missing tag passed" >&2; exit 1; fi
echo "verify-statement-test: ok"
