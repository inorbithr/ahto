# shellcheck shell=sh
# Shared by scripts/msi.sh and scripts/winget.sh (sourced): the two values the MSI and its winget
# manifest must agree on, derived from the version, so no file carries a GUID by hand.

# msi_version <version> : the three-part ProductVersion of an MSI. v0.1.6 -> 0.1.6; a
# pre-release or a development build (v0.1.6-rc.1, v0.1.5-3-gabc) -> its numeric part;
# anything without one -> 0.0.0. An MSI's major part is at most 255 and the others at most 65535.
msi_version() {
	v="${1#v}"
	case "$v" in
	[0-9]*.[0-9]*.[0-9]*) ;;
	*) echo 0.0.0; return ;;
	esac
	v="${v%%[!0-9.]*}"
	echo "$v"
}

# msi_product_code <version> : the MSI ProductCode, a name-based (version 5 style) GUID of the
# product version, upper case. Every version needs its own (a major upgrade swaps the old one
# out), and winget reads it from the manifest to know what is installed, so both scripts
# compute it here and it is the same every time for one version.
msi_product_code() {
	if command -v sha256sum >/dev/null 2>&1; then
		h="$(printf 'ahto-msi-product:%s' "$1" | sha256sum | cut -c1-32)"
	else
		h="$(printf 'ahto-msi-product:%s' "$1" | shasum -a 256 | cut -c1-32)"
	fi
	a="$(echo "$h" | cut -c1-8)"
	b="$(echo "$h" | cut -c9-12)"
	c="5$(echo "$h" | cut -c14-16)"
	d="8$(echo "$h" | cut -c18-20)"
	e="$(echo "$h" | cut -c21-32)"
	echo "$a-$b-$c-$d-$e" | tr 'a-f' 'A-F'
}
