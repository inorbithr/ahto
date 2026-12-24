#!/bin/sh
# Builds the .deb for one Linux release archive (atlas/adr/0008), with dpkg-deb only.
#
#   scripts/deb.sh v0.1.6 dist/<archive> dist     writes dist/ahto_0.1.6_<arch>.deb
#   <archive> is a Linux archive named by scripts/assets.txt (ahto-linux-amd64.tar.gz today)
#
# The package holds /usr/bin/ahto, the static musl binary of the archive, and the archive's licence
# files in /usr/share/doc/ahto, so it has no
# hard dependencies and installs on any Debian or Ubuntu (git is only recommended: crawl needs it).
# The archive is the release's (the same bytes get.sh and the Homebrew formula install); the
# caller checks it against SHA256SUMS first (the apt job does). The .deb is reproducible: file
# times are clamped to SOURCE_DATE_EPOCH, default the commit time of HEAD (the tag's commit in
# the release run), so a rerun of one tag builds the same bytes.
set -eu
# shellcheck source=assets.txt
. "$(dirname "$0")/assets.txt"
tag="${1:?usage: deb.sh <tag> <linux archive, see scripts/assets.txt> <out-dir>}"
archive="${2:?usage: deb.sh <tag> <archive> <out-dir>}"
out="${3:?usage: deb.sh <tag> <archive> <out-dir>}"

"$(cd "$(dirname "$0")" && pwd)/checktag.sh" "$tag"

name="$(basename "$archive" "$archive_ext")" # ahto-linux-amd64
case "$name" in
"$asset_prefix"-linux-amd64) arch=amd64 ;;
"$asset_prefix"-linux-arm64) arch=arm64 ;;
*) echo "deb.sh: $archive is not a Linux release archive" >&2; exit 1 ;;
esac
# Debian versions start with a digit; a pre-release sorts before its release with a tilde.
version="$(echo "${tag#v}" | sed 's/-/~/')"

SOURCE_DATE_EPOCH="${SOURCE_DATE_EPOCH:-$(git log -1 --format=%ct)}"
export SOURCE_DATE_EPOCH

stage="$(mktemp -d)"
trap 'rm -rf "$stage"' EXIT
mkdir -p "$stage/pkg/usr/bin" "$stage/pkg/DEBIAN" "$out"
tar -xf "$archive" -C "$stage" "$name/$archive_entry" "$name/LICENSE" "$name/NOTICE" "$name/THIRD_PARTY_LICENSES.txt"
mkdir -p "$stage/pkg/usr/share/doc/ahto"
install -m 0644 "$stage/$name/LICENSE" "$stage/$name/NOTICE" "$stage/$name/THIRD_PARTY_LICENSES.txt" "$stage/pkg/usr/share/doc/ahto/"
install -m 0755 "$stage/$name/$archive_entry" "$stage/pkg/usr/bin/ahto"
find "$stage/pkg" -exec touch -h -d "@$SOURCE_DATE_EPOCH" {} +
size="$(du -sk "$stage/pkg/usr" | cut -f1)"
cat >"$stage/pkg/DEBIAN/control" <<CTL
Package: ahto
Version: $version
Architecture: $arch
Maintainer: ahto <noreply@ahto.dev>
Installed-Size: $size
Recommends: git
Section: devel
Priority: optional
Homepage: https://ahto.dev
Description: ask questions of your code with SQL
 ahto crawls git repositories into a local lake and answers questions about them
 over SQL, the command line, a web app and MCP. One static binary; crawling runs git.
CTL
dpkg-deb --root-owner-group -Zgzip --build "$stage/pkg" "$out/ahto_${version}_${arch}.deb" >/dev/null
echo "$out/ahto_${version}_${arch}.deb"
