#!/usr/bin/env bash
# sandbox-image.sh builds what a Firecracker sandbox boots (RFC 0028): the guest kernel, a
# read-only ext4 root with git, node, npm and the ahto guest agent, and the Firecracker and
# jailer binaries of the release the provider was tested with. Every download is checked
# against a pinned SHA-256 before it is used. It runs on Linux without root and without
# Docker: fakeroot gives the root image root's ownership.
#
#   scripts/sandbox-image.sh [out-dir]       default out-dir: dist/sandbox
#
# The guest agent is built with Go for linux/amd64 (static). Where Go is missing, build it
# elsewhere and pass it in:
#
#   GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -o ahto-guest ./entrypoint/guest
#   AHTO_GUEST=./ahto-guest scripts/sandbox-image.sh
#
# AHTO_SANDBOX_NPM adds npm packages to the image, each pinned to an exact version and
# installed with the image's own npm into /usr/local. Claude Code is one:
#
#   AHTO_SANDBOX_NPM="@anthropic-ai/claude-code@<version>" scripts/sandbox-image.sh
#
# npm resolves the package's dependencies when the image is built, so such an image is not
# reproducible from the pins alone; the default image installs no package.
#
# Out: vmlinux, rootfs.ext4, firecracker, jailer, SHA256SUMS. A download cache stays in
# <out-dir>/cache. The provider wants every file it runs or boots to be root's and not
# writable by others: install them as root (for example `sudo install -m 0644 -o root`).
set -euo pipefail
cd "$(dirname "$0")/.."

if [[ ${1:-} == --assemble ]]; then
  # Inside fakeroot: every file made here is root's in the image.
  shift
  tree=$1 cache=$2 guest=$3
  unsquashfs -q -no-xattrs -d "$tree" "$cache/ubuntu-24.04.squashfs" >/dev/null
  for deb in git git-man libcurl3t64-gnutls; do
    dpkg-deb -x "$cache/$deb.deb" "$tree"
  done
  tar -xJf "$cache/node.tar.xz" -C "$tree/usr/local" --strip-components=1 --no-same-owner \
    --exclude='*/include' --exclude='*/share/doc' --exclude='*/share/man' \
    --exclude='*/CHANGELOG.md' --exclude='*/README.md'
  install -m 0755 "$guest" "$tree/sbin/ahto-guest"
  # The init mounts these; the root is read only, so they must exist in the image.
  for d in proc sys dev tmp run home work; do
    mkdir -p "$tree/$d"
  done
  rm -rf "$tree/root/.ssh" "$tree/etc/ssh"/ssh_host_*
  # The user commands run as (uid and gid 1000, home /home/ahto). The base image's own
  # user with that id, if any, is replaced.
  sed -i '/^[^:]*:[^:]*:1000:/d' "$tree/etc/passwd" "$tree/etc/group"
  sed -i '/^ahto:/d' "$tree/etc/shadow" 2>/dev/null || true
  echo 'ahto:x:1000:1000:ahto:/home/ahto:/bin/bash' >>"$tree/etc/passwd"
  echo 'ahto:x:1000:' >>"$tree/etc/group"
  echo 'sandbox' >"$tree/etc/hostname"
  if [[ -n ${AHTO_SANDBOX_NPM:-} ]]; then
    for pkg in $AHTO_SANDBOX_NPM; do
      [[ $pkg =~ ^(@[a-z0-9._-]+/)?[a-z0-9._-]+@[0-9]+\.[0-9]+\.[0-9]+([-+][0-9A-Za-z.-]+)?$ ]] ||
        { echo "AHTO_SANDBOX_NPM: $pkg is not name@exact-version" >&2; exit 1; }
    done
    # shellcheck disable=SC2086 # one word per package
    HOME=$(mktemp -d) "$tree/usr/local/bin/node" "$tree/usr/local/lib/node_modules/npm/bin/npm-cli.js" \
      install --global --prefix "$tree/usr/local" --no-fund --no-audit --omit=dev $AHTO_SANDBOX_NPM
  fi
  # Size: what the tree holds, a quarter more for ext4's own blocks, and 64 MiB.
  mib=$(($(du -sm "$tree" | cut -f1) * 5 / 4 + 64))
  rm -f "$tree.ext4"
  truncate -s "${mib}M" "$tree.ext4"
  mkfs.ext4 -q -F -L ahto-root -m 0 -O ^has_journal -E root_owner=0:0 -d "$tree" "$tree.ext4"
  exit 0
fi

