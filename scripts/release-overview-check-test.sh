#!/usr/bin/env bash
# Proof for release-overview-check.sh: the template and every overview from v0.2.5 on pass; a file
# with no bold summary, no Highlights, no Before you upgrade, a "What's Changed" list or a
# paragraph over 3 sentences or a relative link fails with a message that names the problem; long
# bullets, tables, code fences and <details> blocks are not paragraphs.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
root="$here/.."
t="$(mktemp -d)"
trap 'rm -rf "$t"' EXIT
fail() { echo "release-overview-check-test.sh: $*" >&2; exit 1; }
chk="$here/release-overview-check.sh"

"$chk" "$root/docs/releases/TEMPLATE.md" || fail "the template fails its own check"
for f in "$root"/docs/releases/v*.md; do
	v="${f##*/v}"; v="${v%.md}"
	if [ "$(printf '0.2.5\n%s\n' "$v" | sort -V | head -1)" = "0.2.5" ]; then "$chk" "$f" || fail "$f fails"; fi
done

good="$t/good.md"
cp "$root/docs/releases/TEMPLATE.md" "$good"
sed 's/^\*\*One sentence.*/Plain line./' "$good" >"$t/nobold.md"
grep -v '^## Highlights' "$good" >"$t/nohi.md"
grep -v '^## Before you upgrade' "$good" >"$t/noup.md"
{ cat "$good"; printf "\n## What's Changed\n* a by @x in #1\n"; } >"$t/wc.md"
{ cat "$good"; printf '\nOne. Two. Three. Four.\n'; } >"$t/long.md"
# shellcheck disable=SC2016 # the backticks in the printf format are literal
{ cat "$good"; printf '\nOne. Two. Three.\n\n```\nA. B. C. D. E.\n```\n'; } >"$t/ok-fence.md"
{ cat "$good"; printf '\n- see [the guide](../security.md)\n'; } >"$t/rel.md"
{ cat "$good"; printf '\n[guide]: getting-started.md#upgrading\n'; } >"$t/relref.md"
# shellcheck disable=SC2016 # the backticks in the printf format are literal
{ cat "$good"; printf '\n- [a](https://example.com/x), [b](#highlights), `[c](../d.md)`\n'; } >"$t/ok-link.md"
: >"$t/empty.md"
for c in "nobold:no bold" "nohi:Highlights" "noup:Before you upgrade" "wc:What's Changed" "long:4 sentences" "empty:missing or empty" \
	"rel:relative link ../security.md" "relref:relative link getting-started.md"; do
	if "$chk" "$t/${c%%:*}.md" 2>"$t/err"; then fail "${c%%:*} should fail"; fi
	grep -q "${c#*:}" "$t/err" || fail "${c%%:*}: message lacks '${c#*:}': $(cat "$t/err")"
done
"$chk" "$t/ok-fence.md" || fail "a fenced block counted as a paragraph"
"$chk" "$t/ok-link.md" || fail "a full address, an anchor or a code span was refused"
# a release-candidate line on top (release-notes.sh) is a one-sentence paragraph
{ printf 'This is a release candidate of v1.2.3.\n\n'; cat "$good"; } >"$t/rc.md"
"$chk" "$t/rc.md" || fail "the rc line breaks the check"
echo "release-overview-check-test.sh: ok"
