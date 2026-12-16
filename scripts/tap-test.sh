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
for line in 'PRD: 0011' 'Implements: RFC 0054' 'ADR: 0008'; do
  grep -qx "$line" "$t/body" || { echo "FAIL: the PR body lacks the trailer '$line'" >&2; exit 1; }
done
grep -q '^Monitors: none (' "$t/body" || { echo "FAIL: the PR body lacks the Monitors line" >&2; exit 1; }
# The formula states its version only for a pre-release, right after homepage and before license
# (#1436: a URL .../v0.2.2-rc.1/ahto-linux-arm64.tar.gz was read as version 64). A final tag has
# none: brew audit calls it redundant with the URL.
for tag in v0.2.2-rc.1 v0.2.2; do
  "$here/formula.sh" "$tag" "$sums" >"$t/ahto.rb" || { echo "FAIL: formula.sh failed for $tag" >&2; exit 1; }
  if grep -q '@' "$t/ahto.rb"; then echo "FAIL: $tag formula keeps a placeholder" >&2; exit 1; fi
  case "$tag" in
  *-*)
    [ "$(grep -c '^  version "' "$t/ahto.rb")" = 1 ] || { echo "FAIL: $tag formula needs exactly one version line" >&2; exit 1; }
    [ "$(sed -n 's/^  version "\([^"]*\)".*/\1/p' "$t/ahto.rb")" = "${tag#v}" ] || { echo "FAIL: $tag formula version is not ${tag#v}" >&2; exit 1; }
    [ "$(grep -n '^  homepage ' "$t/ahto.rb" | cut -d: -f1)" -lt "$(grep -n '^  version ' "$t/ahto.rb" | cut -d: -f1)" ] || { echo "FAIL: $tag version is before homepage" >&2; exit 1; }
    [ "$(grep -n '^  version ' "$t/ahto.rb" | cut -d: -f1)" -lt "$(grep -n '^  license ' "$t/ahto.rb" | cut -d: -f1)" ] || { echo "FAIL: $tag version is not before license" >&2; exit 1; }
    ;;
  *) if grep -q '^  version ' "$t/ahto.rb"; then echo "FAIL: $tag formula must have no version line" >&2; exit 1; fi ;;
  esac
  if command -v ruby >/dev/null 2>&1; then ruby -c "$t/ahto.rb" >/dev/null || { echo "FAIL: $tag formula is not valid ruby" >&2; exit 1; }; fi
  # Homebrew's own style rules (study 0067: v0.2.3 broke the tap on a version line after license).
  # Runs only where brew exists; CI's ubuntu-latest has none, so there the step is skipped.
  if command -v brew >/dev/null 2>&1; then
    mkdir -p "$t/style-$tag/Formula" && cp "$t/ahto.rb" "$t/style-$tag/Formula/ahto.rb"
    brew style "$t/style-$tag/Formula/ahto.rb" >"$t/style.out" 2>&1 || { cat "$t/style.out" >&2; echo "FAIL: brew style rejects the $tag formula" >&2; exit 1; }
  else
    echo "tap-test.sh: brew style skipped for $tag (brew not found)"
  fi
done
echo "tap-test.sh: ok"
