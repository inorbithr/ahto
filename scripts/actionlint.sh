#!/usr/bin/env bash
# actionlint.sh type-checks every workflow under .github/workflows with the jactionlint pinned in
# mise.toml (`mise run actionlint`, the actionlint entry of ci/checks.json; #792). jactionlint is
# the maintained fork of actionlint (the mise registry deprecated actionlint for it, #808): it keeps
# actionlint's checks and reads the same expressions. zizmor is a security audit and skips
# expressions it cannot parse, so an undefined function such as replace() in an expression (#787)
# passed every check until a tag push. It fails on any correctness finding.
#
# The correctness profile is what actionlint checks; the default profile adds policy rules
# (timeouts, concurrency) and security rules that zizmor already covers, so they stay off here.
# The rule IDs shellcheck and pyflakes are ignored so the verdict does not depend on what the
# machine has installed (the CI image and a Mac differ); this check is about expressions and
# workflow syntax.
set -euo pipefail
cd "$(dirname "$0")/.."

found="$(command -v jactionlint)" || { echo "jactionlint is not installed (mise run actionlint installs it)" >&2; exit 1; }
# A mise shim is the mise binary under another name: hashing it would check mise, not jactionlint
# (and mise picks the tool at run time). Refuse it before hashing; `mise run actionlint` puts the
# real binary first on PATH. The hash below is of the resolved file, never of a link to it.
real="$(realpath "$found" 2>/dev/null || readlink -f "$found" 2>/dev/null || echo "$found")"
case "$found" in */shims/*) shim=1 ;; *) shim= ;; esac
[ "$(basename "$real")" = mise ] && shim=1
if [ -n "$shim" ]; then
  echo "jactionlint resolves to the mise shim: run it through mise (mise run actionlint)" >&2
  exit 1
fi

# mise cannot lock the github backend (mise.lock has no entry, so mise checks no checksum), so the
# binary is checked here. Each hash is the sha256 of the jactionlint binary inside the 2.7.0 release
# archive for that platform; the archive was checked against jactionlint_2.7.0_checksums.txt
# (2026-12-04). Any other binary, or a platform not listed, fails. Bump the pin with the version.
case "$(uname -s)-$(uname -m)" in
  Darwin-arm64) want=36d9f891e68cf806e4fd95f0fd4acef8a5bd48d84fa2e67e460048d8d180c3dd ;;
  Darwin-x86_64) want=5a5264aac59b67b62d361d9d8ee6bc3ad6ba121f6a60798c19baf46fe2f0cdee ;;
  Linux-x86_64) want=16db0348ce20d88c48b11ec672227b95be0831aafb1af6b7689517ba47dcd1c4 ;;
  Linux-aarch64) want=0f564f1cd0ef0234cdc816d288678a7f31fb4b64d81ef5efcfbd08468be4b51a ;;
  *) echo "no pinned jactionlint 2.7.0 hash for $(uname -s)-$(uname -m)" >&2; exit 1 ;;
esac
if command -v sha256sum >/dev/null; then got=$(sha256sum "$real" | cut -d' ' -f1)
else got=$(shasum -a 256 "$real" | cut -d' ' -f1); fi
[ "$got" = "$want" ] || { echo "jactionlint binary does not match the pinned 2.7.0 release (sha256 $got)" >&2; exit 1; }

exec "$real" --profile correctness --no-hints -i '^(shellcheck|pyflakes)$' .github/workflows/*.yml
