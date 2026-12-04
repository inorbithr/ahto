#!/usr/bin/env bash
# actionlint.sh type-checks every workflow under .github/workflows with the actionlint pinned in
# mise.toml (`mise run actionlint`, the actionlint entry of ci/checks.json; #792). zizmor is a
# security audit and skips expressions it cannot parse, so an undefined function such as
# replace() in an expression (#787) passed every check until a tag push. It fails on any finding
# except the one below.
#
# Known finding, suppressed on purpose (#641): release.yml calls windows.yml with
# `uses: $/.github/workflows/windows.yml`, the self-repository form GitHub accepts and actionlint
# 1.7.12 rejects as a [workflow-call] error. The pattern names that exact path, so any other
# reusable-call finding still fails. Drop it when actionlint accepts the form.
#
# shellcheck and pyflakes are switched off so the verdict does not depend on what the machine has
# installed (the CI image and a Mac differ); this check is about expressions and workflow syntax.
set -euo pipefail
cd "$(dirname "$0")/.."

command -v actionlint >/dev/null || { echo "actionlint is not installed (mise run actionlint installs it)" >&2; exit 1; }
exec actionlint -shellcheck= -pyflakes= \
  -ignore 'reusable workflow call "\$/\.github/workflows/windows\.yml" at "uses" is not following the format' \
  .github/workflows/*.yml
