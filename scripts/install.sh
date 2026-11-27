#!/bin/sh
# Builds ahto and installs it for this user, so `ahto` works from any directory. `mise
# install` runs it after the tools (the postinstall hook in mise.toml); `mise run
# install:global` runs it again after a change (atlas/adr/0008).
#
#   scripts/install.sh                        dist/ahto, then ~/.local/bin/ahto
#   AHTO_BIN_DIR=<dir> scripts/install.sh     into <dir> instead
#
# The install step is scripts/get.sh --binary, the same one a release install uses: no sudo,
# and a move over the old binary, so an ahto that is running keeps its file.
set -eu

cd "$(dirname "$0")/.."
scripts/build.sh
exec sh scripts/get.sh --binary dist/ahto --no-doctor
