#!/usr/bin/env bash
# deploy-check.sh checks the DevOps helpers under deploy/ without touching any cloud or
# server: `scripts/deploy-check.sh terraform` runs fmt, init -backend=false, validate and
# tflint on every module, provider directory and example under deploy/terraform.
# `mise run deploy:terraform` runs it with the tools pinned in mise.toml. To add a helper,
# add its case below and a task in mise.toml (deploy/README.md).
set -euo pipefail
cd "$(dirname "$0")/.."

terraform_check() {
  command -v terraform >/dev/null || { echo "terraform is not installed (mise run deploy:terraform installs it)" >&2; exit 1; }
  terraform fmt -check -recursive deploy/terraform
  local dir
  # Every directory with a .tf file is a root or a module; each is validated on its own.
  while IFS= read -r dir; do
    echo "== $dir"
    terraform -chdir="$dir" init -backend=false -input=false >/dev/null
    terraform -chdir="$dir" validate
    if tflint --version >/dev/null 2>&1; then
      tflint --config="$PWD/deploy/terraform/.tflint.hcl" --chdir="$dir"
    else
      echo "tflint is not installed, skipped" >&2
    fi
  done < <(find deploy/terraform -name '*.tf' -not -path '*/.terraform/*' -exec dirname {} \; | sort -u)
}

case ${1:-} in
  terraform) terraform_check ;;
  *) echo "usage: $0 terraform" >&2; exit 2 ;;
esac
