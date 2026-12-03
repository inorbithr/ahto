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
# shellcheck source=lib/sums.sh
. "$here/lib/sums.sh"
"$here/checktag.sh" "$tag"
# A pre-release has no MSI (the same numeric version as its release would share a ProductCode,
# so MajorUpgrade could not replace it) and so no manifest.
case "$tag" in *-*) echo "winget.sh: $tag is a pre-release, no manifest" >&2; exit 1 ;; esac

name="$asset_prefix-windows-amd64$windows_msi_ext"
sha="$(sum_of "$sums" "$name")" # not piped: a pipe would hide its exit status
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
