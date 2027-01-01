#!/usr/bin/env bash
# Holds a pull request that changes a gate file (what decides whether a pull request passes),
# and every one from outside, until a code owner of /.github/ says yes to its exact head commit
# (RFC 0015, RFC 0075). From outside: its head is in another repository, or whoever opened it or
# wrote one of its commits is not a code owner of /.github/.
#   GH_REPO=<owner/name> scripts/gate-files.sh <pull request> <head commit>
# The yes is a comment on the pull request with this line and nothing else, never edited afterwards:
#   gate: yes <the full head commit>
# Exit 0: neither, or the yes is there. Exit 1: held. Exit 2: it cannot tell.
# Run it from main's copy. It reads paths, authors and comments through `gh`, never the change itself.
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

read -r now count commits from ours opener base main < <(gh api "repos/$repo/pulls/$pr" \
  --jq '"\(.head.sha) \(.changed_files) \(.commits) \(.head.repo.id // "gone") \(.base.repo.id) @\(.user.login // "") \(.base.ref) \(.base.repo.default_branch)"') ||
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
# A remark after # names nobody. Anything else than a login (a team, an address) cannot be compared.
owners="$(awk '$1 == "/.github/" { for (i = 2; i <= NF && $i !~ /^#/; i++) print $i }' "$here/../.github/CODEOWNERS")"
[ -n "$owners" ] || { echo "::error::CODEOWNERS names nobody for /.github/" >&2; exit 2; }
if printf '%s\n' "$owners" | grep -qvE '^@[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?$'; then
  echo "::error::CODEOWNERS names something for /.github/ that is not a login" >&2
  exit 2
fi

# The GitHub account of each commit's author, an empty line for a commit without one. GitHub lists
# at most 250 commits, so a shorter list than the count is refused.
authors="$(gh api --paginate "repos/$repo/pulls/$pr/commits?per_page=100" --jq '.[] | "@" + (.author.login // "")')" ||
  { echo "::error::could not read the commits" >&2; exit 2; }
listed="$(printf '%s' "$authors" | grep -c '^' || true)"
if [ "$listed" != "$commits" ] || [ "$listed" = 0 ]; then
  echo "::error::GitHub listed $listed of $commits commits, so this cannot tell" >&2
  exit 2
fi
strangers="$(printf '%s\n' "$opener" "$authors" | grep -vixFf <(printf '%s\n' "$owners"))" || [ $? -eq 1 ] ||
  { echo "::error::could not compare the authors" >&2; exit 2; }
outside=""
if [ "$from" != "$ours" ] || [ -n "$strangers" ]; then outside=yes; fi

if [ -z "$hits" ] && [ -z "$outside" ]; then
  echo "No gate file changed, and nothing comes from outside."
  exit 0
fi
if [ -n "$hits" ]; then
  echo "Gate files changed:"
  # Never at the start of a line, where the runner would take a path for one of its commands.
  printf '%s\n' "$hits" | sed 's/##\[/#[/g; s/^/- /'
fi
if [ -n "$outside" ]; then echo "This change comes from outside."; fi

# The authors of an unedited comment that is the line for this head: a longer one may only quote it.
yes="$(gh api --paginate "repos/$repo/issues/$pr/comments?per_page=100" --jq '.[]
  | select(.created_at == .updated_at)
  | select((.body | gsub("^\\s+|\\s+$"; "")) == "gate: yes '"$head"'")
  | "@" + (.user.login // "")')"
while read -r who; do
  if printf '%s\n' "$owners" | grep -qixF -- "$who"; then
    echo "${who#@} said yes to $head."
    exit 0
  fi
done <<<"$yes"
echo "::error::This pull request waits for a code owner's comment: gate: yes $head" >&2
exit 1
