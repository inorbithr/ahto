# shellcheck shell=sh
# What a build says about itself (src/buildinfo, RFC 0054), read from the checkout in the current
# directory. scripts/build.sh stamps both values; scripts/build-line-check.sh compares a built
# binary with them.

# build_origin : ci on a GitHub runner, else local. scripts/build-linux.sh passes GITHUB_ACTIONS
# into its container, so a release's Linux binaries say ci too.
build_origin() {
	if [ "${GITHUB_ACTIONS:-}" = true ]; then echo ci; else echo local; fi
}

# build_commit : the full commit, with -dirty when a tracked file differs from it; nothing outside
# a git checkout. mise.lock counts like any other file, on CI too: a changed lock can be a changed
# toolchain. The release workflows keep mise from writing it (atlas/adr/0008).
build_commit() {
	stamp_commit="$(git rev-parse HEAD 2>/dev/null)" || return 0
	if [ -n "$(git status --porcelain --untracked-files=no 2>/dev/null)" ]; then
		stamp_commit="${stamp_commit}-dirty"
	fi
	echo "$stamp_commit"
}
