#!/bin/sh
# Builds the signed APT repository for the .debs of a release (atlas/adr/0008), static files only.
#
#   AHTO_APT_KEY="$(cat key.asc)" scripts/apt.sh dist/apt dist/ahto_0.1.6_amd64.deb dist/ahto_0.1.6_arm64.deb
#
# Writes <out>/pool/main/a/ahto/*.deb, <out>/dists/stable/ (Packages, Release, InRelease,
# Release.gpg for amd64 and arm64) and <out>/ahto.gpg, the public key people fetch. The index
# lists the debs given (the newest release); older files stay in the bucket's pool/. The key is
# AHTO_APT_KEY, an armored secret key without a passphrase made only for signing this
# repository; it is imported into a throwaway GNUPGHOME and never printed. Needs apt-ftparchive
# (apt-utils) and gpg.
set -eu
out="${1:?usage: apt.sh <out-dir> <deb>...}"
shift
[ "$#" -gt 0 ] || { echo "apt.sh: no .deb given" >&2; exit 1; }
: "${AHTO_APT_KEY:?apt.sh: AHTO_APT_KEY is not set}"

GNUPGHOME="$(mktemp -d)"
export GNUPGHOME
chmod 700 "$GNUPGHOME"
trap 'gpgconf --kill gpg-agent 2>/dev/null || true; rm -rf "$GNUPGHOME"' EXIT
printf '%s\n' "$AHTO_APT_KEY" | gpg --batch --quiet --import
key="$(gpg --batch --list-secret-keys --with-colons | awk -F: '$1 == "fpr" { print $10; exit }')"
[ -n "$key" ] || { echo "apt.sh: AHTO_APT_KEY holds no secret key" >&2; exit 1; }

rm -rf "$out"
mkdir -p "$out/pool/main/a/ahto"
cp "$@" "$out/pool/main/a/ahto/"
suite="$out/dists/stable"
for arch in amd64 arm64; do
	mkdir -p "$suite/main/binary-$arch"
	(cd "$out" && apt-ftparchive --arch "$arch" packages pool >"dists/stable/main/binary-$arch/Packages")
	gzip -9 -k -n "$suite/main/binary-$arch/Packages"
done
apt-ftparchive -o APT::FTPArchive::Release::Origin=ahto -o APT::FTPArchive::Release::Label=ahto \
	-o APT::FTPArchive::Release::Suite=stable -o APT::FTPArchive::Release::Codename=stable \
	-o APT::FTPArchive::Release::Architectures="amd64 arm64" -o APT::FTPArchive::Release::Components=main \
	release "$suite" >"$suite/Release"
gpg --batch --yes --digest-algo SHA512 --local-user "$key" --clearsign --output "$suite/InRelease" "$suite/Release"
gpg --batch --yes --digest-algo SHA512 --local-user "$key" --armor --detach-sign --output "$suite/Release.gpg" "$suite/Release"
gpg --batch --export "$key" >"$out/ahto.gpg"
echo "apt.sh: wrote $out (key $key)"
