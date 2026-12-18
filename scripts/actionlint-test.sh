#!/usr/bin/env bash
# Proof for actionlint.sh: a jactionlint that is a mise shim (a link to a binary named mise, or a
# file under a shims directory) is refused before any hash is made, and a binary that is neither
# gets as far as the pinned hash check (which it fails: it is not the pinned release).
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
t="$(mktemp -d)"
trap 'rm -rf "$t"' EXIT
want="jactionlint resolves to the mise shim"

# 1. a symlink to a file named mise, as mise's shims are
mkdir "$t/a"
mkdir "$t/m" && printf '#!/bin/sh\nexit 0\n' >"$t/m/mise" && chmod +x "$t/m/mise"
ln -s "$t/m/mise" "$t/a/jactionlint"
if out="$(PATH="$t/a:$PATH" "$here/actionlint.sh" 2>&1)"; then echo "FAIL: a symlink to mise was accepted" >&2; exit 1; fi
case "$out" in *"$want"*) ;; *) echo "FAIL: the symlink case said: $out" >&2; exit 1 ;; esac

# 2. a plain file in a shims directory
mkdir -p "$t/x/shims"
printf '#!/bin/sh\nexit 0\n' >"$t/x/shims/jactionlint" && chmod +x "$t/x/shims/jactionlint"
if out="$(PATH="$t/x/shims:$PATH" "$here/actionlint.sh" 2>&1)"; then echo "FAIL: a shims file was accepted" >&2; exit 1; fi
case "$out" in *"$want"*) ;; *) echo "FAIL: the shims case said: $out" >&2; exit 1 ;; esac

# 3. a real file somewhere else is not called a shim: it fails on the pinned hash instead
mkdir "$t/b"
printf '#!/bin/sh\nexit 0\n' >"$t/b/jactionlint" && chmod +x "$t/b/jactionlint"
if out="$(PATH="$t/b:$PATH" "$here/actionlint.sh" 2>&1)"; then echo "FAIL: an unpinned binary was accepted" >&2; exit 1; fi
case "$out" in *"does not match the pinned"*|*"no pinned jactionlint"*) ;; *) echo "FAIL: the plain case said: $out" >&2; exit 1 ;; esac
echo "actionlint-test: ok"
