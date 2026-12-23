#!/usr/bin/env bash
# Holds a pull request that changes a gate file (what decides whether a pull request passes)
# until a code owner of /.github/ says yes to its exact head commit (RFC 0015).
#   GH_REPO=<owner/name> scripts/gate-files.sh <pull request> <head commit>
# The yes is a comment on the pull request with this line, never edited afterwards:
#   gate: yes <the full head commit>
# Exit 0: no gate file changed, or the yes is there. Exit 1: held. Exit 2: it cannot tell.
# Run it from main's copy. It reads paths and comments through `gh`, never the change itself.
set -euo pipefail

pr="${1:?usage: gate-files.sh <pull request> <head commit>}"
head="${2:?usage: gate-files.sh <pull request> <head commit>}"
repo="${GH_REPO:?GH_REPO is not set}"
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
[[ "$pr" =~ ^[0-9]+$ ]] || { echo "::error::'$pr' is not a pull request number" >&2; exit 2; }
[[ "$head" =~ ^[0-9a-f]{40}$ ]] || { echo "::error::the head must be a full commit id" >&2; exit 2; }

# What decides a verdict: the workflows, the task runner and its tools, the check list and the
# program that runs it, the linters' rules, and the scripts the checks run.
gate='^(\.github/|ci/|scripts/|entrypoint/check/|src/check/|(.*/)?\.?mise(\.[^/]*)?\.(toml|lock)$|(.*/)?\.?mise/|(.*/)?\.tool-versions$|(.*/)?\.(golangci\.|gitleaks|ansible-lint|yamllint|tflint\.)|(.*/)?buf(\.[^/]*)?\.yaml$)'

read -r now count base main < <(gh api "repos/$repo/pulls/$pr" \
  --jq '"\(.head.sha) \(.changed_files) \(.base.ref) \(.base.repo.default_branch)"') ||
  { echo "::error::could not read pull request $pr" >&2; exit 2; }
if [ "$now" != "$head" ]; then
  echo "::error::the head is now $now, not $head: the run for the newer commit decides" >&2
  exit 2
fi
# GitHub lists the changes against the pull request's base, so only a list against main counts.
if [ -z "$main" ] || [ "$base" != "$main" ]; then
  echo "::error::the base is $base, not the default branch, so this cannot tell" >&2
  exit 2
fi

# One line per file: its path, and the old path of a moved one, as JSON so that no name can
# break a line. GitHub lists at most 3000 files, so a shorter list than the count is refused.
files="$(gh api --paginate "repos/$repo/pulls/$pr/files?per_page=100" --jq '.[] | [.filename, .previous_filename // empty] | @json')"
listed="$(printf '%s' "$files" | grep -c '^' || true)"
if [ "$listed" != "$count" ]; then
  echo "::error::GitHub listed $listed of $count changed files, so this cannot tell" >&2
  exit 2
fi
paths="$(printf '%s\n' "$files" | jq -r '.[] | gsub("[\\n\\r]"; "?")' | sort -u)" ||
  { echo "::error::could not read the list of changed files" >&2; exit 2; }
# grep answers 1 for "no match"; anything above is a failure and never means "no gate file".
hits="$(printf '%s\n' "$paths" | grep -E "$gate")" || [ $? -eq 1 ] ||
  { echo "::error::could not compare the changed files" >&2; exit 2; }
if [ -z "$hits" ]; then
  echo "No gate file changed."
  exit 0
fi
echo "Gate files changed:"
printf '%s\n' "$hits" | sed 's/^/  /'

owners="$(awk '$1 == "/.github/" { for (i = 2; i <= NF; i++) print substr($i, 2) }' "$here/../.github/CODEOWNERS")"
[ -n "$owners" ] || { echo "::error::CODEOWNERS names nobody for /.github/" >&2; exit 2; }
# The authors of an unedited comment that has the line for this head.
yes="$(gh api --paginate "repos/$repo/issues/$pr/comments?per_page=100" --jq '.[]
  | select(.created_at == .updated_at)
  | select(.body | split("\n") | map(rtrimstr("\r")) | index("gate: yes '"$head"'"))
  | .user.login')"
while read -r who; do
  if [ -n "$who" ] && printf '%s\n' "$owners" | grep -qixF -- "$who"; then
    echo "$who said yes to $head."
    exit 0
  fi
done <<<"$yes"
echo "::error::This pull request changes gate files and waits for a code owner's comment: gate: yes $head" >&2
exit 1
