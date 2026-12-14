#!/usr/bin/env bash
# Check a signed release statement with an ahto build that trusts the key it was meant to be
# signed with (RFC 0054): the one check of the `sign` job (the linux-amd64 binary it just built,
# which embeds vars.AHTO_BUNDLE_KEY) and of `rehearse-sign` (a test build that trusts a throwaway key).
#   scripts/verify-statement.sh <ahto binary> <dist dir> <tag>
# It needs the public half only. Everything it says goes to stderr, ahto's own words first.
#   exit 0  the statement verified
#   exit 1  ahto refused the signature (src/upgrade/statement.go: "is not from a key this ahto
#           trusts"): the compiled public key and AHTO_PUBLISH_KEY are not one pair
#   exit 2  any other failure (a crash, a bad flag, a missing file, a wrong tag or hash): the
#           verify could not run to a verdict on the pair
set -euo pipefail
bin="${1:?usage: verify-statement.sh <ahto binary> <dist dir> <tag>}"
dir="${2:?usage: verify-statement.sh <ahto binary> <dist dir> <tag>}"
tag="${3:?usage: verify-statement.sh <ahto binary> <dist dir> <tag>}"
refusal='is not from a key this ahto trusts'
if out="$("$bin" upgrade --verify-only --from "$dir" --version "$tag" 2>&1)"; then
  printf '%s\n' "$out"
  exit 0
fi
printf '%s\n' "$out" >&2
case "$out" in
  *"$refusal"*)
    echo "::error::the statement just signed for $tag was refused by the binary that will ship it: the compiled public key (vars.AHTO_BUNDLE_KEY) and AHTO_PUBLISH_KEY are not one pair" >&2
    exit 1 ;;
  *)
    echo "::error::the verify could not run to a verdict on the key pair for $tag (see ahto's message above)" >&2
    exit 2 ;;
esac
