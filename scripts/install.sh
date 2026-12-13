#!/bin/sh
# Builds ahto from this clone. Installing that build on PATH is a choice, never a side effect
# of `mise install` (the postinstall hook in mise.toml): a build from one clone must not replace
# the ahto a person runs from a release (#1642, atlas/adr/0008).
#
#   scripts/install.sh                          dist/ahto only, nothing outside this clone
#   scripts/install.sh --global                 also install it as ~/.local/bin/ahto
#   AHTO_INSTALL=1 scripts/install.sh           the same, from the environment
#   AHTO_BIN_DIR=<dir> scripts/install.sh --global   into <dir>. AHTO_BIN_DIR alone only picks the
#                                               directory (scripts/get.sh reads it too, so a profile
#                                               may export it): it never switches installing on
#   mise run install:global                     the task for --global
#
# It never replaces an ahto it did not install: a release (stable or edge), a copy a package
# manager owns (Homebrew, apt), a directory, or a file whose version it cannot read is left as
# it is, with a line that says why, and the script exits 1 (an explicit install that installed
# nothing is not a success). --force, or AHTO_INSTALL_FORCE=1,
# replaces it anyway. The test is `ahto install-check`, the one `ahto upgrade` uses.
#
# The install step is scripts/get.sh --binary, the same one a release install uses: no sudo,
# and a move over the old binary, so an ahto that is running keeps its file.
set -eu

cd "$(dirname "$0")/.."

install=${AHTO_INSTALL:-}
force=${AHTO_INSTALL_FORCE:-}
for a in "$@"; do
	case "$a" in
	--global) install=1 ;;
	--force) install=1 force=1 ;;
	*) echo "install.sh: unknown option $a (--global, --force)" >&2; exit 2 ;;
	esac
done

scripts/build.sh
if [ -z "$install" ]; then
	echo "built dist/ahto; nothing installed. Put it on PATH on purpose: mise run install:global"
	exit 0
fi

target="${AHTO_BIN_DIR:-$HOME/.local/bin}/ahto"
if [ -z "$force" ] && ! dist/ahto install-check "$target"; then
	echo "install with --force (or AHTO_INSTALL_FORCE=1) to replace it with this build" >&2
	exit 1
fi
if [ -d "$target" ]; then
	echo "$target is a directory; not replaced" >&2
	exit 1
fi
exec sh scripts/get.sh --binary dist/ahto --no-doctor
