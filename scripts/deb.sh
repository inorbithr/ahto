#!/bin/sh
# Builds the .deb for one Linux release archive (atlas/adr/0008), with dpkg-deb only.
#
#   scripts/deb.sh v0.1.6 dist/ahto-linux-amd64.tar.gz dist     writes dist/ahto_0.1.6_amd64.deb
#
# The package holds /usr/bin/ahto, the static musl binary of the archive, so it has no
# dependencies and installs on any Debian or Ubuntu. The archive is the release's (the same
# bytes get.sh and the Homebrew formula install), checked by the caller against SHA256SUMS.
set -eu
tag="${1:?usage: deb.sh <tag> <ahto-linux-<arch>.tar.gz> <out-dir>}"
archive="${2:?usage: deb.sh <tag> <archive> <out-dir>}"
out="${3:?usage: deb.sh <tag> <archive> <out-dir>}"

name="$(basename "$archive" .tar.gz)" # ahto-linux-amd64
case "$name" in
ahto-linux-amd64) arch=amd64 ;;
ahto-linux-arm64) arch=arm64 ;;
*) echo "deb.sh: $archive is not a Linux release archive" >&2; exit 1 ;;
esac
# Debian versions start with a digit; a pre-release sorts before its release with a tilde.
version="$(echo "${tag#v}" | sed 's/-/~/')"

stage="$(mktemp -d)"
trap 'rm -rf "$stage"' EXIT
mkdir -p "$stage/pkg/usr/bin" "$stage/pkg/DEBIAN" "$out"
tar -xzf "$archive" -C "$stage" "$name/ahto"
install -m 0755 "$stage/$name/ahto" "$stage/pkg/usr/bin/ahto"
size="$(du -sk "$stage/pkg/usr" | cut -f1)"
cat >"$stage/pkg/DEBIAN/control" <<CTL
Package: ahto
Version: $version
Architecture: $arch
Maintainer: ahto <noreply@ahto.dev>
Installed-Size: $size
Section: devel
Priority: optional
Homepage: https://ahto.dev
Description: ask questions of your code with SQL
 ahto crawls git repositories into a local lake and answers questions about them
 over SQL, the command line, a web app and MCP. One static binary, no dependencies.
CTL
dpkg-deb --root-owner-group -Zgzip --build "$stage/pkg" "$out/ahto_${version}_${arch}.deb" >/dev/null
echo "$out/ahto_${version}_${arch}.deb"
