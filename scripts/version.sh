#!/bin/sh
# Prints the version stamped into the binary: the git tag when the commit has one,
# else "<last tag or commit>-<n>-g<commit>", with "-dirty" when files are changed.
# Outside a git checkout it prints "dev". AHTO_VERSION, when set, wins (a deploy builds
# from a copy without .git).
set -eu
if [ -n "${AHTO_VERSION:-}" ]; then
	echo "$AHTO_VERSION"
	exit 0
fi
git describe --tags --always --dirty 2>/dev/null || echo dev
