# shellcheck shell=sh
# Shared by scripts/formula.sh and scripts/winget.sh (sourced): the one lookup of an asset's
# SHA-256 in a release's SHA256SUMS. scripts/get.sh keeps its own copy of the awk because the
# installer is fetched alone and cannot source a library; scripts/verify-sums.sh checks files
# against the sums, which is a different job.

# sum_of <SHA256SUMS> <asset-name> : prints the lower-case SHA-256 of the asset, or stops the
# calling script when the line is missing or the sum is not 64 hex characters.
sum_of() {
	s="$(awk -v n="$2" '$2 == n || $2 == "*" n { print $1 }' "$1")"
	case "$s" in
	*[!0-9a-f]* | "") echo "$(basename "$0"): no sum for $2 in $1" >&2; exit 1 ;;
	esac
	[ "${#s}" -eq 64 ] || { echo "$(basename "$0"): bad sum for $2 in $1" >&2; exit 1; }
	echo "$s"
}
