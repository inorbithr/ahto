#!/bin/sh
# Refuses a binary whose `version` does not name this checkout's commit, unchanged, and who built
# it: the line "build  <12 characters of the commit> <ci|local>". The release jobs run it on every
# full binary they can execute, so a release never says -dirty, or local, again (atlas/adr/0008).
# The light binary prints no such line.
# Usage: scripts/build-line-check.sh dist/ahto-darwin-arm64
set -eu
bin="${1:?usage: build-line-check.sh <ahto binary>}"
# shellcheck source=scripts/lib/build-stamp.sh disable=SC1091
. "$(dirname "$0")/lib/build-stamp.sh"
want="$(git rev-parse HEAD | cut -c1-12) $(build_origin)"
got="$("$bin" version | tr -d '\r' | sed -n 's/^build  *//p')"
if [ "$got" != "$want" ]; then
	echo "$bin says build '$got', want '$want'" >&2
	git status --short --untracked-files=no >&2
	exit 1
fi
echo "$bin: build $got"
