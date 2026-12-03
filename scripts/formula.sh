#!/bin/sh
# Prints the Homebrew formula for a release (atlas/adr/0008), from scripts/ahto.rb.in and
# the release's SHA256SUMS. The formula is never edited by hand.
#
#   scripts/formula.sh v0.1.6 dist/SHA256SUMS                 downloads from the GitHub release
#   scripts/formula.sh v0.1.6 dist/SHA256SUMS file:///x/dist  downloads from this base URL
#
# The archive names are the release's (ahto-<os>-<arch>.tar.gz, scripts/build.sh); the sum of
# each is read from SHA256SUMS, and a missing one stops the script.
set -eu
tag="${1:?usage: formula.sh <tag> <SHA256SUMS> [base-url]}"
sums="${2:?usage: formula.sh <tag> <SHA256SUMS> [base-url]}"
base="${3:-https://github.com/${GITHUB_REPOSITORY:-inorbithr/ahto}/releases/download/$tag}"
here="$(cd "$(dirname "$0")" && pwd)"
"$here/checktag.sh" "$tag"

sum_of() { # sum_of <os-arch> : the SHA-256 of ahto-<os-arch>.tar.gz
	s="$(awk -v n="ahto-$1.tar.gz" '$2 == n || $2 == "*" n { print $1 }' "$sums")"
	case "$s" in
	[0-9a-f]*) [ "${#s}" -eq 64 ] || { echo "formula.sh: bad sum for ahto-$1.tar.gz in $sums" >&2; exit 1; } ;;
	*) echo "formula.sh: no sum for ahto-$1.tar.gz in $sums" >&2; exit 1 ;;
	esac
	echo "$s"
}

sed -e "s|@VERSION@|${tag#v}|g" -e "s|@BASE@|$base|g" \
	-e "s|@SHA_DARWIN_ARM64@|$(sum_of darwin-arm64)|" \
	-e "s|@SHA_DARWIN_AMD64@|$(sum_of darwin-amd64)|" \
	-e "s|@SHA_LINUX_ARM64@|$(sum_of linux-arm64)|" \
	-e "s|@SHA_LINUX_AMD64@|$(sum_of linux-amd64)|" \
	"$here/ahto.rb.in"
