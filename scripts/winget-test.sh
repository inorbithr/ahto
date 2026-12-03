#!/usr/bin/env bash
# Proof for winget.sh and scripts/lib/msi.sh: the manifest carries the version, the MSI's sum and a
# ProductCode that is the same for one version and different for the next; a missing sum or a bad
# tag stops the script; a pre-release tag gets no manifest; the sum lookup (scripts/lib/sums.sh)
# refuses a missing or short sum; the MSI version drops a suffix (development builds only).
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
t="$(mktemp -d)"
trap 'rm -rf "$t"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }
# shellcheck source=lib/msi.sh
. "$here/lib/msi.sh"
# shellcheck source=lib/sums.sh
. "$here/lib/sums.sh"

[ "$(msi_version v0.1.6)" = 0.1.6 ] || fail "msi_version v0.1.6"
[ "$(msi_version v0.1.6-rc.1)" = 0.1.6 ] || fail "msi_version of a pre-release (development builds are never released)"
[ "$(msi_version v0.1.5-3-gabc1234-dirty)" = 0.1.5 ] || fail "msi_version of a development build"
[ "$(msi_version abc1234)" = 0.0.0 ] || fail "msi_version of a bare commit"
a="$(msi_product_code 0.1.6)"
[ "$a" = "$(msi_product_code 0.1.6)" ] || fail "ProductCode is not stable"
[ "$a" != "$(msi_product_code 0.1.7)" ] || fail "two versions share a ProductCode"
echo "$a" | grep -Eq '^[0-9A-F]{8}-[0-9A-F]{4}-5[0-9A-F]{3}-8[0-9A-F]{3}-[0-9A-F]{12}$' || fail "ProductCode $a is not a GUID"

sum=$(printf 'ab%.0s' $(seq 32))
printf '%s  ahto-windows-amd64.msi\n%s  ahto-windows-amd64.zip\n' "$sum" "$(printf 'cd%.0s' $(seq 32))" >"$t/SHA256SUMS"
"$here/winget.sh" v0.1.6 "$t/SHA256SUMS" "$t/out" >/dev/null
ls "$t/out" | sort | tr '\n' ' ' | grep -qx 'InOrbit.Ahto.installer.yaml InOrbit.Ahto.locale.en-US.yaml InOrbit.Ahto.yaml ' || fail "wrong files: $(ls "$t/out")"
i="$t/out/InOrbit.Ahto.installer.yaml"
grep -q 'PackageVersion: 0.1.6' "$i" || fail "version"
grep -q "InstallerSha256: $(echo "$sum" | tr a-f A-F)" "$i" || fail "msi sum"
grep -q 'InstallerUrl: https://github.com/inorbithr/ahto/releases/download/v0.1.6/ahto-windows-amd64.msi' "$i" || fail "url"
grep -q "ProductCode: '{$a}'" "$i" || fail "ProductCode"
if grep -q '@[A-Z_]*@' "$t"/out/*; then fail "a placeholder is left"; fi

printf '%s  ahto-windows-amd64.zip\n' "$sum" >"$t/nomsi"
if "$here/winget.sh" v0.1.6 "$t/nomsi" "$t/o2" >/dev/null 2>&1; then fail "no msi sum did not stop"; fi
if "$here/winget.sh" 'v1;x' "$t/SHA256SUMS" "$t/o3" >/dev/null 2>&1; then fail "bad tag did not stop"; fi
if "$here/winget.sh" v0.1.6-rc.1 "$t/SHA256SUMS" "$t/o4" >/dev/null 2>&1; then fail "a pre-release got a manifest"; fi
[ ! -e "$t/o4" ] || fail "a pre-release wrote files"

# sum_of, the one lookup formula.sh and winget.sh share, in a subshell (it exits on a bad sum).
[ "$(sum_of "$t/SHA256SUMS" ahto-windows-amd64.msi)" = "$sum" ] || fail "sum_of"
printf '%s *ahto-windows-amd64.msi\n' "$sum" >"$t/star"
[ "$(sum_of "$t/star" ahto-windows-amd64.msi)" = "$sum" ] || fail "sum_of with a binary-mode star"
printf 'abc  ahto-windows-amd64.msi\n' >"$t/short"
if (sum_of "$t/short" ahto-windows-amd64.msi) >/dev/null 2>&1; then fail "sum_of took a short sum"; fi
if (sum_of "$t/nomsi" ahto-windows-amd64.msi) >/dev/null 2>&1; then fail "sum_of found a missing sum"; fi
# formula.sh uses it too and must stop on a missing sum (it once printed a formula with an empty one).
for tg in darwin-arm64 darwin-amd64 linux-arm64 linux-amd64; do printf '%s  ahto-%s.tar.gz\n' "$sum" "$tg"; done >"$t/tar"
"$here/formula.sh" v0.1.6 "$t/tar" | grep -q "sha256 \"$sum\"" || fail "formula.sh did not print the sums"
sed -i.bak 1d "$t/tar"
if "$here/formula.sh" v0.1.6 "$t/tar" >/dev/null 2>&1; then fail "formula.sh printed a formula with a missing sum"; fi
echo "winget-test.sh: ok (manifest, ProductCode, msi_version, sum_of, refusals)"
