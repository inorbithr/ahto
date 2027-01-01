#!/usr/bin/env bash
# release-overview-check.sh <file> checks the shape of a release overview, docs/releases/<tag>.md
# (docs/development.md, "Release highlights"): a bold one-line summary before the first section,
# a "## Highlights" and a "## Before you upgrade" section, no "What's Changed" (GitHub adds that
# list below the file), no relative link (a release page has no folder to resolve it from: write
# the full address at the tag), and no paragraph over 3 sentences. Bullets, tables, headings, code
# fences and HTML lines are not paragraphs. Exit 1 with one message per problem. Used by the tag job of
# .github/workflows/release.yml and proved by scripts/release-overview-check-test.sh.
set -euo pipefail
f="${1:?usage: release-overview-check.sh <file>}"
[ -s "$f" ] || { echo "release-overview-check.sh: $f is missing or empty" >&2; exit 1; }
awk -v f="$f" '
function err(m) { print "release-overview-check.sh: " f ": " m > "/dev/stderr"; bad = 1 }
function flush(   n, s, t) {
	if (para == "") return
	s = para; n = 0
	gsub(/(e\.g|i\.e|etc|vs)\./, "", s)
	while (match(s, /[.!?]+([ )"*`]|$)/)) { n++; s = substr(s, RSTART + RLENGTH) }
	if (n > 3) err("line " pstart ": a paragraph of " n " sentences (3 at most): " substr(para, 1, 50) "...")
	para = ""
}
/^```/ { flush(); fence = !fence; next }
fence { next }
# links: [text](target) and "[name]: target"; code spans are not links
{
	l = $0; gsub(/`[^`]*`/, "", l)
	while (match(l, /\]\([^)]*\)|^\[[^]]+\]:[[:space:]]*[^[:space:]]+/)) {
		u = substr(l, RSTART, RLENGTH); l = substr(l, RSTART + RLENGTH)
		sub(/^(\]\(|\[[^]]+\]:[[:space:]]*)/, "", u); sub(/\)$/, "", u)
		if (u !~ /^<?(https?:\/\/|mailto:|#)/) err("line " NR ": relative link " u " leads nowhere on a release page")
	}
}
/^[[:space:]]*$/ { flush(); next }
/^## What.s Changed/ { err("line " NR ": remove \"What'"'"'s Changed\": GitHub adds that list"); next }
/^## Highlights[[:space:]]*$/ { flush(); hi = 1; started = 1; next }
/^## Before you upgrade[[:space:]]*$/ { flush(); up = 1; started = 1; next }
/^#+ / { flush(); next }
/^\*\*[^*].*\*\*[[:space:]]*$/ && !started && !bold { flush(); bold = 1; next }
/^([-*+]|[0-9]+\.) / || /^\|/ || /^[[:space:]]*</ { flush(); next }
{ if (para == "") pstart = NR; para = para (para == "" ? "" : " ") $0 }
END {
	flush()
	if (!bold) err("no bold one-line summary before the first section")
	if (!hi) err("no \"## Highlights\" section")
	if (!up) err("no \"## Before you upgrade\" section")
	exit bad
}' "$f"
