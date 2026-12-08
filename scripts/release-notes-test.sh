#!/usr/bin/env bash
# Proof for release-notes.sh (#1272): a tag's own file wins, a '-' tag falls back to its base
# file with the release-candidate line on top (in $RUNNER_TEMP, the releases dir untouched), a
# stable tag or a '-' tag with no file at all fails.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
t="$(mktemp -d)"
trap 'rm -rf "$t"' EXIT
mkdir "$t/rel" "$t/tmp"
export RELEASES_DIR="$t/rel" RUNNER_TEMP="$t/tmp"
printf '## Highlights\nbase\n' >"$t/rel/v1.2.3.md"
printf 'own rc\n' >"$t/rel/v1.2.3-rc.2.md"
: >"$t/rel/v1.5.0.md" # empty counts as missing
fail() { echo "release-notes-test.sh: $*" >&2; exit 1; }

[ "$("$here/release-notes.sh" v1.2.3)" = "$t/rel/v1.2.3.md" ] || fail "stable tag uses its own file"
[ "$("$here/release-notes.sh" v1.2.3-rc.2)" = "$t/rel/v1.2.3-rc.2.md" ] || fail "rc with own file uses it"
f=$("$here/release-notes.sh" v1.2.3-rc.1)
case "$f" in "$t/tmp/"*) ;; *) fail "rc fallback is not under RUNNER_TEMP: $f" ;; esac
[ "$(head -1 "$f")" = "This is a release candidate of v1.2.3." ] || fail "rc line missing"
diff <(tail -n +3 "$f") "$t/rel/v1.2.3.md" >/dev/null || fail "rc body is not the base file"
[ "$(ls "$t/rel" | wc -l)" -eq 3 ] || fail "the releases dir was written to"
for tag in v1.2.4 v1.2.4-rc.1 v1.5.0 v1.5.0-rc.1; do
	if "$here/release-notes.sh" "$tag" 2>"$t/err"; then fail "$tag should fail"; fi
	grep -q "is missing" "$t/err" || fail "$tag: no message"
done
echo "release-notes-test.sh: ok"
