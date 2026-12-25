#!/bin/sh
# Builds ahto into dist/.
#
#   AHTO_DIST=<dir>   write there instead of dist/ (scripts/build-race-test.sh builds into its own)
#   scripts/build.sh                          dist/ahto for this machine
#   scripts/build.sh linux/amd64 linux/arm64  dist/ahto-<os>-<arch> per target, packed as
#                                             dist/ahto-<os>-<arch>.tar.gz (ahto-<os>-<arch>/ with
#                                             ahto, LICENSE, NOTICE and the third-party licence
#                                             texts, THIRD_PARTY_LICENSES.txt), and dist/SHA256SUMS
#                                             over the archives and the raw binaries: the
#                                             release assets (the raw ones only for the transition)
#   scripts/build.sh windows/amd64            on a Windows machine (Git Bash, MinGW gcc on
#                                             PATH): dist/ahto-windows-amd64.zip holding
#                                             ahto-windows-amd64/ahto.exe and the same texts, and
#                                             dist/SHA256SUMS
#
#   AHTO_LIGHT=1 scripts/build.sh [targets]   the light build instead (tag ahto_light, no cgo, no
#                                             DuckDB: atlas/studies/0052): dist/ahto-light[-<os>-<arch>]
#                                             archives like the full ones and dist/SHA256SUMS-light.
#                                             It is static by construction, so any target builds on
#                                             any machine with no C compiler and no CC.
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
# release links mimalloc over it: AHTO_MALLOC_LIB=/usr/lib/libmimalloc.a (apk add mimalloc2-dev);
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
# What the binary says about itself (src/buildinfo, RFC 0054): who built it and from which commit.
# The channel is not stamped: the binary reads it from its version string, as `ahto upgrade`
# does. The commit is stamped here because -buildvcs=false leaves Go's own out; a changed
# tracked file adds -dirty (scripts/lib/build-stamp.sh).
. scripts/lib/build-stamp.sh
bi=github.com/inorbithr/ahto/src/buildinfo
ldflags="${ldflags} -X ${bi}.origin=$(build_origin)"
commit="$(build_commit)"
if [ -n "$commit" ]; then ldflags="${ldflags} -X ${bi}.commit=${commit}"; fi
# The publisher key `ahto bundle fetch` trusts with no argument (atlas/rfc/0044). Release
# builds set AHTO_BUNDLE_KEY (ed25519:<base64>, the public half; two keys separated by a comma
# while one is being replaced); it is empty otherwise. The same key verifies release statements.
if [ -n "${AHTO_BUNDLE_KEY:-}" ]; then
	# ed25519: then base64 only: the value goes into -ldflags, so no space or flag may pass.
	case "$AHTO_BUNDLE_KEY" in
	*[!A-Za-z0-9+/=:,]* | ed25519:) bad=1 ;;
	ed25519:?*) bad=0 ;;
	*) bad=1 ;;
	esac
	if [ "$bad" = 1 ]; then
		echo "AHTO_BUNDLE_KEY must be ed25519:<base64>, the public half of the publisher key" >&2
		exit 1
	fi
	ldflags="${ldflags} -X github.com/inorbithr/ahto/cli.publisherKey=${AHTO_BUNDLE_KEY}"
fi
# The secret of ahto's Google desktop sign-in app (atlas/rfc/0059, 2026-12-21). The release workflow
# sets AHTO_GOOGLE_CLIENT_SECRET from a CI secret; it goes into the binary with -X and is never in the
# repository, a log or an echo (nothing here prints ldflags). A build from source leaves it unset and
# uses identity.sso.google.client_secret_file.
if [ -n "${AHTO_GOOGLE_CLIENT_SECRET:-}" ]; then
	# Google's secret is letters, digits, - and _ only: the value goes into -ldflags, so no space or flag may pass.
	case "$AHTO_GOOGLE_CLIENT_SECRET" in
	*[!A-Za-z0-9_-]*)
		echo "AHTO_GOOGLE_CLIENT_SECRET has a character a Google client secret does not (the value is not shown)" >&2
		exit 1
		;;
	esac
	ldflags="${ldflags} -X github.com/inorbithr/ahto/src/identity.builtInGoogleSecret=${AHTO_GOOGLE_CLIENT_SECRET}"
