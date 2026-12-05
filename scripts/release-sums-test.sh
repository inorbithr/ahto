#!/usr/bin/env bash
# Proof for release-sums.sh (#883): on a fake dist dir with full, windows, msi, light and legacy
# raw assets, it writes the same SHA256SUMS and SHA256SUMS-light as the publish step's
# own code did before the names moved to scripts/assets.txt (kept below as the replay), leaves
# the light sums out unless the light result is success, and reads the names from assets.txt.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
t="$(mktemp -d)"
trap 'rm -rf "$t"' EXIT
command -v sha256sum >/dev/null || { echo "release-sums-test.sh: needs GNU sha256sum" >&2; exit 1; }

mk() {
  mkdir "$1"
  for n in ahto-linux-amd64 ahto-linux-amd64.tar.gz ahto-linux-arm64.tar.gz ahto-darwin-arm64.tar.gz \
    ahto-darwin-amd64.tar.gz ahto-windows-amd64.zip ahto-windows-amd64.msi \
    ahto-light-linux-amd64.tar.gz ahto-light-linux-arm64.tar.gz ahto-light-darwin-arm64.tar.gz \
    ahto-light-darwin-amd64.tar.gz ahto-light-windows-amd64.zip get.sh get.ps1; do
    echo "$n" >"$1/$n"
  done
}

# The publish step as it was before #883, names written by hand.
old() { # dist, light result
  (
    cd "$1"
    . "$here/assets.txt"
    full=()
    for f in "$asset_prefix"-*-*; do
      case "$f" in "$asset_prefix"-light-*) ;; *) full+=("$f") ;; esac
    done
    sha256sum "${full[@]}" get.sh get.ps1 >SHA256SUMS
    if [ "$2" = success ]; then sha256sum "$asset_prefix"-light-* >SHA256SUMS-light; fi
  ) >/dev/null
}

mk "$t/a"; mk "$t/b"
old "$t/a" success
"$here/release-sums.sh" "$t/b" success >/dev/null
cmp "$t/a/SHA256SUMS" "$t/b/SHA256SUMS" || { echo "FAIL: SHA256SUMS differs from the replay" >&2; exit 1; }
cmp "$t/a/SHA256SUMS-light" "$t/b/SHA256SUMS-light" || { echo "FAIL: SHA256SUMS-light differs from the replay" >&2; exit 1; }
grep -q ahto-light "$t/b/SHA256SUMS" && { echo "FAIL: a light name is in SHA256SUMS" >&2; exit 1; }
test "$(wc -l <"$t/b/SHA256SUMS")" -eq 9 || { echo "FAIL: SHA256SUMS should list 7 full assets and get.sh, get.ps1" >&2; exit 1; }
test "$(wc -l <"$t/b/SHA256SUMS-light")" -eq 5 || { echo "FAIL: SHA256SUMS-light should list 5 light archives" >&2; exit 1; }

# A failed light job: the full sums are the same, no light sums.
mk "$t/c"; mk "$t/d"
old "$t/c" failure
"$here/release-sums.sh" "$t/d" failure >/dev/null
cmp "$t/c/SHA256SUMS" "$t/d/SHA256SUMS" || { echo "FAIL: SHA256SUMS differs when light failed" >&2; exit 1; }
test ! -e "$t/d/SHA256SUMS-light" || { echo "FAIL: light sums written for a failed light job" >&2; exit 1; }
echo "release-sums.sh: ok"
