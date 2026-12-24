#!/usr/bin/env bash
# Proves scripts/pr-text.sh with a stand-in gh that answers from files.
# The texts hold backticks that must stay as they are.
# shellcheck disable=SC2016
set -uo pipefail

here=$(cd "$(dirname "$0")" && pwd)
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
failed=0

mkdir "$dir/bin"
# The stand-in prints what gh prints after --jq: "blob<TAB>name" for the files, the blob for one
# file at a commit.
cat >"$dir/bin/gh" <<'SH'
#!/usr/bin/env bash
for a in "$@"; do
  case $a in
  */files\?*) cat "$STUB/files" 2>/dev/null; exit ;;
  */contents/*) cat "$STUB/at-${a##*ref=}" 2>/dev/null; exit ;;
  esac
done
exit 1
SH
chmod +x "$dir/bin/gh"

head=1111111111111111111111111111111111111111
old=2222222222222222222222222222222222222222
task=01MAJ03R63JBXGWT541GS43ZCR

# body <follow-ups> [more text]: a whole text in the template's form.
body() { printf '## Proof\nx\n\n## Not proven live\ny\n\n## Follow-ups\n%s\n\n## Notes\n%s\n' "$1" "${2:-}"; }

run() { PATH="$dir/bin:$PATH" STUB="$dir" BODY="$1" PR=12 HEAD=$head GH_REPO=o/r HEAD_REPO=f/r "$here/pr-text.sh"; }

# want <ok|red> <name> <body> [text the output must hold]
want() {
  local out got=ok
  out=$(run "$3") || got=red
  if [ "$got" != "$1" ] || { [ -n "${4:-}" ] && ! grep -qF -- "$4" <<<"$out"; }; then
    echo "FAIL $2: wanted $1 ${4:-}, got $got: $out"
    failed=1
  fi
}

# Headings.
want ok "a whole text" "$(body None)"
want ok "CRLF" "$(body None | sed 's/$/\r/')"
want red "empty text" "" 'no "## Proof"'
want red "a heading only inside a code block" "$(printf '```\n## Proof\n```\n## Not proven live\n## Follow-ups\nNone\n')" 'no "## Proof"'

# Follow-ups that pass.
want ok "None with a full stop and a sentence" "$(body 'None. It stands on #2036.')"
want ok "None as a bullet" "$(body '- None.')"
want ok "None with a remark in brackets" "$(body 'None (the RFC has it).')"
want ok "task and lane" "$(body "- Keep the rest. Task $task, ahto-engineer.")"
want ok "task and lane, no list mark" "$(body "Keep the rest. Task $task, ahto-ui.")"
want ok "issue and login" "$(body '- Keep the rest: #1758, @someone.')"
want ok "issue link and the owner" "$(body '- Set it: https://github.com/o/r/issues/7, the owner.')"
want ok "another repository's issue with the same number" "$(body '- Keep it. o/other#12, assigned to ahto-designer.')"
want ok "lane in backticks and brackets" "$(body '- Keep it (#5, `ahto-red-team`).')"
want ok "wrapped point" "$(body "$(printf -- '- A long piece of work that\n  wraps. Task %s,\n  ahto-engineer.' $task)")"
want ok "wrapped without indent" "$(body "$(printf -- '- A long piece of work that\nwraps. Task %s, ahto-engineer.' $task)")"
want ok "Done in" "$(body '- Swift and Dart take the limit. Done in #2037 and #2050.')"
want ok "sub-points under a tracked point" "$(body "$(printf -- '- Step 1b. Task %s, ahto-engineer.\n  - the reader\n  - the writer' $task)")"
want ok "a line that introduces tracked sub-points" "$(body "$(printf -- '- Two limits:\n  - one. #3, @a\n  - two. #4, @a')")"
want ok "a paragraph that introduces a list" "$(body "$(printf 'Left for later:\n\n- one. #3, @a\n- two. #4, @a')")"
want ok "a comment and a sub-heading" "$(body "$(printf '<!-- write\nNone -->\n### Later\n\n1. one. #3, @a')")"
want ok "a comment mark in backticks hides nothing" "$(body 'None' 'A `<!--` in text.')"

# Follow-ups that fail, each quoted.
want red "no task, no name" "$(body '- Keep the rest.')" '"Keep the rest."'
want red "task without a name" "$(body "- Keep the rest. Task $task.")" "Keep the rest"
want red "name without a task" "$(body '- Keep the rest, ahto-engineer.')" "Keep the rest"
want red "a lane only spoken of" "$(body '- The ahto-ui build of #5 needs work')" "needs work"
want red "a team or a version is not a login" "$(body '- Bump @types/node, see #5')" "Bump"
want red "a login only in backticks" "$(body '- Write `@human` for #5')" "Write"
want red "its own number" "$(body '- Finish this: #12, @a.')" "Finish this"
want red "a task id of 25 characters" "$(body "- Keep it. Task ${task%?}, ahto-engineer.")" "Keep it"
want red "None in code" "$(body 'None in code. Whether it gates is open.')" "None in code"
want red "a point after None" "$(body "$(printf 'None. Two limits:\n\n- one limit')")" '"one limit"'
want red "one bad point of two" "$(body "$(printf -- '- good. #3, @a\n- bad one')")" '"bad one"'
want red "a bad sub-point under a bad point" "$(body "$(printf -- '- Steps:\n  - good. #3, @a\n  - bad')")" "Steps"
want red "the template left as it is" "$(body '<!-- say what is left -->')" "(empty)"

# Drawings.
draw() { body None "$(printf '```mermaid\n%s\n```' "$1")"; }
seq() { draw "$(printf 'sequenceDiagram\n%s' "$1")"; }
want ok "a flow chart" "$(draw 'flowchart LR; a["x; y"] --> b')"
want ok "init and a comment first" "$(draw "$(printf '%%%%{init: {}}%%%%\n%%%% note\ngraph TD\n a-->b')")"
want ok "statements on one line" "$(seq 'A->>B: x; B->>A: y')"
want ok "a trailing semicolon" "$(seq 'A->>B: x;')"
want ok "written characters and line breaks" "$(seq 'A->>B: #lt;time#gt;<br/>a < b, c > d #59; e')"
want red "semicolon in a message" "$(seq 'A->>B: read it; then write')" "semicolon"
want red "semicolon in a note" "$(seq 'Note over A,B: one; two')" "semicolon"
want red "semicolon in a block label" "$(seq "$(printf 'loop each; every\nA->>B: x\nend')")" "semicolon"
want red "a tag in a message" "$(seq 'A->>B: yes <head commit>')" "drops text"
want red "unknown first word" "$(draw 'sequence Diagram')" "does not know"
want red "never closed" "$(body None "$(printf '```mermaid\ngraph TD')")" "never closed"
want ok "mermaid quoted in a longer fence" "$(body None "$(printf '````text\n```mermaid\nnope\n```\n````')")"

# Pictures. The pull request draws one.
pic=atlas/artifacts/diagrams/art-a.svg
printf 'b10b\t%s\nffff\tsrc/x.go\nffff\tatlas/artifacts/diagrams/Bad)name.svg\n' "$pic" >"$dir/files"
echo b10b >"$dir/at-$old"
url() { echo "https://raw.githubusercontent.com/$1/$2/$pic"; }
line="Diagram: art-a"
want ok "no Diagram line" "$(body None)"
want red "no picture" "$(body None "$line")" "![art-a]($(url o/r $head))"
want ok "the picture at the head" "$(body None "$line
![d]($(url o/r $head))")"
want ok "the picture from the fork, as an img tag" "$(body None "$line
<img src=\"$(url f/r $head)\" width=\"600\">")"
want ok "an older commit with the same picture" "$(body None "$line
![d]($(url o/r $old))")"
want red "an older commit with another picture" "$(body None "$line
![d]($(url o/r 3333333333333333333333333333333333333333))")" "does not show"
want red "another repository" "$(body None "$line
![d]($(url x/y $head))")" "does not show"
want red "a link, not a picture" "$(body None "$line
[d]($(url o/r $head))")" "does not show"
want red "a picture in backticks" "$(body None "$line
\`![d]($(url o/r $head))\`")" "does not show"
: >"$dir/files"
want ok "a Diagram line and no drawn file" "$(body None "$line")"

[ "$failed" = 0 ] && echo "pr-text: ok"
exit "$failed"
