#!/usr/bin/env bash
# Proof for gate-files.sh, with a stand-in for `gh` that answers from files: an ordinary pull
# request passes, one that changes a gate file or comes from outside is held until a code owner's
# unedited comment names its exact head, and an answer that is cut or out of date is refused.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
t="$(mktemp -d)"
trap 'rm -rf "$t"' EXIT
owner="$(awk '$1 == "/.github/" { print substr($2, 2); exit }' "$here/../.github/CODEOWNERS")"
h=1111111111111111111111111111111111111111
old=2222222222222222222222222222222222222222

cat >"$t/gh" <<'GH'
#!/usr/bin/env bash
# gh api [--paginate] <path> --jq <filter>
[ "$2" = --paginate ] && { path="$3"; filter="$5"; } || { path="$2"; filter="$4"; }
case "$path" in
  */files\?*) jq -r "$filter" "$T/files" ;;
  */comments\?*) jq -r "$filter" "$T/comments" ;;
  */commits\?*) jq -r "$filter" "$T/commits" ;;
  *) jq -r "$filter" "$T/pr" ;;
esac
GH
chmod +x "$t/gh"

# files <path>[<old path] ...: the pull request's changed files, with a matching count, in one
# commit of the owner's on a branch of this repository.
files() {
  jq -n '$ARGS.positional | map(split("<") | {filename: .[0]} + (if .[1] then {previous_filename: .[1]} else {} end))' --args "$@" >"$t/files"
  jq -n --arg h "$h" --arg u "$owner" --argjson n "$#" '{user: {login: $u}, head: {sha: $h, repo: {id: 5}}, changed_files: $n, commits: 1, base: {ref: "main", repo: {id: 5, default_branch: "main"}}}' >"$t/pr"
  jq -n --arg u "$owner" '[{author: {login: $u}}]' >"$t/commits"
}
# authors <login or ""> ...: one commit for each, "" for an author without an account.
authors() {
  jq -n '$ARGS.positional | map({author: (if . == "" then null else {login: .} end)})' --args "$@" >"$t/commits"
  # shellcheck disable=SC2016 # jq's own variable
  edit --argjson n "$#" '.commits = $n'
}
edit() { jq "$@" "$t/pr" >"$t/p" && mv "$t/p" "$t/pr"; } # edit <jq arguments>: change the pull request
# comment <login> <body> [edited]: the only comment on the pull request.
comment() {
  jq -n --arg u "$1" --arg b "$2" --arg e "${3:-2026-12-22T10:00:00Z}" \
    '[{user: {login: $u}, body: $b, created_at: "2026-12-22T10:00:00Z", updated_at: $e}]' >"$t/comments"
}
want() { # want <exit code> <what is tested>
  local got=0
  T="$t" PATH="${broken:+$t/$broken:}$t:$PATH" GH_REPO=o/r "$here/gate-files.sh" 7 "$h" >"$t/log" 2>&1 || got=$?
  [ "$got" = "$1" ] || { echo "FAIL: $2: exit $got, want $1" >&2; cat "$t/log" >&2; exit 1; }
}

echo '[]' >"$t/comments"
files src/lake/writer.go docs/lake.md ui/app/src/ci/view.ts atlas/rfc/0015-x.md deploy/scripts/a.sh
want 0 "an ordinary pull request"
for f in .github/workflows/ci.yml .github/CODEOWNERS mise.toml mise.lock .mise.toml mise.local.toml \
  .mise/tasks/lint .config/mise.toml ci/checks.json scripts/gate-files.sh entrypoint/check/main.go \
  src/check/run.go .golangci.yml .gitleaks.toml .gitleaksignore \
  .tool-versions proto/buf.yaml proto/buf.gen.yaml ui/app/buf.gen.yaml deploy/ansible/.ansible-lint \
  deploy/ansible/.yamllint deploy/terraform/.tflint.hcl; do
  files docs/lake.md "$f"
  want 1 "$f changed without a yes"
done
files "docs/old.yml<.github/workflows/ci.yml"
want 1 "a gate file moved away"
files $'docs/a\n.md' ci/checks.json
want 1 "a gate file beside a name with a line break"

files $'::error::x/.mise/y' '##[error]/mise.toml'
want 1 "paths that look like a command of the runner"
! grep -qE '^ *::error::x|##\[' "$t/log" || { echo "FAIL: a path can be read as a command" >&2; exit 1; }

files ci/checks.json
comment "$owner" $'\r\n'"gate: yes $h"$'\r\n'
want 0 "the owner's yes to this head"
for more in "Looks right."$'\r\n'"gate: yes $h" "gate: yes $h"$'\n'"No, wait." '```'$'\n'"gate: yes $h"$'\n''```' \
  "<!--"$'\n'"gate: yes $h"$'\n'"-->" "> gate: yes $h"; do
  comment "$owner" "$more"
  want 1 "the line inside a longer comment: $more"
done
comment "$owner" "gate: yes $old"
want 1 "a yes to an older head"
comment "$owner" "do not write gate: yes $h yet"
want 1 "the line inside another sentence"
comment "$owner" "gate: yes $h" 2026-12-22T10:05:00Z
want 1 "an edited comment"
comment "someone-else" "gate: yes $h"
want 1 "a yes from someone who is not a code owner"
comment "x$owner" "gate: yes $h"
want 1 "a login that only ends like the owner's"

