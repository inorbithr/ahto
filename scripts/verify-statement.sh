#!/usr/bin/env bash
# Check a signed release statement with an ahto build that trusts the key it was meant to be
# signed with (RFC 0054): the one check of the `sign` job (the linux-amd64 binary it just built,
# which embeds vars.AHTO_BUNDLE_KEY) and of `rehearse-sign` (a test build that trusts a throwaway key).
#   scripts/verify-statement.sh <ahto binary> <dist dir> <tag>
# It needs the public half only. A refusal says the compiled public key and AHTO_PUBLISH_KEY are
# not one pair, because that is what a statement signed here and refused by this build means;
# ahto's own message follows it, so a tag or a hash fault reads there.
set -euo pipefail
bin="${1:?usage: verify-statement.sh <ahto binary> <dist dir> <tag>}"
dir="${2:?usage: verify-statement.sh <ahto binary> <dist dir> <tag>}"
tag="${3:?usage: verify-statement.sh <ahto binary> <dist dir> <tag>}"
if ! out="$("$bin" upgrade --verify-only --from "$dir" --version "$tag" 2>&1)"; then
  printf '%s\n' "$out" >&2
  echo "::error::the statement just signed for $tag was refused by the binary that will ship it: the compiled public key (vars.AHTO_BUNDLE_KEY) and AHTO_PUBLISH_KEY are not one pair"
  exit 1
fi
printf '%s\n' "$out"
