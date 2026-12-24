#!/usr/bin/env bash
# install-test.sh proves scripts/install.sh without building: it puts a stub build.sh and a stub
# dist/ahto in a copy of the scripts, so no Go runs. The hook (no flags) installs nothing, and
# AHTO_BIN_DIR alone does not switch installing on. An opt-in (--global or AHTO_INSTALL=1) leaves
# a release (stable or edge), an unreadable version, a directory and a package-managed copy (a
# Cellar path, or a link into one) alone and exits 1; it fills an empty slot, replaces an earlier
# dev build, and --force (or AHTO_INSTALL_FORCE=1) replaces a release. Run by `mise run install:test`.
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
inst() { # inst <dir> [args]: run install.sh into <dir>; prints its output, keeps its exit status
	local d=$1; shift
	(cd "$tmp/repo" && env -u CI -u AHTO_INSTALL -u AHTO_INSTALL_FORCE AHTO_BIN_DIR="$d" HOME="$tmp/home" sh scripts/install.sh "$@" 2>&1) || return $?
}
refused() { # refused <dir> [args]: the run must exit non-zero; the output is in $out
	if out=$(inst "$@"); then fail "exit 0 for a refusal: $out"; fi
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
refused "$tmp/bin1" --global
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
refused "$tmp/Cellar/ahto/0.2.0/bin" --global
case $out in *"package manager"*) ;; *) fail "no package-manager refusal: $out" ;; esac
[ "$(ver "$tmp/Cellar/ahto/0.2.0/bin/ahto")" = v0.2.0-1-gabc1234 ] || fail "a package-managed ahto was replaced"

# 5. AHTO_BIN_DIR alone (a profile may export it for get.sh) installs nothing, even into an empty dir.
mkdir -p "$tmp/envonly"
out=$(cd "$tmp/repo" && env -u CI -u AHTO_INSTALL AHTO_BIN_DIR="$tmp/envonly" HOME="$tmp/home" sh scripts/install.sh 2>&1)
[ ! -e "$tmp/envonly/ahto" ] || fail "AHTO_BIN_DIR alone installed"
# ...and the hook form of it leaves a dev build in place too.
stub "$tmp/envonly/ahto" v0.2.2-1-gabc1234-dirty
(cd "$tmp/repo" && env -u CI -u AHTO_INSTALL AHTO_BIN_DIR="$tmp/envonly" HOME="$tmp/home" sh scripts/install.sh >/dev/null 2>&1)
[ "$(ver "$tmp/envonly/ahto")" = v0.2.2-1-gabc1234-dirty ] || fail "AHTO_BIN_DIR alone replaced a build"

# 6. AHTO_INSTALL=1 is the opt-in from the environment; AHTO_INSTALL_FORCE=1 replaces a release.
mkdir -p "$tmp/bin4"
(cd "$tmp/repo" && env -u CI AHTO_INSTALL=1 AHTO_BIN_DIR="$tmp/bin4" HOME="$tmp/home" sh scripts/install.sh >/dev/null 2>&1)
[ -x "$tmp/bin4/ahto" ] || fail "AHTO_INSTALL=1 did not install"
stub "$tmp/bin5/ahto" v9.9.9
(cd "$tmp/repo" && env -u CI AHTO_INSTALL=1 AHTO_BIN_DIR="$tmp/bin5" HOME="$tmp/home" sh scripts/install.sh >/dev/null 2>&1) && fail "AHTO_INSTALL=1 over a release exited 0"
[ "$(ver "$tmp/bin5/ahto")" = v9.9.9 ] || fail "AHTO_INSTALL=1 replaced a release"
(cd "$tmp/repo" && env -u CI AHTO_INSTALL=1 AHTO_INSTALL_FORCE=1 AHTO_BIN_DIR="$tmp/bin5" HOME="$tmp/home" sh scripts/install.sh >/dev/null 2>&1)
[ "$(ver "$tmp/bin5/ahto")" != v9.9.9 ] || fail "AHTO_INSTALL_FORCE=1 did not replace the release"

# 7. An edge release is a release; an unreadable version is not replaced (fail closed).
stub "$tmp/bin6/ahto" v0.3.0-edge.1
refused "$tmp/bin6" --global
case $out in *"release v0.3.0-edge.1"*) ;; *) fail "edge not refused as a release: $out" ;; esac
[ "$(ver "$tmp/bin6/ahto")" = v0.3.0-edge.1 ] || fail "an edge release was replaced"
# Whole files are compared: a word searched for in a real binary can be there by chance.
printf '#!/bin/sh\nexit 7\n' >"$tmp/unreadable"; chmod +x "$tmp/unreadable"
mkdir -p "$tmp/bin7"; cp "$tmp/unreadable" "$tmp/bin7/ahto"
refused "$tmp/bin7" --global
case $out in *"cannot tell what it is"*"$tmp/bin7/ahto"*|*"$tmp/bin7/ahto"*"cannot tell what it is"*) ;; *) fail "unknown version not refused with the path: $out" ;; esac
cmp -s "$tmp/unreadable" "$tmp/bin7/ahto" || fail "an unreadable ahto was replaced"
inst "$tmp/bin7" --force >/dev/null
cmp -s "$tmp/ahto-real" "$tmp/bin7/ahto" || fail "--force did not replace the unreadable one"

# 8. A link into a Cellar folder (the real Homebrew layout: bin/ahto -> Cellar/ahto/<v>/bin/ahto)
# is package-managed: refused, and the Cellar file is untouched.
stub "$tmp/brew/Cellar/ahto/0.2.0/bin/ahto" v0.2.0-1-gabc1234
mkdir -p "$tmp/brew/bin"; ln -s ../Cellar/ahto/0.2.0/bin/ahto "$tmp/brew/bin/ahto"
refused "$tmp/brew/bin" --global
case $out in *"package manager"*) ;; *) fail "a link into the Cellar was not refused: $out" ;; esac
[ "$(ver "$tmp/brew/Cellar/ahto/0.2.0/bin/ahto")" = v0.2.0-1-gabc1234 ] || fail "the Cellar file was replaced"

# 9. A directory named ahto is refused, with and without --force.
mkdir -p "$tmp/bin8/ahto"
refused "$tmp/bin8" --global
refused "$tmp/bin8" --force
[ -d "$tmp/bin8/ahto" ] && [ ! -e "$tmp/bin8/ahto/ahto" ] || fail "a file was moved into the directory"

# 10. The hook line in mise.toml runs install.sh with no install flag.
grep -q 'postinstall = .*scripts/install.sh"$' "$here/mise.toml" || fail "postinstall hook changed shape"
echo "install-test.sh: ok"
