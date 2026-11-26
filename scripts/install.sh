#!/bin/sh
# Builds ahto and installs it for this user, so `ahto` works from any directory. `mise
# install` runs it after the tools (the postinstall hook in mise.toml); `mise run
# install:global` runs it again after a change (atlas/adr/0008).
#
#   scripts/install.sh                        dist/ahto, then ~/.local/bin/ahto
#   AHTO_BIN_DIR=<dir> scripts/install.sh     into <dir> instead
#
# It never uses sudo: a directory the user cannot write is an error that says how to pick
# another. The copy goes in under a temporary name and is moved over the old binary, so an
# ahto that is running keeps its file.
set -eu

cd "$(dirname "$0")/.."
scripts/build.sh

dir="${AHTO_BIN_DIR:-$HOME/.local/bin}"
mkdir -p "$dir"
if [ ! -w "$dir" ]; then
	echo "cannot write $dir; set AHTO_BIN_DIR to a directory on your PATH that you own" >&2
	exit 1
fi
cp dist/ahto "$dir/.ahto.new"
chmod 0755 "$dir/.ahto.new"
mv -f "$dir/.ahto.new" "$dir/ahto"
echo "installed $dir/ahto"
case ":$PATH:" in
*":$dir:"*) ;;
*) echo "note: $dir is not on your PATH; add it to run ahto from any directory" >&2 ;;
esac
