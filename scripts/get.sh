#!/bin/sh
# Installs ahto for this user from a release, and optionally sets it up for Claude Code.
# It is written to be fetched and run in one line, and it reads the same from a checkout:
#
#   sh scripts/get.sh --dry-run                    say every step, change nothing
#   sh scripts/get.sh                              install the newest GitHub release
#   sh scripts/get.sh --version v0.1.0 --claude    that release, and register it in Claude Code
#   sh scripts/get.sh --from dist                  the release `mise run release` wrote to dist/
#   sh scripts/get.sh --binary dist/ahto           install a binary you built (scripts/install.sh)
#
# A release is one binary per target named ahto-<os>-<arch> with SHA256SUMS beside them: on
# GitHub (.github/workflows/release.yml), or in dist/ from `mise run release`. The binary is
# checked against SHA256SUMS before it is installed; a release without the sum is refused.
# A binary from GitHub is also checked for its build provenance with `gh attestation verify`,
# when the GitHub CLI is installed and signed in; one that does not check is refused.
#
# Options (each also has an environment variable):
#   --version <v>      a release, such as v0.1.0; default the newest (AHTO_VERSION)
#   --from <url|dir>   where the release is, instead of GitHub (AHTO_DOWNLOAD_URL)
#   --bin-dir <dir>    where ahto goes, default ~/.local/bin (AHTO_BIN_DIR)
#   --binary <file>    install this file instead of downloading
#   --claude           register the gateway in Claude Code for every folder, as `mise run mcp:add`
#   --mcp-url <url>    the gateway's MCP address, default http://127.0.0.1:8080/mcp (AHTO_MCP_URL)
#   --attestation <m>  the provenance check: auto (a GitHub download, when gh can), require
#                      (always, or fail), skip (AHTO_ATTESTATION)
#   --no-doctor        skip `ahto doctor` after the install
#   --dry-run          print what would happen and change nothing (AHTO_DRY_RUN=1)
#
# On a terminal it shows a progress bar for the download and colours its steps; NO_COLOR=1
# turns the colours off, and a pipe or a log gets plain lines.
# It never uses sudo: a directory the user cannot write is an error that says how to pick
# another. The new binary goes in under a temporary name and is moved over the old one, so an
# ahto that is running keeps its file. Linux and macOS, on amd64 and arm64.
#
# Everything runs inside main, called on the last line, so a download cut short runs nothing.
set -eu

