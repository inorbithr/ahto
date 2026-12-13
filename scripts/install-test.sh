#!/usr/bin/env bash
# install-test.sh proves scripts/install.sh without building: it puts a stub build.sh and a stub
# dist/ahto in a copy of the scripts, so no Go runs. The hook (no flags) installs nothing; an
# opt-in leaves a release alone, fills an empty slot, replaces an earlier dev build, and --force
# replaces a release. A package-managed copy (a Cellar path) is left alone. Run by `mise run install:test`.
set -euo pipefail
here=$(cd "$(dirname "$0")/.." && pwd)
fail() { echo "install-test.sh: $*" >&2; exit 1; }

# A real install-check needs the real binary: build only the CLI package once.
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
if [ -n "${AHTO_BIN:-}" ]; then cp "$AHTO_BIN" "$tmp/ahto-real"; else (cd "$here" && go build -o "$tmp/ahto-real" ./entrypoint) || fail "cannot build ahto"; fi

mkdir -p "$tmp/repo/scripts" "$tmp/repo/dist"
cp "$here/scripts/install.sh" "$here/scripts/get.sh" "$tmp/repo/scripts/"
printf '#!/bin/sh\nmkdir -p dist; cp %s dist/ahto\n' "$tmp/ahto-real" >"$tmp/repo/scripts/build.sh"
chmod +x "$tmp/repo/scripts/"*.sh

stub() { # stub <path> <version>: an ahto that prints a version
	mkdir -p "$(dirname "$1")"
	printf '#!/bin/sh\necho "ahto version %s"\n' "$2" >"$1"; chmod +x "$1"
}
inst() { # inst <dir> [args]: run install.sh into <dir>
	local d=$1; shift
	(cd "$tmp/repo" && env -u CI -u AHTO_INSTALL -u AHTO_INSTALL_FORCE AHTO_BIN_DIR="$d" HOME="$tmp/home" sh scripts/install.sh "$@" 2>&1)
}
ver() { "$1" --version 2>/dev/null | awk '{print $NF}'; }

# 1. The hook, no opt-in: nothing outside the clone, an empty slot stays empty.
mkdir -p "$tmp/home/.local/bin"
out=$(cd "$tmp/repo" && env -u CI -u AHTO_BIN_DIR -u AHTO_INSTALL HOME="$tmp/home" sh scripts/install.sh 2>&1)
[ ! -e "$tmp/home/.local/bin/ahto" ] || fail "the hook filled an empty slot"
case $out in *install:global*) ;; *) fail "no hint: $out" ;; esac
stub "$tmp/home/.local/bin/ahto" v9.9.9
(cd "$tmp/repo" && env -u CI -u AHTO_BIN_DIR HOME="$tmp/home" sh scripts/install.sh >/dev/null 2>&1)
[ "$(ver "$tmp/home/.local/bin/ahto")" = v9.9.9 ] || fail "the hook replaced a release"

# 2. Opt-in over a release: refused, with the reason; --force replaces it.
stub "$tmp/bin1/ahto" v9.9.9
out=$(inst "$tmp/bin1" --global)
case $out in *"release v9.9.9"*"--force"*) ;; *) fail "no refusal: $out" ;; esac
[ "$(ver "$tmp/bin1/ahto")" = v9.9.9 ] || fail "opt-in replaced a release"
inst "$tmp/bin1" --force >/dev/null
[ "$(ver "$tmp/bin1/ahto")" != v9.9.9 ] || fail "--force did not replace the release"

# 3. An empty slot is filled on opt-in; an earlier dev build is replaced.
inst "$tmp/bin2" --global >/dev/null
[ -x "$tmp/bin2/ahto" ] || fail "opt-in did not fill an empty slot"
stub "$tmp/bin3/ahto" v0.2.2-36-gabc1234-dirty
inst "$tmp/bin3" --global >/dev/null
[ "$(ver "$tmp/bin3/ahto")" != v0.2.2-36-gabc1234-dirty ] || fail "an earlier dev build was not replaced"

# 4. A package-managed copy (Homebrew's Cellar path) is left alone even if it says dev.
stub "$tmp/Cellar/ahto/0.2.0/bin/ahto" v0.2.0-1-gabc1234
out=$(inst "$tmp/Cellar/ahto/0.2.0/bin" --global)
case $out in *"package manager"*) ;; *) fail "no package-manager refusal: $out" ;; esac
[ "$(ver "$tmp/Cellar/ahto/0.2.0/bin/ahto")" = v0.2.0-1-gabc1234 ] || fail "a package-managed ahto was replaced"

# 5. The hook line in mise.toml runs install.sh with no install flag.
grep -q 'postinstall = .*scripts/install.sh"$' "$here/mise.toml" || fail "postinstall hook changed shape"
echo "install-test.sh: ok"
