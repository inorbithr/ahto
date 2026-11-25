#!/bin/sh
# Builds ahto into dist/.
#
#   scripts/build.sh                          dist/ahto and dist/ahto-engine for this machine
#   scripts/build.sh linux/amd64 linux/arm64  dist/ahto-<os>-<arch> and
#                                             dist/ahto-engine-<os>-<arch> per target, and
#                                             dist/SHA256SUMS
#
# ahto is two binaries that ship together: ahto-engine is every command (DuckDB, cgo),
# and ahto is a small front built from the standard library alone that answers a cached
# `files` listing itself and runs the engine next to it for everything else
# (atlas/studies/0008).
#
# The binaries are built with cgo (CGO_ENABLED=1), for DuckDB and the native code
# to come (atlas/adr/0003), and are reproducible for a given C toolchain: -trimpath
# removes local paths, -buildvcs=false keeps git state out, and the only stamped value
# is the version. A target that is not this machine needs a C cross-compiler in CC,
# for example CC="zig cc -target x86_64-linux-gnu" for linux/amd64. They are built with
# -tags duckdb_arrow, so `ahto serve` answers /arrow/v1/ and `query export --format arrow`
# works; a plain `go build` leaves them out (atlas/rfc/0005).
set -eu

cd "$(dirname "$0")/.."
version="$(scripts/version.sh)"
ldflags="-s -w -X main.version=${version}"

host="$(go env GOHOSTOS)/$(go env GOHOSTARCH)"

build() { # build <front> <engine> : uses GOOS and GOARCH from the environment
	CGO_ENABLED=1 go build -tags duckdb_arrow -trimpath -buildvcs=false -ldflags "$ldflags" -o "$2" ./entrypoint/engine
	CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags "$ldflags" -o "$1" ./entrypoint
	echo "built $1 and $2 (${version})"
}

mkdir -p dist

if [ "$#" -eq 0 ]; then
	build dist/ahto dist/ahto-engine
	exit 0
fi

names=""
for target in "$@"; do
	os="${target%/*}"
	arch="${target#*/}"
	name="ahto-${os}-${arch}"
	if [ "$target" != "$host" ] && [ -z "${CC:-}" ]; then
		echo "cross-building ${target} on ${host} needs CC, e.g. CC=\"zig cc -target x86_64-linux-gnu\"" >&2
		exit 1
	fi
	GOOS="$os" GOARCH="$arch" build "dist/${name}" "dist/ahto-engine-${os}-${arch}"
	names="${names} ${name} ahto-engine-${os}-${arch}"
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