comment "$owner" "gate: yes $h"
jq '.changed_files = 3001' "$t/pr" >"$t/p" && mv "$t/p" "$t/pr"
want 2 "a cut list of files"
jq --arg o "$old" '.head.sha = $o | .changed_files = 1' "$t/pr" >"$t/p" && mv "$t/p" "$t/pr"
want 2 "a head that moved on"

# From outside: whatever files it touches, it is held until the same yes.
outside() { # outside <what is tested>: held without a yes, with an old and an edited one, and opened by the owner's
  echo '[]' >"$t/comments"
  want 1 "$1"
  grep -q 'comes from outside' "$t/log" || { echo "FAIL: $1: the log does not say why" >&2; exit 1; }
  comment "$owner" "gate: yes $old"
  want 1 "$1, a yes to an older head"
  comment "$owner" "gate: yes $h" 2026-12-22T10:05:00Z
  want 1 "$1, an edited comment"
  comment stranger "gate: yes $h"
  want 1 "$1, its author's own yes"
  comment "$owner" "gate: yes $h"
  want 0 "$1, with the owner's yes"
  ! grep -q 'stranger' <(grep -v 'said yes' "$t/log") || { echo "FAIL: $1: the log names the author" >&2; exit 1; }
}
files docs/lake.md
authors "$(printf '%s' "$owner" | tr '[:lower:]' '[:upper:]')" "$owner"
echo '[]' >"$t/comments"
want 0 "two commits of the owner's, the login in capitals"
edit '.head.repo.id = 6'
outside "a head in another repository, though the author is the owner"
files docs/lake.md
edit '.head.repo = null'
outside "a fork that was deleted"
files docs/lake.md
authors "$owner" stranger "$owner"
outside "one commit by somebody else on a branch of ours"
files docs/lake.md
authors ""
outside "a commit without an account"
files docs/lake.md
authors "$owner" ""
outside "a last commit without an account"
files docs/lake.md
edit '.user.login = "stranger"'
outside "opened by somebody else from a branch of ours"
files docs/lake.md
edit '.user = null'
outside "opened by an account that is gone"
files go.mod
authors 'dependabot[bot]'
outside "Dependabot"
files docs/lake.md
authors "x$owner" "${owner}x"
outside "logins that only hold the owner's"
files ci/checks.json
authors stranger
outside "a gate file from outside"

# Who may say yes is read from CODEOWNERS: a remark there names nobody, and what is no login is refused.
mkdir -p "$t/copy/scripts" "$t/copy/.github"
cp "$here/gate-files.sh" "$t/copy/scripts/"
named() { # named <the /.github/ line's owners> <exit code> <what is tested>
  printf '* @%s\n/.github/ %s\n' "$owner" "$1" >"$t/copy/.github/CODEOWNERS"
  here="$t/copy/scripts" want "$2" "$3"
}
files docs/lake.md
authors ""
echo '[]' >"$t/comments"
named "@$owner # who may say yes" 1 "a commit without an account, beside a remark in CODEOWNERS"
authors ho
comment ho "gate: yes $h"
named "@$owner # who may say yes" 1 "a yes from a word of the remark"
comment "$owner" "gate: yes $h"
named "@$owner # who may say yes" 0 "the owner's yes, beside a remark"
named "@$owner someone" 2 "an owner without @"
named "@$owner @org/team" 2 "a team as owner"
named "# nobody" 2 "only a remark"

files docs/lake.md
comment "$owner" "gate: yes $h"
edit '.commits = 251'
want 2 "a cut list of commits"
echo '[]' >"$t/commits"
edit '.commits = 0'
want 2 "no commit at all"

# A list against another base says nothing about main, with or without a gate file in it.
files docs/lake.md
jq '.base.ref = "feat/stacked"' "$t/pr" >"$t/p" && mv "$t/p" "$t/pr"
want 2 "a base that is not the default branch"
grep -qE '^ *types: \[[^]]*\bedited\b' "$here/../.github/workflows/gate-files.yml" ||
  { echo "FAIL: a changed base must run the check again" >&2; exit 1; }

# A tool that fails while it reads the list never means "no gate file changed".
breaks() { # breaks <tool> <argument that makes it fail>
  mkdir -p "$t/no-$1"
  printf '#!/usr/bin/env bash\ncase "$*" in *%s*) exit 5 ;; esac\nexec %q "$@"\n' "$2" "$(command -v "$1")" >"$t/no-$1/$1"
  chmod +x "$t/no-$1/$1"
}
breaks jq gsub
breaks grep golangci
breaks sort -u
echo '[]' >"$t/comments"
files ci/checks.json
for tool in jq grep sort; do
  broken="no-$tool" want 2 "$tool fails"
done
# Neither do authors that cannot be compared or read mean "from us".
files docs/lake.md
rm "$t/no-grep/grep" "$t/no-jq/jq"
breaks grep -vixFf
breaks jq author.login
for tool in grep jq; do
  broken="no-$tool" want 2 "$tool fails on the authors"
done
echo "gate-files: ok"
