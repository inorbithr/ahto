#!/usr/bin/env bash
# Proof for verify-sums.sh: passes on a good sum, fails on an empty match and on a bad sum.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
t="$(mktemp -d)"
trap 'rm -rf "$t"' EXIT
command -v sha256sum >/dev/null || { echo "verify-sums-test.sh: needs GNU sha256sum" >&2; exit 1; }
mkdir "$t/d"
echo one >"$t/d/ahto-linux-amd64"
(cd "$t/d" && sha256sum ahto-linux-amd64 >"$t/SHA256SUMS")
echo "other  get.sh" >>"$t/SHA256SUMS"

"$here/verify-sums.sh" "$t/d" "$t/SHA256SUMS" " ahto-linux-" >/dev/null || { echo "FAIL: good sum was rejected" >&2; exit 1; }
if "$here/verify-sums.sh" "$t/d" "$t/SHA256SUMS" " nothing-" 2>/dev/null; then echo "FAIL: empty match passed" >&2; exit 1; fi
echo tampered >"$t/d/ahto-linux-amd64"
if "$here/verify-sums.sh" "$t/d" "$t/SHA256SUMS" " ahto-linux-" >/dev/null 2>&1; then echo "FAIL: bad sum passed" >&2; exit 1; fi
echo "verify-sums-test.sh: ok (good passes, empty match fails, bad sum fails)"
