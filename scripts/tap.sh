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

# Every call to the tap goes through step: on failure it says which step failed, prints gh's
# own message (an API error text, never the token) and names the secret to check. A 403 or 404
# here means AHTO_TAP_TOKEN cannot reach $tap (v0.1.8 failed with a bare HTTP 403 and no hint).
err="$(mktemp)"
trap 'rm -f "$err"' EXIT
step() {
	what="$1"
	shift
	if "$@" 2>"$err"; then return 0; fi
	echo "::error::tap.sh: $what failed: $(tr '\n' ' ' <"$err")" >&2
	if grep -q -E 'HTTP (401|403|404)' "$err"; then
		echo "::error::tap.sh: the secret AHTO_TAP_TOKEN (release environment) cannot do this on $tap; it needs Contents and Pull requests read and write on that repository, and the organization must allow the token. The value is the owner's to fix." >&2
	fi
	return 1
}

content="$("$here/formula.sh" "$tag" "$sums" | base64 | tr -d '\n')"
base="$(step "read main of $tap" gh api "repos/$tap/git/ref/heads/main" --jq .object.sha)"
if ! gh api "repos/$tap/git/ref/heads/$branch" >/dev/null 2>&1; then
	step "create branch $branch" gh api -X POST "repos/$tap/git/refs" -f ref="refs/heads/$branch" -f sha="$base" >/dev/null
fi
# The blob of the file already on the branch, when there is one, so the API replaces it.
existing="$(gh api "repos/$tap/contents/$path?ref=$branch" --jq .sha 2>/dev/null || true)"
if [ -n "$existing" ]; then
	step "update $path on $branch" gh api -X PUT "repos/$tap/contents/$path" -f branch="$branch" -f message="ahto $tag" -f content="$content" -f sha="$existing" >/dev/null
else
	step "create $path on $branch" gh api -X PUT "repos/$tap/contents/$path" -f branch="$branch" -f message="ahto $tag" -f content="$content" >/dev/null
fi
open_prs="$(step "list pull requests of $tap" gh pr list --repo "$tap" --head "$branch" --state all --json number --jq '.[].number')"
if [ -z "$open_prs" ]; then
	# The tap's merge checks need the Docs and Monitors lines and the PRD, Implements and ADR
	# trailers in the body (tap#55, tap#63: the last had to be edited by hand before it merged).
	# PRD 0011 packaging, RFC 0054 install and update, ADR 0008 one binary and the tap history.
	body="$(mktemp)"
	trap 'rm -f "$err" "$body"' EXIT
	cat >"$body" <<EOF
The formula for ahto $tag, written from the release's SHA256SUMS by scripts/tap.sh in inorbithr/ahto.

Docs in inorbithr/ahto: PRD: 0011 (packaging), RFC 0044 (publish path), ADR: 0008 (ahto ships as one binary; tap history).

Monitors: none (the tap CI tests the formula)
PRD: 0011
Implements: RFC 0054
ADR: 0008
EOF
	step "open the pull request" gh pr create --repo "$tap" --head "$branch" --base main --title "ahto $tag" --body-file "$body" >/dev/null
fi
echo "tap.sh: proposed ahto $tag to $tap"
