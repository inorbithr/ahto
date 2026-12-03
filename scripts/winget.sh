#!/bin/sh
# Writes the winget manifest of a release (atlas/adr/0008): three files in the layout of
# microsoft/winget-pkgs, manifests/i/InOrbit/Ahto/<version>/, from scripts/winget/*.yaml.in, the
# release's SHA256SUMS and the MSI's ProductCode (scripts/lib/msi.sh, the one scripts/msi.sh
# builds in). The manifest is never edited by hand.
#
#   scripts/winget.sh v0.1.6 dist/SHA256SUMS out-dir
#   scripts/winget.sh v0.1.6 dist/SHA256SUMS out-dir file:///x/dist   download from this base URL
#
# Submitting it to winget-pkgs is not done here: it needs a fork and a token the owner has not
# provided (issue #624). The release workflow uploads the three files as an artifact.
set -eu
tag="${1:?usage: winget.sh <tag> <SHA256SUMS> <out-dir> [base-url]}"
sums="${2:?usage: winget.sh <tag> <SHA256SUMS> <out-dir> [base-url]}"
out="${3:?usage: winget.sh <tag> <SHA256SUMS> <out-dir> [base-url]}"
base="${4:-https://github.com/${GITHUB_REPOSITORY:-inorbithr/ahto}/releases/download/$tag}"
here="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=assets.txt
. "$here/assets.txt"
# shellcheck source=lib/msi.sh
. "$here/lib/msi.sh"
"$here/checktag.sh" "$tag"

name="$asset_prefix-windows-amd64$windows_msi_ext"
sha="$(awk -v n="$name" '$2 == n || $2 == "*" n { print $1 }' "$sums")"
case "$sha" in
[0-9a-f]*) [ "${#sha}" -eq 64 ] || { echo "winget.sh: bad sum for $name in $sums" >&2; exit 1; } ;;
*) echo "winget.sh: no sum for $name in $sums" >&2; exit 1 ;;
esac
sha="$(echo "$sha" | tr 'a-f' 'A-F')"
version="${tag#v}"
code="$(msi_product_code "$(msi_version "$tag")")"

mkdir -p "$out"
for kind in version installer locale; do
	f="$out/InOrbit.Ahto"
	case "$kind" in
	version) f="$f.yaml" ;;
	installer) f="$f.installer.yaml" ;;
	locale) f="$f.locale.en-US.yaml" ;;
	esac
	sed -e "s|@VERSION@|$version|g" -e "s|@URL@|$base/$name|g" -e "s|@SHA@|$sha|g" \
		-e "s|@PRODUCT_CODE@|$code|g" "$here/winget/$kind.yaml.in" >"$f"
done
echo "winget.sh: wrote $out/InOrbit.Ahto*.yaml for ahto $tag"
