#!/usr/bin/env bash
# Checks a pull request's text (RFC 0046, update 2026-12-23):
#   - it keeps the template's Proof, Not proven live and Follow-ups headings;
#   - every point under Follow-ups is "None", or names a task or an issue and who has it;
#   - no ```mermaid drawing has one of the mistakes GitHub answers with an error box;
#   - a changed picture in atlas/artifacts/diagrams is shown, when the text has a Diagram line.
# The workflow (.github/workflows/pr-body.yml) runs it on pull_request. It reads the text from
# BODY, which anybody may have written, and, through the API, the names of the changed files. It
# never writes and never runs anything it reads.
#
#   BODY="$(cat text.md)" scripts/pr-text.sh                  the text alone
#   BODY=... GH_REPO=o/r PR=12 HEAD=<sha> scripts/pr-text.sh  and the pictures, with gh
set -uo pipefail
export LC_ALL=C

work=$(mktemp -d) || exit 2
trap 'rm -rf "$work"' EXIT
failed=0

# A quoted line of the pull request goes into a workflow command: % must not start an escape.
err() {
  local m=${1//%/%25}
  echo "::error::$m"
  failed=1
}

printf '%s\n' "${BODY:-}" | tr -d '\r' | sed 's/[[:space:]]*$//' >"$work/body"

# Splits the text into what GitHub shows as prose ($work/prose: comments and code blocks left
# out) and checks each mermaid block on the way, printing one line per mistake.
awk -v prose="$work/prose" '
function say(msg, line) { printf "%s: %s\n", msg, substr(line, 1, 160) }
function mermaid(line,    s, w, t, i, rest) {
  s = line; sub(/^[ \t]+/, "", s)
  if (first == 0) {
    if (skip == "init") { if (s ~ /}%%/) skip = ""; return }
    if (skip == "front") { if (s == "---") skip = ""; return }
    if (s == "") return
    if (s ~ /^%%\{/) { if (s !~ /}%%/) skip = "init"; return }
    if (s ~ /^%%/) return
    if (s == "---") { skip = "front"; return }
    first = 1
    w = s; sub(/[^A-Za-z0-9_-].*$/, "", w)
    if (w !~ /^(graph|flowchart|flowchart-elk|sequenceDiagram|classDiagram|classDiagram-v2|stateDiagram|stateDiagram-v2|erDiagram|journey|gantt|pie|gitGraph|mindmap|timeline|quadrantChart|requirementDiagram|requirement|info|zenuml|kanban|C4Context|C4Container|C4Component|C4Dynamic|C4Deployment|sankey|sankey-beta|xychart|xychart-beta|block|block-beta|packet|packet-beta|architecture|architecture-beta|radar-beta|treemap|treemap-beta)$/)
      say("a mermaid block starts with a word GitHub does not know", s)
    kind = w
    return
  }
  if (kind != "sequenceDiagram" || s ~ /^%%/) return
  t = ""
  if (s ~ /^[Nn]ote[ \t]+(over|left of|right of)[ \t][^:]*:/) { t = s; sub(/^[^:]*:/, "", t) }
  else if (s ~ /^[^:]*(->|-x|--x|-\)|--\))[^:]*:/) { t = s; sub(/^[^:]*:/, "", t) }
  else if (s ~ /^(loop|alt|else|opt|par|and|critical|option|break)[ \t]/) { t = s; sub(/^[a-z]+/, "", t) }
  else if (s ~ /^(participant|actor)[ \t].*[ \t]as[ \t]/) { t = s; sub(/^.*[ \t]as[ \t]+/, "", t) }
  if (t == "") return
  # #59; and the like are how mermaid writes a character: their semicolon ends nothing.
  gsub(/#[A-Za-z0-9]+;/, "", t)
  i = index(t, ";")
  if (i > 0) {
    rest = substr(t, i + 1); sub(/^[ \t]+/, "", rest)
    if (rest != "" && rest !~ /(->|-x|-\))/ && rest !~ /^(([Nn]ote|participant|actor|loop|alt|else|opt|par|and|rect|activate|deactivate)[ \t]|end($|[ \t;]))/)
      say("a semicolon ends a line in a sequence diagram (write #59; or use a comma)", s)
  }
  gsub(/<[Bb][Rr][ \t]*\/?>/, "", t)
  if (t ~ /<[A-Za-z][^<>]*>/)
    say("a sequence diagram drops text written like <this> (write #lt;this#gt;)", s)
}
BEGIN { printf "" > prose }
{
  if (fence != "") {
    s = $0; sub(/^[ \t]+/, "", s)
    if (index(s, fence) == 1) {
      t = s
      while (substr(t, 1, 1) == substr(fence, 1, 1)) t = substr(t, 2)
      if (t == "") { fence = ""; drawing = 0; print "" > prose; next }
    }
    if (drawing) mermaid($0)
    next
  }
  line = $0
  if (comment) {
    i = index(line, "-->")
    if (i == 0) next
    line = substr(line, i + 3); comment = 0
  }
  # An HTML comment is not shown. One written inside backticks is text.
  out = ""
  while ((i = index(line, "<!--")) > 0) {
    head = out substr(line, 1, i - 1)
    ticks = head
    if (gsub(/`/, "", ticks) % 2 == 1) { out = head "<!--"; line = substr(line, i + 4); continue }
    out = head
    rest = substr(line, i + 4)
    j = index(rest, "-->")
    if (j == 0) { comment = 1; line = ""; break }
    line = substr(rest, j + 3)
  }
  line = out line
  s = line; sub(/^[ \t]+/, "", s)
  if (s ~ /^(```|~~~)/) {
    c = substr(s, 1, 1); n = 0
    while (substr(s, n + 1, 1) == c) n++
    info = substr(s, n + 1); sub(/^[ \t]+/, "", info)
    # ```like this``` on one line is a code span, not a block.
    if (c != "`" || index(info, "`") == 0) {
      fence = substr(s, 1, n)
      drawing = (info ~ /^mermaid($|[ \t{])/)
      first = 0; skip = ""; kind = ""
      opened = $0
      print "" > prose
      next
    }
  }
  print line > prose
}
END { if (fence != "" && drawing) say("a mermaid block is never closed", opened) }
' "$work/body" >"$work/drawings" || exit 2

for h in "## Proof" "## Not proven live" "## Follow-ups"; do
  grep -qxF "$h" "$work/prose" || err "The pull request body has no \"$h\" section (see .github/PULL_REQUEST_TEMPLATE.md)."
done

# One line per follow-up that is neither None nor a task or issue with a name.
awk -v own="${PR:-0}" '
function named(t,    u) {
  u = t; gsub(/`[^`]*`/, " ", u)
  if (u ~ /(^|[ \t(,:])@[A-Za-z0-9][A-Za-z0-9-]*($|[^A-Za-z0-9\/-])/) return 1
  u = t; gsub(/`/, "", u)
  return u ~ /(, |\(|[Aa]ssigned to |[Oo]wner: )(ahto-[a-z]+(-[a-z]+)*|the owner)($|[.,;:)])/
}
function tracked(t,    u, n, i, w, parts, m) {
  n = split(t, parts, /[^A-Za-z0-9]+/)
  for (i = 1; i <= n; i++) {
    w = parts[i]
    if (length(w) == 26 && substr(w, 1, 2) == "01" && w !~ /[^0-9A-HJKMNP-TV-Z]/) return 1
  }
  if (t ~ /https:\/\/github\.com\/[A-Za-z0-9._-]+\/[A-Za-z0-9._-]+\/issues\/[0-9]+/) return 1
  if (t ~ /[A-Za-z0-9._-]+\/[A-Za-z0-9._-]+#[0-9]+/) return 1
  u = t
  while (match(u, /(^|[^A-Za-z0-9&#])#[0-9]+/)) {
    m = substr(u, RSTART, RLENGTH); sub(/^[^#]*#/, "", m)
    u = substr(u, RSTART + RLENGTH)
    # The pull request itself is not where the work is kept.
    if (m + 0 != own + 0) return 1
  }
  return 0
}
function good(t) {
  gsub(/\*\*|__/, "", t)
  sub(/^\[[ xX]\][ \t]+/, "", t)
  if (t ~ /^None($|[.,;:!]|[ \t]+\()/) return 1
  if (t ~ /(^|[.;:)][ \t]+)Done in #[0-9]+/) return 1
  return tracked(t) && named(t)
}
function add(t, d, m) { n++; text[n] = t; depth[n] = d; item[n] = m }
/^##?[ \t]/ { inside = ($0 == "## Follow-ups"); if (inside) seen_heading = 1; open = 0; next }
!inside { next }
/^$/ { blank = 1; next }
/^#/ { open = 0; next }
{
  d = match($0, /[^ \t]/) - 1
  s = substr($0, d + 1)
  if (s ~ /^([-*+]|[0-9]+[.)])([ \t]|$)/) {
    sub(/^([-*+]|[0-9]+[.)])[ \t]*/, "", s)
    add(s, d, 1); open = 1
  } else if (open && (d > 0 || !blank)) text[n] = text[n] " " s
  else { add(s, d, 0); open = 1 }
  blank = 0
}
END {
  if (n == 0) { if (seen_heading) print "(empty)"; exit }
  for (i = 1; i <= n; i = j) {
    for (j = i + 1; j <= n && depth[j] >= 2 && depth[j] > depth[i]; j++) ;
    if (good(text[i])) continue
    # A line that only introduces a list, or whose every sub-point is in order, is in order.
    if (!item[i] && text[i] ~ /:$/ && j == i + 1 && j <= n && item[j]) continue
    bad = 0
    for (k = i + 1; k < j; k++) if (!good(text[k])) bad++
    if (j > i + 1 && bad == 0) continue
    print substr(text[i], 1, 160)
  }
}
' "$work/prose" >"$work/followups" || exit 2

while IFS= read -r line; do
  err "Follow-up with no task or issue and name: \"$line\". Write None, or end it with where it is kept and who has it, e.g. \"- <the work>. Task 01MAJ03R63JBXGWT541GS43ZCR, ahto-engineer.\""
done <"$work/followups"

while IFS= read -r line; do
  err "GitHub would not draw this: $line"
done <"$work/drawings"

# A Diagram line means the change has a picture: the one it adds or changes is shown in the text.
dir=atlas/artifacts/diagrams
pictures() {
  local listed path blob name url repo sha at shown
  grep -qE '^[[:space:]]*([-*][[:space:]]+)?Diagram:[[:space:]]+`?art-' "$work/prose" || return 0
  [ -n "${PR:-}" ] || { echo "pr-text: no PR number, the pictures are not checked"; return 0; }
  if ! listed=$(gh api --paginate "repos/$GH_REPO/pulls/$PR/files?per_page=100" \
    --jq '.[] | select(.status != "removed") | [.sha, .filename] | @tsv'); then
    err "Could not read the pull request's changed files; run the job again."
    return 0
  fi
  # What Markdown or an <img> tag shows; an address in a code span or a plain link shows nothing.
  # shellcheck disable=SC2016 # the backticks are the text's own
  sed 's/`[^`]*`//g' "$work/prose" |
    grep -oE '!\[[^]]*\]\(https://[^) ]+|<img [^>]*src="https://[^"]+' |
    sed 's/^.*\(https:\/\/\)/\1/; s/?raw=true$//' >"$work/shown"
  while IFS=$'\t' read -r blob path; do
    # Only a name of this plain form is ever printed or asked for.
    [[ $path =~ ^$dir/[a-z0-9][a-z0-9._-]*\.svg$ ]] || continue
    name=${path#"$dir"/}
    shown=0
    while IFS= read -r url; do
      [[ $url =~ ^https://raw\.githubusercontent\.com/([A-Za-z0-9._-]+/[A-Za-z0-9._-]+)/([0-9a-f]{40})/(.+)$ ]] || continue
      repo=${BASH_REMATCH[1]} sha=${BASH_REMATCH[2]}
      [ "${BASH_REMATCH[3]}" = "$path" ] || continue
      [ "$repo" = "$GH_REPO" ] || [ "$repo" = "${HEAD_REPO:-$GH_REPO}" ] || continue
      if [ "$sha" != "$HEAD" ]; then
        # An older commit is fine while it holds the same picture.
        at=$(gh api "repos/$repo/contents/$path?ref=$sha" --jq .sha) || continue
        [ "$at" = "$blob" ] || continue
      fi
      shown=1
      break
    done <"$work/shown"
    [ "$shown" = 1 ] ||
      err "The text does not show the picture this pull request draws. Put this line in it: ![${name%.svg}](https://raw.githubusercontent.com/$GH_REPO/$HEAD/$path)"
  done <<<"$listed"
}
pictures

[ "$failed" = 0 ] && echo "pr-text: ok"
exit "$failed"
