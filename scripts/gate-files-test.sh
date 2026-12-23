#!/usr/bin/env bash
# Proof for gate-files.sh, with a stand-in for `gh` that answers from files: an ordinary pull
# request passes, one that changes a gate file is held until a code owner's unedited comment
# names its exact head, and an answer that is cut or out of date is refused.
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
  *) jq -r "$filter" "$T/pr" ;;
esac
GH
chmod +x "$t/gh"

# files <path>[<old path] ...: the pull request's changed files, with a matching count.
files() {
  jq -n '$ARGS.positional | map(split("<") | {filename: .[0]} + (if .[1] then {previous_filename: .[1]} else {} end))' --args "$@" >"$t/files"
  jq -n --arg h "$h" --argjson n "$#" '{head: {sha: $h}, changed_files: $n, base: {ref: "main", repo: {default_branch: "main"}}}' >"$t/pr"
}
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

files ci/checks.json
comment "$owner" "Looks right."$'\r\n'"gate: yes $h"$'\r\n'
want 0 "the owner's yes to this head"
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
echo "gate-files: ok"
