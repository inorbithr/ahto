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

# --exact: only the line for exactly that name counts. Here SHA256SUMS lists the tarball
# (with a good sum) and the raw binary is not listed: the prefix pattern passes on the tarball
# line, --exact must refuse the binary.
rm -rf "$t/e" && mkdir "$t/e"
echo bin >"$t/e/ahto-linux-amd64"
echo tar >"$t/e/ahto-linux-amd64.tar.gz"
(cd "$t/e" && sha256sum ahto-linux-amd64.tar.gz >"$t/SUMS-tar")
"$here/verify-sums.sh" "$t/e" "$t/SUMS-tar" " ahto-linux-amd64" >/dev/null 2>&1 || { echo "FAIL: setup, the prefix pattern should match the tarball line" >&2; exit 1; }
if "$here/verify-sums.sh" --exact "$t/e" "$t/SUMS-tar" "ahto-linux-amd64" >/dev/null 2>&1; then echo "FAIL: --exact matched the tarball line for the binary" >&2; exit 1; fi
"$here/verify-sums.sh" --exact "$t/e" "$t/SUMS-tar" "ahto-linux-amd64.tar.gz" >/dev/null || { echo "FAIL: --exact rejected a good exact name" >&2; exit 1; }
# a binary-mode line ("<hash> *<name>") counts as exact too
sed 's/  / */' "$t/SUMS-tar" >"$t/SUMS-star"
"$here/verify-sums.sh" --exact "$t/e" "$t/SUMS-star" "ahto-linux-amd64.tar.gz" >/dev/null || { echo "FAIL: --exact rejected a binary-mode line" >&2; exit 1; }
# listed but missing on disk
(cd "$t/e" && sha256sum ahto-linux-amd64 ahto-linux-amd64.tar.gz >"$t/SUMS-both")
rm "$t/e/ahto-linux-amd64"
if "$here/verify-sums.sh" --exact "$t/e" "$t/SUMS-both" "ahto-linux-amd64" >/dev/null 2>&1; then echo "FAIL: a listed but missing file passed" >&2; exit 1; fi
# a tampered exact file fails
echo tampered >"$t/e/ahto-linux-amd64"
if "$here/verify-sums.sh" --exact "$t/e" "$t/SUMS-both" "ahto-linux-amd64" >/dev/null 2>&1; then echo "FAIL: --exact passed a bad sum" >&2; exit 1; fi
echo "verify-sums-test.sh: ok (good passes, empty match fails, bad sum fails, --exact is exact, listed-but-missing fails)"
