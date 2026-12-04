#!/usr/bin/env bash
# actionlint.sh type-checks every workflow under .github/workflows with the jactionlint pinned in
# mise.toml (`mise run actionlint`, the actionlint entry of ci/checks.json; #792). jactionlint is
# the maintained fork of actionlint (the mise registry deprecated actionlint for it, #808): it keeps
# actionlint's checks and reads the same expressions. zizmor is a security audit and skips
# expressions it cannot parse, so an undefined function such as replace() in an expression (#787)
# passed every check until a tag push. It fails on any correctness finding.
#
# The correctness profile is what actionlint checks; the default profile adds policy rules
# (timeouts, concurrency) and security rules that zizmor already covers, so they stay off here.
# The rule IDs shellcheck and pyflakes are ignored so the verdict does not depend on what the
# machine has installed (the CI image and a Mac differ); this check is about expressions and
# workflow syntax.
set -euo pipefail
cd "$(dirname "$0")/.."

command -v jactionlint >/dev/null || { echo "jactionlint is not installed (mise run actionlint installs it)" >&2; exit 1; }
exec jactionlint --profile correctness --no-hints -i '^(shellcheck|pyflakes)$' .github/workflows/*.yml
