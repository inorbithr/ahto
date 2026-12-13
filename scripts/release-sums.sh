#!/usr/bin/env bash
# Write the release's sums files in a dist dir, from the names in scripts/assets.txt: the
# one place that says which assets are full and which are light.
#   scripts/release-sums.sh <dist dir> <light result>
# <sums_name> lists the full assets (every <asset_prefix>-*-* file but the light ones, which
# start with <light_prefix>-) plus get.sh and get.ps1. <light_sums_name> lists the light
# archives, written only when <light result> is "success" (the light release is all or none;
# any other result leaves it out and warns; "skip" leaves it out without a warning, for the
# job that signs the release statement, which covers SHA256SUMS only). Used by the publish job of
# .github/workflows/release.yml and proved by scripts/release-sums-test.sh.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
dist="${1:?usage: release-sums.sh <dist dir> <light result>}"
light_result="${2:?usage: release-sums.sh <dist dir> <light result>}"
. "$here/assets.txt"

cd "$dist"
full=()
for f in "$asset_prefix"-*-*; do
  case "$f" in "$light_prefix"-*) ;; *) full+=("$f") ;; esac
done
sha256sum "${full[@]}" get.sh get.ps1 >"$sums_name"
cat "$sums_name"
if [ "$light_result" = success ]; then
  sha256sum "$light_prefix"-* >"$light_sums_name"
  cat "$light_sums_name"
elif [ "$light_result" != skip ]; then
  echo "::warning::light job result is $light_result: the release has the full assets only"
fi