main() {
	from="${AHTO_DOWNLOAD_URL:-}"
	version="${AHTO_VERSION:-}"
	bin_dir="${AHTO_BIN_DIR:-$HOME/.local/bin}"
	binary=""
	claude=0
	mcp_url="${AHTO_MCP_URL:-http://127.0.0.1:8080/mcp}"
	doctor=1
	dry="${AHTO_DRY_RUN:-0}"
	attestation="${AHTO_ATTESTATION:-auto}"

	while [ "$#" -gt 0 ]; do
		case "$1" in
		--from) from="${2:?--from needs a URL or a directory}"; shift ;;
		--version) version="${2:?--version needs a version, such as v0.1.0}"; shift ;;
		--bin-dir) bin_dir="${2:?--bin-dir needs a directory}"; shift ;;
		--binary) binary="${2:?--binary needs a file}"; shift ;;
		--claude) claude=1 ;;
		--mcp-url) mcp_url="${2:?--mcp-url needs a URL}"; shift ;;
		--attestation) attestation="${2:?--attestation needs auto, require or skip}"; shift ;;
		--no-doctor) doctor=0 ;;
		--dry-run | -n) dry=1 ;;
		-h | --help)
			if [ -f "$0" ]; then
				sed -n '2,33p' "$0" | sed 's/^# \{0,1\}//'
			else
				say "options: --version <v> --from <url|dir> --bin-dir <dir> --binary <file> --claude --mcp-url <url> --attestation <auto|require|skip> --no-doctor --dry-run"
			fi
			return 0
			;;
		*) fail "unknown option $1 (--help lists them)" ;;
		esac
		shift
	done

	case "$attestation" in
	auto | require | skip) ;;
	*) fail "--attestation is $attestation, not auto, require or skip" ;;
	esac

	target="$(detect_target)"
	name="ahto-$(echo "$target" | tr / -)"

	tmp=""
	if [ -z "$binary" ]; then
		release=""
		github=0
		if [ -z "$from" ]; then
			github=1
			# Pin "the newest" to one tag, so the binary and SHA256SUMS come from the same release.
			[ -n "$version" ] || version="$(latest_version)"
			case "$version" in
			"") from="$releases/latest/download" ;;
			v*) from="$releases/download/$version" ;;
			*) version="v$version" && from="$releases/download/$version" ;;
			esac
			release="${version:-the newest release}"
		fi
		from="${from%/}"
		header "$release" "${from}/${name}"
		if [ "$dry" = 1 ]; then
			step "would download ${name} and SHA256SUMS"
			step "would check ${name} against SHA256SUMS"
			if [ "$attestation" = require ] || { [ "$attestation" = auto ] && [ "$github" = 1 ]; }; then
				step "would check its build provenance with gh attestation verify ($attestation)"
			fi
			binary="(downloaded ${name})"
		else
			tmp="$(mktemp -d "${TMPDIR:-/tmp}/ahto-get.XXXXXX")"
			trap 'rm -rf "$tmp"' EXIT INT TERM
			step "downloading ${name}"
			started="$(date +%s)"
			fetch "${from}/${name}" "$tmp/$name" progress
			ok "downloaded ${name}, $(size_of "$tmp/$name") in $(($(date +%s) - started)) s"
			fetch "${from}/SHA256SUMS" "$tmp/SHA256SUMS"
			verify "$tmp" "$name"
			case "$attestation" in
			require) attest "$tmp/$name" 1 ;;
			auto) if [ "$github" = 1 ]; then attest "$tmp/$name" 0; fi ;;
			esac
			binary="$tmp/$name"
		fi
	elif [ "$dry" != 1 ] && [ ! -f "$binary" ]; then
		fail "no such file: $binary"
	else
		header "" "$binary"
	fi

	install_binary "$binary" "$bin_dir"
	ahto="$bin_dir/ahto"

	if [ "$doctor" = 1 ]; then
		if [ "$dry" = 1 ]; then
			step "would run: $(pretty "$ahto") version, then $(pretty "$ahto") doctor"
		else
			step "checking this machine with ahto doctor"
			"$ahto" version >/dev/null 2>&1 || fail "$ahto does not run on this machine"
			# Its table is the output; a development config would add debug lines above it.
			if AHTO_LOG_LEVEL="${AHTO_LOG_LEVEL:-warn}" "$ahto" doctor; then
				ok "ahto doctor found nothing to fix"
			else
				note "ahto doctor found something to fix; it said how above"
			fi
		fi
	fi

	[ "$claude" = 1 ] && setup_claude "$mcp_url"

	say ""
	if [ "$dry" = 1 ]; then
		say "${bold}Dry run done.${reset} Run it again without --dry-run to install."
	else
		installed="$("$ahto" --version 2>/dev/null | awk '{ print $NF }')"
		say "${green}${bold}ahto ${installed:+$installed }is installed${reset} at $(pretty "$ahto")"
		say ""
		say "  ${bold}ahto serve${reset}    start the gateway on http://127.0.0.1:8080"
		say "  ${bold}ahto --help${reset}   every command"
	fi
}

# The GitHub releases of ahto, written by .github/workflows/release.yml for each tag v*.
releases="https://github.com/inorbithr/ahto/releases"

# Colours only on a terminal that has them, and never with NO_COLOR set (no-color.org).
if [ -t 1 ] && [ -z "${NO_COLOR:-}" ] && [ "${TERM:-dumb}" != dumb ]; then
	bold="$(printf '\033[1m')" dim="$(printf '\033[2m')" reset="$(printf '\033[0m')"
	green="$(printf '\033[32m')" yellow="$(printf '\033[33m')" red="$(printf '\033[31m')"
	cyan="$(printf '\033[36m')"
else
	bold="" dim="" reset="" green="" yellow="" red="" cyan=""
fi

say() { printf '%s\n' "$*"; }
step() { printf '%s==>%s %s\n' "$cyan$bold" "$reset" "$*"; }
ok() { printf '%s ok%s %s\n' "$green$bold" "$reset" "$*"; }
note() { printf '%s  !%s %s\n' "$yellow$bold" "$reset" "$*"; }
fail() {
	printf '%sahto install:%s %s\n' "$red$bold" "$reset" "$*" >&2
	exit 1
}

