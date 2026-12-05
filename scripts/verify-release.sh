#!/usr/bin/env bash
# Download a release's SHA256SUMS and check the Linux files the release jobs run or install
# against it, by exact name (scripts/verify-sums.sh --exact), before any of them runs with
# secrets: the raw amd64 binary (`ahto bundle publish`, `ahto bundle upload-apt`) and the
# amd64 and arm64 archives (the .deb files are built from them). Used by the bundle, apt and image
# jobs of .github/workflows/release.yml.
#   scripts/verify-release.sh <tag> <dist dir>
# Needs gh, with GH_TOKEN set, and GITHUB_REPOSITORY. The sums are saved as
# ${RUNNER_TEMP:-/tmp}/release/SHA256SUMS (sums_name in scripts/assets.txt).
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
tag="${1:?usage: verify-release.sh <tag> <dist dir>}"
dist="${2:?usage: verify-release.sh <tag> <dist dir>}"
out="${RUNNER_TEMP:-/tmp}/release"

. "$here/assets.txt"
gh release download "$tag" --repo "${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is not set}" --pattern "$sums_name" --dir "$out" --clobber
for arch in amd64 arm64; do
  "$here/verify-sums.sh" --exact "$dist" "$out/$sums_name" "$asset_prefix-linux-$arch$archive_ext"
done
"$here/verify-sums.sh" --exact "$dist" "$out/$sums_name" "$asset_prefix-linux-amd64"
