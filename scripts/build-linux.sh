#!/bin/sh
# Builds one Linux target (linux/amd64 or linux/arm64) the way a release does: in the pinned
# Alpine Go image (BUILD_IMAGE), statically linked against musl, with mimalloc over musl's malloc
# (atlas/adr/0008). The release job (.github/workflows/release.yml) and the build check
# (.github/workflows/build-check.yml) both run this, so one recipe is tested and shipped.
# The mimalloc package is named with its major and its version: plain mimalloc-dev follows the
# Alpine release of the image and became mimalloc v3 in Alpine 3.25, whose library carries no
# MIMALLOC_ name for the guard in scripts/build.sh to find (2026-12-11, release rehearsal
# 48696977750). The same line is in deploy/docker/Dockerfile.
# Usage: BUILD_IMAGE=<image> scripts/build-linux.sh linux/amd64
set -eu
cd "$(dirname "$0")/.."
TARGET="${1:?usage: build-linux.sh linux/amd64|linux/arm64}"
: "${BUILD_IMAGE:?BUILD_IMAGE is the pinned Alpine Go image}"
export TARGET
docker run --rm --security-opt no-new-privileges -v "$PWD:/src" -w /src -e TARGET -e AHTO_VERSION -e AHTO_BUNDLE_KEY -e AHTO_GOOGLE_CLIENT_SECRET -e GITHUB_ACTIONS -e AHTO_STATIC=1 -e AHTO_MALLOC_LIB=/usr/lib/libmimalloc.a \
	-e HOST_UID="$(id -u)" -e HOST_GID="$(id -g)" "$BUILD_IMAGE" sh -ec '
		apk add --no-cache build-base git mimalloc2-dev=2.5.2-r0
		git config --global --add safe.directory /src
		scripts/build.sh "$TARGET"
		chown -R "$HOST_UID:$HOST_GID" dist src/webui/dist'
