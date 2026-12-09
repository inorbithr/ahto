#!/usr/bin/env bash
# release-notes.sh <tag> prints the path of the highlights file the release of <tag> uses (#1272).
# The tag's own docs/releases/<tag>.md wins. A '-' tag (v0.2.1-rc.1) with no file of its own uses
# its base version's file (docs/releases/v0.2.1.md), copied under $RUNNER_TEMP (else $TMPDIR, else
# /tmp) with a first line saying it is a release candidate of that version; the checkout is never
# written. Exit 1, and a message on stderr, when there is no file. Used by the `tag` job (the
# check, in the rehearsal too) and by the publish step of .github/workflows/release.yml.
set -euo pipefail
tag="${1:?usage: release-notes.sh <tag>}"
"$(dirname "$0")/checktag.sh" "$tag"
dir="${RELEASES_DIR:-docs/releases}"
if [ -s "$dir/$tag.md" ]; then
	echo "$dir/$tag.md"
	exit 0
fi
base="${tag%%-*}"
if [ "$base" != "$tag" ] && [ -s "$dir/$base.md" ]; then
	out="$(mktemp "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/release-notes.XXXXXX")"
	{
		printf 'This is a release candidate of %s.\n\n' "$base"
		cat "$dir/$base.md"
	} >"$out"
	echo "$out"
	exit 0
fi
echo "release-notes.sh: $dir/$tag.md is missing${base:+ (and $dir/$base.md for a release candidate)}: write the release's highlights first (docs/development.md)" >&2
exit 1
