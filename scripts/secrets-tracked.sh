#!/usr/bin/env bash
# secrets-tracked.sh fails when git tracks a file that .gitleaks.toml allowlists by path
# because it must stay local: `.env`, any `.env.*` except `.env.example`, anything under
# `.cache/`. Those path entries hide every gitleaks rule in the file (gitleaks 8.30.1, in
# both `git` and `dir` mode), so the only safe state is that they are never tracked.
# Prints each tracked path. Exit 0 clean, 1 on a hit, 2 on error (it fails closed).
set -euo pipefail
cd "$(dirname "$0")/.."

git ls-files >/dev/null || {
	echo "secrets-tracked: git ls-files failed" >&2
	exit 2
}
hits=$(git ls-files | grep -E '^(\.env(\.[^/]*)?|\.cache/.*)$' | grep -v -x '\.env\.example' || true)
if [ -n "$hits" ]; then
	echo "$hits" | awk '{ printf "%s: tracked, but .gitleaks.toml hides it from every rule; git rm --cached it\n", $0 }'
	exit 1
fi

# A commit that added one and a later commit that removed it would leave it in history,
# where the same path entries hide it from the history scan too.
past=$(git log --all --format=%h -- .env '.env.*' '.cache/*' ':!.env.example' | tr '\n' ' ')
if [ -n "$past" ]; then
	echo "secrets-tracked: .env, .env.* or .cache/ was committed in: $past" >&2
	exit 1
fi