fi
# The floor of `ahto upgrade` (RFC 0054): the commit time of this build, UTC. A release
# statement issued before it is older than this binary and is refused as a replay. Empty
# outside a git checkout (a deploy copy). A build that carries a key (AHTO_BUNDLE_KEY) must
# have a floor, or it would accept any old signed release: it stops here instead.
floor="$(TZ=UTC git log -1 --date=format-local:%Y-%m-%dT%H:%M:%SZ --format=%cd 2>/dev/null || true)"
if [ -n "${AHTO_BUNDLE_KEY:-}" ] && [ -z "$floor" ]; then
	echo "AHTO_BUNDLE_KEY is set but there is no git history to date this build by; ahto upgrade would have no replay floor. Build from a git checkout." >&2
	exit 1
fi
if [ -n "$floor" ]; then
	ldflags="${ldflags} -X github.com/inorbithr/ahto/cli.buildFloor=${floor}"
fi

host="$(go env GOHOSTOS)/$(go env GOHOSTARCH)"

build() { # build <output> : uses GOOS and GOARCH from the environment
	# go build prints nothing until it is done, and a build with an empty cache compiles the
	# C of DuckDB's driver and the tree-sitter grammars: say so, or it looks stuck.
	echo "building $1 (${version}); with an empty Go build cache this takes a minute or more"
	# Build to a temporary file next to the target and rename it over the target at the end:
	# a rename replaces the directory entry in one step, so a process that runs the old
	# dist/ahto keeps its inode and no writer ever has the target open (two builds in parallel,
	# or a build while a probe execs the binary, gave "text file busy", ETXTBSY, 2026-12-07).
	out="$1"
	set -- "$1.tmp.$$"
	trap "rm -f '$1'" EXIT
	if [ "${AHTO_STATIC:-}" = 1 ]; then
		# --allow-multiple-definition is global and the first definition wins silently, so a
		# missing library or a changed link order would build fine and leave musl's slow malloc
		# in: check the file now and the binary after the build.
		if [ -n "${AHTO_MALLOC_LIB:-}" ] && [ ! -f "$AHTO_MALLOC_LIB" ]; then
			echo "AHTO_MALLOC_LIB=$AHTO_MALLOC_LIB does not exist (apk add mimalloc2-dev)" >&2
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
		# macOS: ld64 drops unreferenced C code only with -dead_strip (the Linux build's
		# --gc-sections); it took 4 MB off the raw binary (atlas/adr/0008).
		if [ "$(go env GOOS)" = darwin ]; then
			ldflags="$ldflags -extldflags=-Wl,-dead_strip"
		fi
		CGO_ENABLED=1 go build -tags duckdb_arrow -trimpath -buildvcs=false -ldflags "$ldflags" -o "$1" ./entrypoint
		# Apple's linker signs arm64 output on its own, not x86_64, and the macOS smoke runs
		# `codesign --verify`: ad-hoc sign what does not verify, before the archive and the sums.
		if [ "$(go env GOOS)" = darwin ] && command -v codesign >/dev/null 2>&1 && ! codesign --verify "$1" 2>/dev/null; then
			codesign --force --sign - "$1"
		fi
	fi
	mv -f "$1" "$out"
	echo "built $out (${version})"
}

# build_light <output> : the tag ahto_light build (entrypoint/main_light.go), uses GOOS and GOARCH
# from the environment. CGO_ENABLED=0 makes it static; `mise run build:light` (in the CI gate)
# keeps DuckDB out of it.
build_light() {
	echo "building $1 (${version}, light)"
	out="$1"
	set -- "$1.tmp.$$" # a temporary file renamed over the target, as in build()
	trap "rm -f '$1'" EXIT
	CGO_ENABLED=0 go build -tags ahto_light -trimpath -buildvcs=false -ldflags "$ldflags" -o "$1" ./entrypoint
	if [ "$(go env GOOS)" = darwin ] && command -v codesign >/dev/null 2>&1 && ! codesign --verify "$1" 2>/dev/null; then
		codesign --force --sign - "$1"
	fi
	mv -f "$1" "$out"
	echo "built $out (${version}, light)"
}

