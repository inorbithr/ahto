#!/usr/bin/env bash
# Proof for tap.sh: a token the tap refuses (HTTP 403) fails with a message that names the step
# and the secret AHTO_TAP_TOKEN, never a value; a working tap proposes the formula. gh is a stub.
# shellcheck disable=SC1091,SC2154
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
t="$(mktemp -d)"
trap 'rm -rf "$t"' EXIT
mkdir "$t/bin"
cat >"$t/bin/gh" <<'STUB'
#!/bin/sh
echo "$*" >>"$STUB_LOG"
case "$*" in *"pr create"*) for a in "$@"; do [ "$prev" = --body-file ] && cp "$a" "$STUB_BODY"; prev="$a"; done ;; esac
if [ "${STUB_MODE:-ok}" = deny ]; then echo "gh: Resource not accessible by personal access token (HTTP 403)" >&2; exit 1; fi
case "$*" in
*"git/ref/heads/main"*) echo 0123456789abcdef ;;
*"git/ref/heads/ahto-"*) exit 1 ;;
*"pr list"*) ;;
esac
exit 0
STUB
chmod +x "$t/bin/gh"
sums="$t/SHA256SUMS"
. "$here/assets.txt"
: >"$sums"
for target in darwin-arm64 darwin-amd64 linux-arm64 linux-amd64; do
  echo "0000000000000000000000000000000000000000000000000000000000000000  $asset_prefix-$target$archive_ext" >>"$sums"
done
export PATH="$t/bin:$PATH" STUB_LOG="$t/calls" STUB_BODY="$t/body" GH_TOKEN=secret-token-value
: >"$t/calls"
tap="$here/tap.sh"

if STUB_MODE=deny "$tap" v0.1.9 "$sums" >"$t/out" 2>"$t/err"; then echo "FAIL: a refused token passed" >&2; exit 1; fi
grep -q 'read main of' "$t/err" || { echo "FAIL: the failing step is not named" >&2; exit 1; }
grep -q 'HTTP 403' "$t/err" || { echo "FAIL: gh's reason is missing" >&2; exit 1; }
grep -q 'AHTO_TAP_TOKEN' "$t/err" || { echo "FAIL: the secret name is missing" >&2; exit 1; }
if grep -q 'secret-token-value' "$t/out" "$t/err"; then echo "FAIL: a value was printed" >&2; exit 1; fi

: >"$t/calls"
STUB_MODE=ok "$tap" v0.1.9 "$sums" >"$t/out" 2>"$t/err" || { cat "$t/err" >&2; echo "FAIL: a working tap failed" >&2; exit 1; }
grep -q 'proposed ahto v0.1.9' "$t/out" || { echo "FAIL: no success line" >&2; exit 1; }
grep -q 'pr create' "$t/calls" || { echo "FAIL: no pull request opened" >&2; exit 1; }
grep -q '^Docs in inorbithr/ahto: PRD: .*RFC .*ADR: ' "$t/body" || { echo "FAIL: the PR body lacks the Docs line" >&2; exit 1; }
grep -q '^Monitors: none (' "$t/body" || { echo "FAIL: the PR body lacks the Monitors line" >&2; exit 1; }
echo "tap-test.sh: ok"
