#!/bin/sh
# Builds the Windows installer of a release (atlas/adr/0008): dist/ahto-windows-amd64.msi from the
# ahto.exe the build made, with WiX 5 (`wix build`, scripts/ahto.wxs). It runs on the Windows
# runner of .github/workflows/windows.yml under Git Bash, where the dotnet tool `wix` is installed.
#
#   scripts/msi.sh v0.1.6 dist/ahto-windows-amd64.exe dist
#
# The MSI version is the numeric part of the version and the ProductCode is derived from it
# (scripts/lib/msi.sh), so scripts/winget.sh writes the same one into the winget manifest.
# Signing is not done here: it needs a certificate the owner has not provided (issue #624).
set -eu
here="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=assets.txt
. "$here/assets.txt"
# shellcheck source=lib/msi.sh
. "$here/lib/msi.sh"
version="${1:?usage: msi.sh <version> <ahto.exe> <out-dir>}"
exe="${2:?usage: msi.sh <version> <ahto.exe> <out-dir>}"
out="${3:?usage: msi.sh <version> <ahto.exe> <out-dir>}"
[ -f "$exe" ] || { echo "msi.sh: $exe is not a file" >&2; exit 1; }
# The licence files installed beside ahto.exe; scripts/build.sh wrote the third-party one.
license="$(dirname "$0")/../LICENSE"
notice="$(dirname "$0")/../NOTICE"
third_party="$(dirname "$exe")/licences/$(basename "$exe" .exe)/THIRD_PARTY_LICENSES.txt"
for f in "$license" "$notice" "$third_party"; do
	[ -f "$f" ] || { echo "msi.sh: $f is not a file" >&2; exit 1; }
done
command -v wix >/dev/null 2>&1 || { echo "msi.sh: the wix tool is not on PATH (dotnet tool install --global wix)" >&2; exit 1; }

v="$(msi_version "$version")"
mkdir -p "$out"
msi="$out/${asset_prefix}-windows-amd64${windows_msi_ext}"
wix build -arch x64 -d "Version=$v" -d "ProductCode=$(msi_product_code "$v")" -d "AhtoExe=$exe" \
	-d "License=$license" -d "Notice=$notice" -d "ThirdParty=$third_party" \
	-o "$msi" "$here/ahto.wxs"
echo "msi.sh: wrote $msi (version $v)"