# pack_zip <stage> <dir> <out.zip> zips <stage>/<dir> with whatever this machine has: zip, 7z
# (on GitHub's Windows runners) or Python.
pack_zip() {
	rm -f "$3"
	if command -v zip >/dev/null 2>&1; then
		(cd "$1" && zip -qr "$3" "$2")
	elif command -v 7z >/dev/null 2>&1; then
		(cd "$1" && 7z a -tzip -bso0 "$3" "$2")
	elif command -v python3 >/dev/null 2>&1; then
		(cd "$1" && python3 -m zipfile -c "$3" "$2")
	else
		echo "packing a .zip needs zip, 7z or python3" >&2
		exit 1
	fi
}

dist="${AHTO_DIST:-dist}"
mkdir -p "$dist"

# The web app to embed: only the placeholder stays when there is no build.
. scripts/lib/webui-sync.sh
sync_webui ui/app/dist src/webui/dist
if [ -f ui/app/dist/index.html ]; then echo "embedded the web app from ui/app/dist"; fi

if [ "${AHTO_LIGHT:-}" = 1 ]; then
	build=build_light
	prefix="$light_prefix"
	sums="$light_sums_name"
else
	build=build
	prefix="$asset_prefix"
	sums="$sums_name"
fi

if [ "$#" -eq 0 ]; then
	if [ "$build" = build_light ]; then
		if [ "$(go env GOOS)" = windows ]; then build_light "$dist/ahto-light.exe"; else build_light "$dist/ahto-light"; fi
		exit 0
	fi
	if [ "$(go env GOOS)" = windows ]; then build "$dist/ahto.exe"; else build "$dist/ahto"; fi
	exit 0
fi

names=""
for target in "$@"; do
	os="${target%/*}"
	arch="${target#*/}"
	name="${prefix}-${os}-${arch}"
	if [ "$build" = build ] && [ "$target" != "$host" ] && [ -z "${CC:-}" ]; then
		echo "cross-building ${target} on ${host} needs CC, e.g. CC=\"zig cc -target x86_64-linux-gnu\"" >&2
		exit 1
	fi
	# Windows: ahto.exe, packed as a .zip (what Windows unpacks without more tools). It has no
	# raw-binary asset: that one is only for ahto v0.1.5 and older, which never ran on Windows.
	exe=""
	ext="$archive_ext"
	entry="$archive_entry"
	if [ "$os" = windows ]; then
		exe=.exe
		ext="$windows_archive_ext"
		entry="$windows_archive_entry"
	fi
	GOOS="$os" GOARCH="$arch" $build "$dist/${name}${exe}"
	# The third-party licence texts of what this program holds (src/licences); a missing text
	# stops here. scripts/msi.sh takes the copy in dist/licences/.
	licences="$dist/licences/${name}/THIRD_PARTY_LICENSES.txt"
	clib=""
	if [ "$build" = build ] && [ "${AHTO_STATIC:-}" = 1 ]; then clib="-musl ${AHTO_MALLOC_LIB:+-mimalloc}"; fi
	# shellcheck disable=SC2086
	env -u GOOS -u GOARCH -u CGO_ENABLED go run ./src/licences -binary "$dist/${name}${exe}" -out "$licences" $clib
	# The release asset is an archive; scripts/get.sh, scripts/get.ps1 and `ahto upgrade` take
	# <name>/<entry> from it and leave the licence files. The raw binary stays in dist/ and, on Unix,
	# is published too, for the transition (atlas/adr/0018).
	stage="$(mktemp -d)"
	mkdir "${stage}/${name}"
	cp "$dist/${name}${exe}" "${stage}/${name}/${entry}"
	cp LICENSE NOTICE "$licences" "${stage}/${name}/"
	if [ "$os" = windows ]; then
		pack_zip "$stage" "$name" "$(cd "$dist" && pwd)/${name}${ext}"
		names="${names} ${name}${ext}"
	else
		tar -C "$stage" -czf "$dist/${name}${ext}" "$name"
		names="${names} ${name}${ext}"
		# the raw binary is for the full build's transition only (atlas/adr/0018)
		[ "$build" = build ] && names="${names} ${name}"
	fi
	rm -rf "$stage"
	echo "packed dist/${name}${ext}"
done

cd "$dist"
if command -v sha256sum >/dev/null 2>&1; then
	# shellcheck disable=SC2086
	sha256sum $names >"$sums"
else
	# shellcheck disable=SC2086
	shasum -a 256 $names >"$sums"
fi
echo "wrote dist/$sums"
