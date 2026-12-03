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
# AHTO_SANDBOX_NPM adds a locked set of npm packages to the image. It names a directory
# with a package.json, a package-lock.json in which every package carries its registry
# URL and SHA-512, and a bin file that lists the commands to put on the PATH. The image's
# own npm installs the set with `npm ci --ignore-scripts` into /usr/local/lib/ahto-npm:
# every tarball is checked against the lock, and no install script runs. The repository
# keeps one set, Claude Code:
#
#   AHTO_SANDBOX_NPM=scripts/sandbox-npm scripts/sandbox-image.sh
#
# The default image installs no package.
#
# Out: vmlinux, rootfs.ext4, firecracker, jailer, SHA256SUMS. A download cache stays in
# <out-dir>/cache. The provider wants every file it runs or boots to be root's and not
# writable by others: install them as root (for example `sudo install -m 0644 -o root`).
set -euo pipefail
cd "$(dirname "$0")/.."

if [[ ${1:-} == --assemble ]]; then
  # Inside fakeroot: every file made here is root's in the image.
  shift
  tree=$1 cache=$2 guest=$3 npmset=${4:-}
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
  if [[ -n $npmset ]]; then
    lib=/usr/local/lib/ahto-npm
    mkdir -p "$tree$lib"
    cp "$npmset/package.json" "$npmset/package-lock.json" "$tree$lib/"
    npmhome=$(mktemp -d)
    HOME=$npmhome "$tree/usr/local/bin/node" "$tree/usr/local/lib/node_modules/npm/bin/npm-cli.js" \
      ci --prefix "$tree$lib" --ignore-scripts --omit=dev --no-fund --no-audit --no-update-notifier
    rm -rf "$npmhome"
    while read -r name file; do
      [[ -z $name || $name == \#* ]] && continue
      [[ $name =~ ^[a-z0-9][a-z0-9._-]*$ && $file =~ ^node_modules/[A-Za-z0-9@._/-]+$ && $file != *..* ]] ||
        { echo "$npmset/bin: bad line: $name $file" >&2; exit 1; }
      [[ -f $tree$lib/$file && -x $tree$lib/$file ]] || { echo "$npmset/bin: $file is not an installed program" >&2; exit 1; }
      ln -sf "$lib/$file" "$tree/usr/local/bin/$name"
    done <"$npmset/bin"
  fi
  # No account has a password, root included: the base image leaves root's empty, which
  # lets any user become root with su. And no file is set-id: the command user must not
  # gain another user's rights through a program the base image ships. The guest also
  # mounts every file system nosuid; this keeps the image safe on its own.
  for f in shadow gshadow; do
    [[ ! -f $tree/etc/$f ]] || sed -i -E 's/^([^:]*):[^:]*:/\1:*:/' "$tree/etc/$f"
  done
  sed -i -E 's/^([^:]*)::/\1:x:/' "$tree/etc/passwd" "$tree/etc/group"
  find "$tree" -xdev -type f -perm /6000 -exec chmod ug-s {} +
  accounts=()
  for f in passwd group shadow gshadow; do
    [[ ! -f $tree/etc/$f ]] || accounts+=("$tree/etc/$f")
  done
  if [[ -n $(find "$tree" -xdev -type f -perm /6000 -print -quit) ]] ||
    awk -F: 'NF > 1 && $2 !~ /^[*!x]/ { bad = 1 } END { exit !bad }' "${accounts[@]}"; then
    echo "the image still has a set-id file or an account with a password" >&2
    exit 1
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
  "git.deb ed3a35ddf6bc131de8153dcbb66ffacb62285504d4fbb9ee8f6ef0507b71b77e $ubuntu/g/git/git_2.43.0-1ubuntu7.5_amd64.deb"
  "git-man.deb d647180da36836a43e2dbac4a589a6e882dd3b18f96885853aa35f48bfb458bf $ubuntu/g/git/git-man_2.43.0-1ubuntu7.5_all.deb"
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

npmset=${AHTO_SANDBOX_NPM:-}
if [[ -n $npmset ]]; then
  command -v jq >/dev/null || { echo "AHTO_SANDBOX_NPM needs jq to check the lockfile" >&2; exit 1; }
  npmset=$(cd "$npmset" && pwd)
  for f in package.json package-lock.json bin; do
    [[ -f $npmset/$f ]] || { echo "AHTO_SANDBOX_NPM: $npmset has no $f" >&2; exit 1; }
  done
  # Every package must come from the registry with a SHA-512, so npm ci checks each
  # tarball it fetches against the lock.
  bad=$(jq -r '.packages | to_entries[] | select(.key != "")
    | select((.value.resolved // "" | startswith("https://registry.npmjs.org/") | not)
      or (.value.integrity // "" | startswith("sha512-") | not)) | .key' "$npmset/package-lock.json") ||
    { echo "AHTO_SANDBOX_NPM: $npmset/package-lock.json is not a lockfile" >&2; exit 1; }
  [[ -z $bad ]] || { echo "AHTO_SANDBOX_NPM: not pinned to a registry tarball with a SHA-512: $bad" >&2; exit 1; }
  [[ $(jq .lockfileVersion "$npmset/package-lock.json") -ge 2 ]] ||
    { echo "AHTO_SANDBOX_NPM: the lockfile must be version 2 or later" >&2; exit 1; }
fi

work=$(mktemp -d "$out/build.XXXXXX")
trap 'rm -rf "$work"' EXIT
fakeroot -- bash "$0" --assemble "$work/root" "$cache" "$guest" "$npmset"
install -m 0644 "$work/root.ext4" "$out/rootfs.ext4"
install -m 0644 "$cache/vmlinux" "$out/vmlinux"
tar -xzf "$cache/firecracker.tgz" -C "$work"
install -m 0755 "$work/release-v1.18.0-x86_64/firecracker-v1.18.0-x86_64" "$out/firecracker"
install -m 0755 "$work/release-v1.18.0-x86_64/jailer-v1.18.0-x86_64" "$out/jailer"
(cd "$out" && sha256sum vmlinux rootfs.ext4 firecracker jailer >SHA256SUMS)
cat "$out/SHA256SUMS"
