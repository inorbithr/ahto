#!/bin/sh
# Builds ahto into dist/.
#
#   scripts/build.sh                          dist/ahto for this machine
#   scripts/build.sh linux/amd64 linux/arm64  dist/ahto-<os>-<arch> per target, packed as
#                                             dist/ahto-<os>-<arch>.tar.gz (one file,
#                                             ahto-<os>-<arch>/ahto), and dist/SHA256SUMS
#                                             over the archives and the raw binaries: the
#                                             release assets (the raw ones only for the transition)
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
# AHTO_STATIC=1 links the binary statically (for Linux, in an Alpine container: musl), so
# one file runs on any Linux, old glibc and musl alike. DuckDB's prebuilt libraries call four
# glibc-only functions; scripts/musl-shim.c supplies them (atlas/adr/0008). musl gives a thread
# 128 KiB of stack by default, too little for DuckDB's workers, so the link sets it to 8 MiB
# (AHTO_STACK_SIZE, in bytes) as glibc's default is; musl reads it from the binary.
# musl's malloc is slow under DuckDB's many threads (a crawl took 2.3x as long as on glibc), so the
# release links mimalloc over it: AHTO_MALLOC_LIB=/usr/lib/libmimalloc.a (apk add mimalloc-dev);
# --allow-multiple-definition lets its operator new win over libstdc++'s (atlas/adr/0008).
#
# When ui/app/dist holds a built web app (`mise run ui:build`), it is copied into
# src/webui/dist and so built into the binary: `ahto serve` then answers it at / with the
# API also below /api (atlas/rfc/0002). Without it the binary serves the gateway alone.
set -eu

cd "$(dirname "$0")/.."
# The asset layout: asset_prefix, archive_ext, archive_entry (also read by get.sh and upgrade).
. scripts/assets.txt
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
	if [ "${AHTO_STATIC:-}" = 1 ]; then
		# --allow-multiple-definition is global and the first definition wins silently, so a
		# missing library or a changed link order would build fine and leave musl's slow malloc
		# in: check the file now and the binary after the build.
		if [ -n "${AHTO_MALLOC_LIB:-}" ] && [ ! -f "$AHTO_MALLOC_LIB" ]; then
			echo "AHTO_MALLOC_LIB=$AHTO_MALLOC_LIB does not exist (apk add mimalloc-dev)" >&2
			exit 1
		fi
		shim="$(mktemp -d)/musl-shim.o"
		${CC:-cc} -c -O2 -o "$shim" scripts/musl-shim.c
		CGO_ENABLED=1 go build -tags duckdb_arrow -trimpath -buildvcs=false \
			-ldflags "$ldflags -linkmode external -extldflags \"-static -Wl,--gc-sections -Wl,-z,stack-size=${AHTO_STACK_SIZE:-8388608} $shim ${AHTO_MALLOC_LIB:+-Wl,--allow-multiple-definition $AHTO_MALLOC_LIB}\"" -o "$1" ./entrypoint
		rm -rf "$(dirname "$shim")"
		# mimalloc reads MIMALLOC_* environment variables, and those names survive the strip.
		if [ -n "${AHTO_MALLOC_LIB:-}" ] && ! strings "$1" | grep -q MIMALLOC_; then
			echo "$1 does not contain mimalloc: the allocator override did not link" >&2
			exit 1
		fi
	else
		CGO_ENABLED=1 go build -tags duckdb_arrow -trimpath -buildvcs=false -ldflags "$ldflags" -o "$1" ./entrypoint
	fi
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
	name="${asset_prefix}-${os}-${arch}"
	if [ "$target" != "$host" ] && [ -z "${CC:-}" ]; then
		echo "cross-building ${target} on ${host} needs CC, e.g. CC=\"zig cc -target x86_64-linux-gnu\"" >&2
		exit 1
	fi
	GOOS="$os" GOARCH="$arch" build "dist/${name}"
	# The release asset is an archive holding one file, <name>/<archive_entry> (scripts/get.sh
	# and `ahto upgrade` read it). The raw binary stays in dist/ and is published too, for
	# the transition: ahto v0.1.5 and older upgrade by the raw name (atlas/adr/0018).
	stage="$(mktemp -d)"
	mkdir "${stage}/${name}"
	cp "dist/${name}" "${stage}/${name}/${archive_entry}"
	tar -C "$stage" -czf "dist/${name}${archive_ext}" "$name"
	rm -rf "$stage"
	echo "packed dist/${name}${archive_ext}"
	names="${names} ${name}${archive_ext} ${name}"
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
