#!/bin/sh
# Builds ahto into dist/.
#
#   scripts/build.sh                          dist/ahto for this machine
#   scripts/build.sh linux/amd64 linux/arm64  dist/ahto-<os>-<arch> per target, and
#                                             dist/SHA256SUMS
#
# The binaries are static (CGO_ENABLED=0) and reproducible: -trimpath removes local
# paths, -buildvcs=false keeps git state out, and the only stamped value is the version.
set -eu

cd "$(dirname "$0")/.."
version="$(scripts/version.sh)"
ldflags="-s -w -X main.version=${version}"

build() { # build <output> : uses GOOS and GOARCH from the environment
	CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags "$ldflags" -o "$1" ./entrypoint
	echo "built $1 (${version})"
}

mkdir -p dist

if [ "$#" -eq 0 ]; then
	build dist/ahto
	exit 0
fi

names=""
for target in "$@"; do
	os="${target%/*}"
	arch="${target#*/}"
	name="ahto-${os}-${arch}"
	GOOS="$os" GOARCH="$arch" build "dist/${name}"
	names="${names} ${name}"
done

cd dist
if command -v sha256sum >/dev/null 2>&1; then
	# shellcheck disable=SC2086
	sha256sum $names >SHA256SUMS
else
	# shellcheck disable=SC2086
	shasum -a 256 $names >SHA256SUMS
fi
echo "wrote dist/SHA256SUMS"
