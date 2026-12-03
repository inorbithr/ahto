#!/bin/sh
# Proposes the Homebrew formula of a release to the tap as a pull request (atlas/adr/0008),
# the way the iohr CLI does (SDK ADR 0010): GitHub API only, nothing is pushed with git.
#
#   GH_TOKEN=... scripts/tap.sh v0.1.6 dist/SHA256SUMS
#
# GH_TOKEN must be able to write contents and pull requests of the tap, and nothing else.
# The tap is AHTO_TAP_REPO, default inorbithr/homebrew-tap (it also holds iohr); the file is
# Formula/ahto.rb. The formula is written by scripts/formula.sh; running this twice for one
# tag updates the same branch and pull request.
set -eu
tag="${1:?usage: tap.sh <tag> <SHA256SUMS>}"
sums="${2:?usage: tap.sh <tag> <SHA256SUMS>}"
: "${GH_TOKEN:?tap.sh: GH_TOKEN (a token for the tap repository) is not set}"
tap="${AHTO_TAP_REPO:-inorbithr/homebrew-tap}"
branch="ahto-$tag"
path="Formula/ahto.rb"
here="$(cd "$(dirname "$0")" && pwd)"
"$here/checktag.sh" "$tag"

content="$("$here/formula.sh" "$tag" "$sums" | base64 | tr -d '\n')"
base="$(gh api "repos/$tap/git/ref/heads/main" --jq .object.sha)"
if ! gh api "repos/$tap/git/ref/heads/$branch" >/dev/null 2>&1; then
	gh api -X POST "repos/$tap/git/refs" -f ref="refs/heads/$branch" -f sha="$base" >/dev/null
fi
# The blob of the file already on the branch, when there is one, so the API replaces it.
existing="$(gh api "repos/$tap/contents/$path?ref=$branch" --jq .sha 2>/dev/null || true)"
if [ -n "$existing" ]; then
	gh api -X PUT "repos/$tap/contents/$path" -f branch="$branch" -f message="ahto $tag" -f content="$content" -f sha="$existing" >/dev/null
else
	gh api -X PUT "repos/$tap/contents/$path" -f branch="$branch" -f message="ahto $tag" -f content="$content" >/dev/null
fi
if [ -z "$(gh pr list --repo "$tap" --head "$branch" --state all --json number --jq '.[].number')" ]; then
	gh pr create --repo "$tap" --head "$branch" --base main --title "ahto $tag" \
		--body "The formula for ahto $tag, written from the release's SHA256SUMS by scripts/tap.sh in inorbithr/ahto." >/dev/null
fi
echo "tap.sh: proposed ahto $tag to $tap"