[[ $(uname -s) == Linux ]] || { echo "sandbox-image.sh builds on Linux (it needs fakeroot, unsquashfs and mkfs.ext4)" >&2; exit 1; }
for tool in curl sha256sum unsquashfs fakeroot dpkg-deb xz tar mkfs.ext4; do
  command -v "$tool" >/dev/null || [[ -x /usr/sbin/$tool || -x /sbin/$tool ]] ||
    { echo "sandbox-image.sh needs $tool" >&2; exit 1; }
done
export PATH=$PATH:/usr/sbin:/sbin

out=${1:-dist/sandbox}
cache=$out/cache
mkdir -p "$cache"

ci=https://s3.amazonaws.com/spec.ccfc.min/firecracker-ci/20261125-454a9e84e707-0/x86_64
ubuntu=https://archive.ubuntu.com/ubuntu/pool/main
# name  sha256  url
pins=(
  "vmlinux a05918a04e7e6a62b09d7ba6a5cc5c192c6b6cf3bbc8a7278906dc93bf066ddc $ci/vmlinux-6.18.62"
  "ubuntu-24.04.squashfs 86e493a7a0dcd622dab7caa5a7e70cf074b664f7c310110483c6427b1199c671 $ci/ubuntu-24.04.squashfs"
  "node.tar.xz 4f2b175a6d53a5c617a80dba2676238a0688cef28c6da4eba35c7d844e66fcfb https://nodejs.org/dist/v24.22.3/node-v24.22.3-linux-x64.tar.xz"
  "git.deb c79b7948ef9860c97ec74293a90178676e63368a0711c95c28a55af4edf1adab $ubuntu/g/git/git_2.43.0-1ubuntu7.4_amd64.deb"
  "git-man.deb 77f57651734edc24b5a9e7863bc261bf302060ac3c12bbb08a459966ea4d30a6 $ubuntu/g/git/git-man_2.43.0-1ubuntu7.4_all.deb"
  "libcurl3t64-gnutls.deb f3993897876cd03ea10941c9b364965ff95d0226459f31f6c5f5b93562c80798 $ubuntu/c/curl/libcurl3t64-gnutls_8.5.0-2ubuntu10.16_amd64.deb"
  "firecracker.tgz 1ac8eec866dd5eea14efecf6323e22b23eea24054545338a5b34bc5bca6623cd https://github.com/firecracker-microvm/firecracker/releases/download/v1.18.0/firecracker-v1.18.0-x86_64.tgz"
)

for p in "${pins[@]}"; do
  read -r name sum url <<<"$p"
  f=$cache/$name
  if [[ -f $f ]] && sha256sum --status -c <<<"$sum  $f"; then
    continue
  fi
  echo "fetch $url"
  curl -fsSL --proto '=https' --retry 3 -o "$f.part" "$url"
  sha256sum --status -c <<<"$sum  $f.part" ||
    { echo "$name: SHA-256 is $(sha256sum "$f.part" | cut -d' ' -f1), want $sum" >&2; rm -f "$f.part"; exit 1; }
  mv "$f.part" "$f"
done

guest=${AHTO_GUEST:-}
if [[ -z $guest ]]; then
  command -v go >/dev/null || { echo "no Go here: set AHTO_GUEST to a guest built elsewhere (see the top of this script)" >&2; exit 1; }
  guest=$cache/ahto-guest
  GOOS=linux GOARCH=amd64 CGO_ENABLED=0 GOFLAGS=-mod=readonly go build -trimpath -ldflags='-s -w' -o "$guest" ./entrypoint/guest
fi
if command -v file >/dev/null && ! file -b "$guest" | grep -q 'statically linked'; then
  echo "$guest is not a static binary" >&2
  exit 1
fi

work=$(mktemp -d "$out/build.XXXXXX")
trap 'rm -rf "$work"' EXIT
fakeroot -- bash "$0" --assemble "$work/root" "$cache" "$guest"
install -m 0644 "$work/root.ext4" "$out/rootfs.ext4"
install -m 0644 "$cache/vmlinux" "$out/vmlinux"
tar -xzf "$cache/firecracker.tgz" -C "$work"
install -m 0755 "$work/release-v1.18.0-x86_64/firecracker-v1.18.0-x86_64" "$out/firecracker"
install -m 0755 "$work/release-v1.18.0-x86_64/jailer-v1.18.0-x86_64" "$out/jailer"
(cd "$out" && sha256sum vmlinux rootfs.ext4 firecracker jailer >SHA256SUMS)
cat "$out/SHA256SUMS"
