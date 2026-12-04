#!/usr/bin/env bash
# sandbox-live.sh runs the live Firecracker tests (RFC 0028): TestLive and TestLiveHost in
# src/sandbox/firecracker, and TestDispatchLive in src/agent. They boot real microVMs, so
# they need a Linux host with KVM, sudo, and the image `mise run sandbox:image` builds
# (AHTO_SANDBOX_NPM=scripts/sandbox-npm for the claude the dispatch test runs).
#
# `sudo -E go test` fails where Go comes from mise: sudo resets PATH, and running go as root
# would fill the user's build cache with root-owned files. So the test binaries are built
# as the user, and only they run under sudo, each from its own package folder. sudo sets
# SUDO_UID and SUDO_GID, which TestLiveHost needs.
#
#   scripts/sandbox-live.sh [image-dir]      (default: dist/sandbox)
set -euo pipefail
cd "$(dirname "$0")/.."

[ "$(uname -s)" = Linux ] || { echo "sandbox:live needs a Linux host with KVM (this is $(uname -s))" >&2; exit 1; }
[ -c /dev/kvm ] || { echo "sandbox:live needs /dev/kvm: load kvm_intel or kvm_amd, or turn on nested virtualization (docs/agents.md, Host requirements)" >&2; exit 1; }
image=$(cd "${1:-${AHTO_FIRECRACKER_IMAGE:-dist/sandbox}}" 2>/dev/null && pwd) || { echo "no image directory: run mise run sandbox:image first" >&2; exit 1; }
root=$PWD

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
go test -c -tags=duckdb_arrow -o "$tmp/fc.test" ./src/sandbox/firecracker/
go test -c -tags=duckdb_arrow -o "$tmp/agent.test" ./src/agent/
chmod 0755 "$tmp"

live() { # package-dir test-binary tests
  (cd "$root/$1" && sudo env AHTO_FIRECRACKER_LIVE=1 AHTO_FIRECRACKER_IMAGE="$image" "$2" -test.v -test.run "$3")
}
live src/sandbox/firecracker "$tmp/fc.test" '^(TestLive|TestLiveHost)$'
live src/agent "$tmp/agent.test" '^TestDispatchLive$'
