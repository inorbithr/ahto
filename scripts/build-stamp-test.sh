#!/usr/bin/env bash
# Proof for lib/build-stamp.sh and build-line-check.sh, in a throwaway repository: on CI a changed
# mise.lock leaves the commit clean and any other changed file does not; on a person's machine
# both make it -dirty. The check passes the right build line and refuses -dirty and the wrong origin.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/lib/build-stamp.sh
. "$here/lib/build-stamp.sh"
t="$(mktemp -d)"
trap 'rm -rf "$t"' EXIT
cd "$t"
git init -q .
echo a >mise.lock
echo a >code.go
git add .
git -c user.name=test -c user.email=test@example.invalid -c commit.gpgsign=false commit -qm test
head="$(git rev-parse HEAD)"

is() { # <what> <got> <want>
  [ "$2" = "$3" ] || { echo "FAIL: $1: got '$2', want '$3'" >&2; exit 1; }
}
stamp() { GITHUB_ACTIONS="$1" build_commit; }

is "clean, ci" "$(stamp true)" "$head"
is "clean, local" "$(stamp '')" "$head"
echo b >mise.lock
is "mise.lock changed, ci" "$(stamp true)" "$head"
is "mise.lock changed, local" "$(stamp '')" "$head-dirty"
echo b >code.go
is "code changed, ci" "$(stamp true)" "$head-dirty"
is "outside a checkout" "$(cd / && GIT_CEILING_DIRECTORIES=/ stamp true)" ""
is "origin, ci" "$(GITHUB_ACTIONS=true build_origin)" ci
is "origin, local" "$(GITHUB_ACTIONS='' build_origin)" local

says() { printf '#!/bin/sh\necho "ahto version v1.2.3"\necho "build         %s"\n' "$1" >fake; chmod +x fake; }
check() { GITHUB_ACTIONS=true "$here/build-line-check.sh" ./fake >/dev/null 2>&1; }
says "${head:0:12} ci"
check || { echo "FAIL: the right build line was refused" >&2; exit 1; }
for bad in "${head:0:12}-dirty ci" "${head:0:12} local" "unknown ci"; do
  says "$bad"
  if check; then echo "FAIL: '$bad' passed" >&2; exit 1; fi
done
echo "build-stamp: ok"
