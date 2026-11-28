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
#
# Options (each also has an environment variable):
#   --version <v>      a release, such as v0.1.0; default the newest (AHTO_VERSION)
#   --from <url|dir>   where the release is, instead of GitHub (AHTO_DOWNLOAD_URL)
#   --bin-dir <dir>    where ahto goes, default ~/.local/bin (AHTO_BIN_DIR)
#   --binary <file>    install this file instead of downloading
#   --claude           register the gateway in Claude Code for every folder, as `mise run mcp:add`
#   --mcp-url <url>    the gateway's MCP address, default http://127.0.0.1:8080/mcp (AHTO_MCP_URL)
#   --no-doctor        skip `ahto doctor` after the install
#   --dry-run          print what would happen and change nothing (AHTO_DRY_RUN=1)
#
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

	while [ "$#" -gt 0 ]; do
		case "$1" in
		--from) from="${2:?--from needs a URL or a directory}"; shift ;;
		--version) version="${2:?--version needs a version, such as v0.1.0}"; shift ;;
		--bin-dir) bin_dir="${2:?--bin-dir needs a directory}"; shift ;;
		--binary) binary="${2:?--binary needs a file}"; shift ;;
		--claude) claude=1 ;;
		--mcp-url) mcp_url="${2:?--mcp-url needs a URL}"; shift ;;
		--no-doctor) doctor=0 ;;
		--dry-run | -n) dry=1 ;;
		-h | --help)
			if [ -f "$0" ]; then
				sed -n '2,27p' "$0" | sed 's/^# \{0,1\}//'
			else
				say "options: --version <v> --from <url|dir> --bin-dir <dir> --binary <file> --claude --mcp-url <url> --no-doctor --dry-run"
			fi
			return 0
			;;
		*) fail "unknown option $1 (--help lists them)" ;;
		esac
		shift
	done

	[ "$dry" = 1 ] && say "dry run: nothing is downloaded, written or registered"

	target="$(detect_target)"
	say "this machine: ${target}"
	name="ahto-$(echo "$target" | tr / -)"

	tmp=""
	if [ -z "$binary" ]; then
		if [ -z "$from" ]; then
			case "$version" in
			"") from="$releases/latest/download" ;;
			v*) from="$releases/download/$version" ;;
			*) from="$releases/download/v$version" ;;
			esac
		fi
		from="${from%/}"
		say "release: ${from}/${name}"
		if [ "$dry" = 1 ]; then
			say "would fetch ${from}/${name} and ${from}/SHA256SUMS"
			say "would check ${name} against SHA256SUMS"
			binary="(downloaded ${name})"
		else
			tmp="$(mktemp -d "${TMPDIR:-/tmp}/ahto-get.XXXXXX")"
			trap 'rm -rf "$tmp"' EXIT INT TERM
			fetch "${from}/${name}" "$tmp/$name"
			fetch "${from}/SHA256SUMS" "$tmp/SHA256SUMS"
			verify "$tmp" "$name"
			binary="$tmp/$name"
		fi
	elif [ "$dry" != 1 ] && [ ! -f "$binary" ]; then
		fail "no such file: $binary"
	fi

	install_binary "$binary" "$bin_dir"
	ahto="$bin_dir/ahto"

	if [ "$doctor" = 1 ]; then
		if [ "$dry" = 1 ]; then
			say "would run: $ahto version, then $ahto doctor"
		else
			"$ahto" version || fail "$ahto does not run on this machine"
			"$ahto" doctor || say "note: ahto doctor found something to fix; it said how above"
		fi
	fi

	[ "$claude" = 1 ] && setup_claude "$mcp_url"

	if [ "$dry" = 1 ]; then
		say "dry run done: run it again without --dry-run to install"
	else
		say "done: run 'ahto serve' to start the gateway, and 'ahto --help' for the rest"
	fi
}

# The GitHub releases of ahto, written by .github/workflows/release.yml for each tag v*.
releases="https://github.com/inorbithr/ahto/releases"

say() { printf '%s\n' "$*"; }
fail() {
	printf 'ahto install: %s\n' "$*" >&2
	exit 1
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

# fetch <url|path> <out> copies a local file, or downloads with curl or wget.
fetch() {
	case "$1" in
	http://* | https://*)
		if command -v curl >/dev/null 2>&1; then
			curl --proto '=https,http' --fail --silent --show-error --location --output "$2" "$1" ||
				fail "could not download $1"
		elif command -v wget >/dev/null 2>&1; then
			wget --quiet --output-document="$2" "$1" || fail "could not download $1"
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
	say "checked $2 against SHA256SUMS"
}

# install_binary <file> <dir> puts <file> at <dir>/ahto without sudo, by a move over the old one.
install_binary() {
	if [ "$dry" = 1 ]; then
		[ -d "$2" ] || say "would create $2"
		if [ -e "$2/ahto" ]; then
			say "would replace $2/ahto ($("$2/ahto" --version 2>/dev/null || echo 'version unknown'))"
		else
			say "would install $2/ahto"
		fi
	else
		mkdir -p "$2" 2>/dev/null || fail "cannot create $2; pass --bin-dir or set AHTO_BIN_DIR to a directory you own"
		[ -w "$2" ] || fail "cannot write $2; pass --bin-dir or set AHTO_BIN_DIR to a directory on your PATH that you own"
		cp "$1" "$2/.ahto.new"
		chmod 0755 "$2/.ahto.new"
		mv -f "$2/.ahto.new" "$2/ahto"
		say "installed $2/ahto"
	fi
	case ":$PATH:" in
	*":$2:"*) ;;
	*) say "note: $2 is not on your PATH; add it to run ahto from any directory" ;;
	esac
}

# setup_claude <mcp-url> registers the gateway in Claude Code for every folder, once.
setup_claude() {
	if ! command -v claude >/dev/null 2>&1; then
		say "note: Claude Code (claude) is not installed; skipped --claude"
		return 0
	fi
	if claude mcp get ahto >/dev/null 2>&1; then
		say "Claude Code already has an MCP server named ahto; left it as it is"
		return 0
	fi
	if [ "$dry" = 1 ]; then
		say "would run: claude mcp add --scope user --transport http ahto $1"
	else
		claude mcp add --scope user --transport http ahto "$1"
		say "registered ahto in Claude Code; it answers while 'ahto serve' runs"
	fi
}

main "$@"