# header <version> <source> prints what is about to happen, one fact per line.
header() {
	say "${bold}ahto installer${reset}"
	[ "$dry" = 1 ] && say "  ${yellow}dry run: nothing is downloaded, written or registered${reset}"
	say "  ${dim}machine${reset}  $target"
	[ -n "$1" ] && say "  ${dim}release${reset}  $1"
	say "  ${dim}from${reset}     $2"
	say "  ${dim}into${reset}     $(pretty "$bin_dir")/ahto"
	say ""
}

# pretty <path> writes a path under $HOME as ~/...
pretty() {
	# shellcheck disable=SC2088 # a literal ~ for the reader, not a path to expand
	case "$1" in
	"$HOME"/*) printf '~/%s' "${1#"$HOME"/}" ;;
	*) printf '%s' "$1" ;;
	esac
}

# size_of <file> prints its size in MB, or in KB under one MB.
size_of() {
	wc -c <"$1" | awk '{ if ($1 >= 1048576) printf "%.0f MB", $1 / 1048576; else printf "%.0f KB", $1 / 1024 }'
}

# latest_version prints the tag of the newest GitHub release, or nothing when it cannot tell
# (no curl, offline, or no release yet); the caller then falls back to latest/download.
latest_version() {
	command -v curl >/dev/null 2>&1 || return 0
	url="$(curl --proto '=https' --fail --silent --location --head --output /dev/null \
		--write-out '%{url_effective}' "$releases/latest" 2>/dev/null)" || return 0
	case "$url" in
	*/releases/tag/v*) printf '%s' "${url##*/}" ;;
	esac
}

# detect_target prints <os>/<arch> in Go's names, or fails for a machine with no release.
detect_target() {
	case "$(uname -s)" in
	Darwin) os=darwin ;;
	Linux) os=linux ;;
	*) fail "$(uname -s) is not supported yet; ahto has releases for Linux and macOS" ;;
	esac
	case "$(uname -m)" in
	x86_64 | amd64) arch=amd64 ;;
	arm64 | aarch64) arch=arm64 ;;
	*) fail "$(uname -m) is not supported yet; ahto has releases for amd64 and arm64" ;;
	esac
	# A shell under Rosetta reports x86_64 on an Apple silicon Mac; take the native build.
	if [ "$os/$arch" = darwin/amd64 ] && [ "$(sysctl -n sysctl.proc_translated 2>/dev/null || echo 0)" = 1 ]; then
		arch=arm64
	fi
	echo "$os/$arch"
}

# fetch <url|path> <out> [progress] copies a local file, or downloads with curl or wget.
# With "progress" and a terminal on stderr, the download draws a progress bar.
fetch() {
	bar=0
	[ "${3:-}" = progress ] && [ -t 2 ] && bar=1
	case "$1" in
	http://* | https://*)
		if command -v curl >/dev/null 2>&1; then
			if [ "$bar" = 1 ]; then
				curl --proto '=https,http' --fail --show-error --location --progress-bar --output "$2" "$1" ||
					fail "could not download $1"
			else
				curl --proto '=https,http' --fail --silent --show-error --location --output "$2" "$1" ||
					fail "could not download $1"
			fi
		elif command -v wget >/dev/null 2>&1; then
			if [ "$bar" = 1 ] && wget --help 2>&1 | grep -q -- --show-progress; then
				wget --quiet --show-progress --output-document="$2" "$1" || fail "could not download $1"
			else
				wget --quiet --output-document="$2" "$1" || fail "could not download $1"
			fi
		else
			fail "needs curl or wget to download $1"
		fi
		;;
	file://*) cp "${1#file://}" "$2" 2>/dev/null || fail "no such file: ${1#file://}" ;;
	*) cp "$1" "$2" 2>/dev/null || fail "no such file: $1" ;;
	esac
}

