#!/bin/sh
# Prints the Homebrew formula for a release (atlas/adr/0008), from scripts/ahto.rb.in and
# the release's SHA256SUMS. The formula is never edited by hand.
#
#   scripts/formula.sh v0.1.6 dist/SHA256SUMS                 downloads from the GitHub release
#   scripts/formula.sh v0.1.6 dist/SHA256SUMS file:///x/dist  downloads from this base URL
#
# The archive names come from scripts/assets.txt, the one asset layout (atlas/adr/0008); the
# sum of each is read from SHA256SUMS, and a missing one stops the script.
set -eu
tag="${1:?usage: formula.sh <tag> <SHA256SUMS> [base-url]}"
sums="${2:?usage: formula.sh <tag> <SHA256SUMS> [base-url]}"
base="${3:-https://github.com/${GITHUB_REPOSITORY:-inorbithr/ahto}/releases/download/$tag}"
here="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=assets.txt
. "$here/assets.txt"
# shellcheck source=lib/sums.sh
. "$here/lib/sums.sh"
"$here/checktag.sh" "$tag"

# Assignments, not $(...) inside the sed arguments: a failed substitution there would not stop
# the script, and the formula would print with an empty sum.
sha_darwin_arm64="$(sum_of "$sums" "$asset_prefix-darwin-arm64$archive_ext")"
sha_darwin_amd64="$(sum_of "$sums" "$asset_prefix-darwin-amd64$archive_ext")"
sha_linux_arm64="$(sum_of "$sums" "$asset_prefix-linux-arm64$archive_ext")"
sha_linux_amd64="$(sum_of "$sums" "$asset_prefix-linux-amd64$archive_ext")"

# The version line is for a pre-release only: Homebrew would read 64 from .../v0.2.3-rc.1/
# ahto-linux-arm64.tar.gz (#1436). For a final tag it is redundant, and brew audit refuses it.
case "${tag#v}" in
*-*) version_edit='s| # @PRERELEASE_ONLY@$||' ;;
*) version_edit='/@PRERELEASE_ONLY@$/d' ;;
esac

sed -e "$version_edit" -e "s|@VERSION@|${tag#v}|g" -e "s|@BASE@|$base|g" \
	-e "s|@PREFIX@|$asset_prefix|g" -e "s|@EXT@|$archive_ext|g" -e "s|@ENTRY@|$archive_entry|g" \
	-e "s|@SHA_DARWIN_ARM64@|$sha_darwin_arm64|" \
	-e "s|@SHA_DARWIN_AMD64@|$sha_darwin_amd64|" \
	-e "s|@SHA_LINUX_ARM64@|$sha_linux_arm64|" \
	-e "s|@SHA_LINUX_AMD64@|$sha_linux_amd64|" \
	"$here/ahto.rb.in"
