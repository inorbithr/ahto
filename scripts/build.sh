#!/bin/sh
# Builds ahto into dist/.
#
#   scripts/build.sh                          dist/ahto for this machine
#   scripts/build.sh linux/amd64 linux/arm64  dist/ahto-<os>-<arch> per target, and
#                                             dist/SHA256SUMS
#
# ahto is one binary (atlas/adr/0008). `mise install` runs this script after the tools.
#
# The binary is built with cgo (CGO_ENABLED=1), for DuckDB and the native code
# to come (atlas/adr/0003), and is reproducible for a given C toolchain: -trimpath
# removes local paths, -buildvcs=false keeps git state out, and the only stamped value
# is the version. A target that is not this machine needs a C cross-compiler in CC,
# for example CC="zig cc -target x86_64-linux-gnu" for linux/amd64. It is built with
# -tags duckdb_arrow, so `ahto serve` answers /arrow/v1/ and `query export --format arrow`
# works; a plain `go build` leaves it out (atlas/rfc/0005).
#
# When ui/app/dist holds a built web app (`mise run ui:build`), it is copied into
# src/webui/dist and so built into the binary: `ahto serve` then answers it at / with the
# API also below /api (atlas/rfc/0002). Without it the binary serves the gateway alone.
set -eu

cd "$(dirname "$0")/.."
version="$(scripts/version.sh)"
ldflags="-s -w -X main.version=${version}"
# The publisher key `ahto bundle fetch` trusts with no argument (atlas/rfc/0044). Release
# builds set AHTO_BUNDLE_KEY (ed25519:<base64>, the public half); it is empty otherwise.
if [ -n "${AHTO_BUNDLE_KEY:-}" ]; then
	ldflags="${ldflags} -X github.com/inorbithr/ahto/cli.publisherKey=${AHTO_BUNDLE_KEY}"
fi

host="$(go env GOHOSTOS)/$(go env GOHOSTARCH)"

build() { # build <output> : uses GOOS and GOARCH from the environment
	# go build prints nothing until it is done, and a build with an empty cache compiles the
	# C of DuckDB's driver and the tree-sitter grammars: say so, or it looks stuck.
	echo "building $1 (${version}); with an empty Go build cache this takes a minute or more"
	CGO_ENABLED=1 go build -tags duckdb_arrow -trimpath -buildvcs=false -ldflags "$ldflags" -o "$1" ./entrypoint
	echo "built $1 (${version})"
}

mkdir -p dist

# The web app to embed: only the placeholder stays when there is no build.
find src/webui/dist -mindepth 1 -maxdepth 1 ! -name .keep -exec rm -rf {} +
if [ -f ui/app/dist/index.html ]; then
	cp -R ui/app/dist/. src/webui/dist/
	echo "embedded the web app from ui/app/dist"
fi

if [ "$#" -eq 0 ]; then
	build dist/ahto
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
