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
# a git checkout. On CI mise.lock does not count: `mise exec` writes the runner's platform into it
# before the build starts, so every macOS and Windows release said -dirty (atlas/adr/0008). On a
# person's machine it counts, because there a changed lock is a changed toolchain.
build_commit() {
	stamp_commit="$(git rev-parse HEAD 2>/dev/null)" || return 0
	if [ "$(build_origin)" = ci ]; then
		stamp_changes="$(git status --porcelain --untracked-files=no -- . ':(exclude)mise.lock' 2>/dev/null)"
	else
		stamp_changes="$(git status --porcelain --untracked-files=no 2>/dev/null)"
	fi
	if [ -n "$stamp_changes" ]; then stamp_commit="${stamp_commit}-dirty"; fi
	echo "$stamp_commit"
}
