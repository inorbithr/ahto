#!/usr/bin/env bash
# Proof for winget.sh and scripts/lib/msi.sh: the manifest carries the version, the MSI's sum and a
# ProductCode that is the same for one version and different for the next; a missing sum or a bad
# tag stops the script; the MSI version drops a pre-release suffix.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
t="$(mktemp -d)"
trap 'rm -rf "$t"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }
# shellcheck source=lib/msi.sh
. "$here/lib/msi.sh"

[ "$(msi_version v0.1.6)" = 0.1.6 ] || fail "msi_version v0.1.6"
[ "$(msi_version v0.1.6-rc.1)" = 0.1.6 ] || fail "msi_version drops a pre-release"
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
echo "winget-test.sh: ok (manifest, ProductCode, msi_version, refusals)"