# verify <dir> <name> checks <dir>/<name> against the line for <name> in <dir>/SHA256SUMS.
verify() {
	want="$(awk -v n="$2" '$2 == n || $2 == "*" n { print $1 }' "$1/SHA256SUMS")"
	[ -n "$want" ] || fail "SHA256SUMS has no line for $2"
	if command -v sha256sum >/dev/null 2>&1; then
		got="$(sha256sum "$1/$2" | awk '{ print $1 }')"
	elif command -v shasum >/dev/null 2>&1; then
		got="$(shasum -a 256 "$1/$2" | awk '{ print $1 }')"
	else
		fail "needs sha256sum or shasum to check the download"
	fi
	[ "$got" = "$want" ] || fail "$2 does not match SHA256SUMS (got $got, want $want); nothing was installed"
	ok "checked $2 against SHA256SUMS"
}

# attest <file> <required> checks the build provenance of <file> with the GitHub CLI: it was
# built by this repository's release workflow (.github/workflows/release.yml), which signs a
# provenance attestation for every binary. A failed check refuses the file. When gh is missing
# or signed out it says so and goes on, unless <required> is 1. src/upgrade does the same.
attest() {
	why=""
	if ! command -v gh >/dev/null 2>&1; then
		why="the GitHub CLI (gh) is not installed"
	else
		if out="$(gh attestation verify "$1" --repo inorbithr/ahto \
			--signer-workflow inorbithr/ahto/.github/workflows/release.yml 2>&1)"; then
			ok "checked the build provenance of $(basename "$1") with gh attestation verify"
			return 0
		else
			rc=$?
		fi
		if [ "$rc" = 4 ]; then
			why="gh is not signed in (gh auth login)"
		else
			fail "$(basename "$1"): its build provenance does not check against the release workflow (gh attestation verify: $(printf '%s\n' "$out" | awk 'NF { l = $0 } END { print l }')); nothing was installed"
		fi
	fi
	[ "$2" = 1 ] && fail "--attestation require, but $why; nothing was installed"
	note "build provenance not checked: $why (SHA256SUMS still checked)"
}

# install_binary <file> <dir> puts <file> at <dir>/ahto without sudo, by a move over the old one.
install_binary() {
	if [ "$dry" = 1 ]; then
		[ -d "$2" ] || step "would create $(pretty "$2")"
		if [ -e "$2/ahto" ]; then
			step "would replace $(pretty "$2")/ahto ($("$2/ahto" --version 2>/dev/null || echo 'version unknown'))"
		else
			step "would install $(pretty "$2")/ahto"
		fi
	else
		mkdir -p "$2" 2>/dev/null || fail "cannot create $2; pass --bin-dir or set AHTO_BIN_DIR to a directory you own"
		[ -w "$2" ] || fail "cannot write $2; pass --bin-dir or set AHTO_BIN_DIR to a directory on your PATH that you own"
		cp "$1" "$2/.ahto.new"
		chmod 0755 "$2/.ahto.new"
		mv -f "$2/.ahto.new" "$2/ahto"
		ok "installed $(pretty "$2")/ahto"
	fi
	case ":$PATH:" in
	*":$2:"*) ;;
	*) path_hint "$2" ;;
	esac
}

# path_hint <dir> says how to put <dir> on PATH for the user's shell.
path_hint() {
	note "$(pretty "$1") is not on your PATH; add it to run ahto from any directory:"
	case "${SHELL:-}" in
	*/zsh) say "      echo 'export PATH=\"$1:\$PATH\"' >>~/.zshrc" ;;
	*/bash) say "      echo 'export PATH=\"$1:\$PATH\"' >>~/.bashrc" ;;
	*/fish) say "      fish_add_path $1" ;;
	*) say "      export PATH=\"$1:\$PATH\"" ;;
	esac
}

# setup_claude <mcp-url> registers the gateway in Claude Code for every folder, once.
setup_claude() {
	if ! command -v claude >/dev/null 2>&1; then
		note "Claude Code (claude) is not installed; skipped --claude"
		return 0
	fi
	if claude mcp get ahto >/dev/null 2>&1; then
		ok "Claude Code already has an MCP server named ahto; left it as it is"
		return 0
	fi
	if [ "$dry" = 1 ]; then
		step "would run: claude mcp add --scope user --transport http ahto $1"
	else
		claude mcp add --scope user --transport http ahto "$1" >/dev/null
		ok "registered ahto in Claude Code; it answers while 'ahto serve' runs"
	fi
}

main "$@"
