#!/usr/bin/env bash
# grammars.sh vendors the tree-sitter grammars that publish no Go binding into
# third_party/treesitter/<name>: the generated C parser, its scanner, the tree_sitter
# headers, the licence, and a cgo binding.go with the same shape as the official bindings.
# The grammars that do publish a working Go binding are plain modules in go.mod instead
# (Circom publishes one, but its go.mod names another module path, and the Sway binding leaves its scanner out, so both are vendored).
#
#   scripts/grammars.sh          refresh every grammar to the newest commit of its default branch
#   scripts/grammars.sh <name>   refresh one
set -euo pipefail
cd "$(dirname "$0")/.."

# name  module  ref (a branch: the newest commit is taken, as the Go proxy resolves it)
grammars=(
  "solidity github.com/JoranHonig/tree-sitter-solidity master"
  "cairo github.com/starkware-libs/tree-sitter-cairo main"
  "func github.com/tree-sitter-grammars/tree-sitter-func master"
  "noir github.com/hhamud/tree-sitter-noir main"
  "circom github.com/Decurity/tree-sitter-circom main"
  "sway github.com/fuellabs/tree-sitter-sway master"
)

for g in "${grammars[@]}"; do
  read -r name module ref <<<"$g"
  [[ $# -gt 0 && $1 != "$name" ]] && continue
  json=$(GOFLAGS=-mod=mod go mod download -json "$module@$ref")
  dir=$(sed -n 's/.*"Dir": "\(.*\)",*/\1/p' <<<"$json")
  version=$(sed -n 's/.*"Version": "\(.*\)",*/\1/p' <<<"$json")
  [[ -f $dir/src/parser.c ]] || { echo "$module@$version has no src/parser.c" >&2; exit 1; }
  out=third_party/treesitter/$name
  rm -rf "$out"
  mkdir -p "$out/src/tree_sitter"
  cp "$dir/src/parser.c" "$out/src/"
  [[ -f $dir/src/scanner.c ]] && cp "$dir/src/scanner.c" "$out/src/"
  cp "$dir"/src/tree_sitter/*.h "$out/src/tree_sitter/"
  for l in LICENSE LICENSE.md LICENSE.txt COPYING; do
    [[ -f $dir/$l ]] && cp "$dir/$l" "$out/LICENSE" && break
  done
  [[ -f $out/LICENSE ]] || { echo "$module@$version has no licence file" >&2; exit 1; }
  sym=$(grep -oE 'TSLanguage \*tree_sitter_[a-z_]+\(void\)' "$out/src/parser.c" | head -1 | sed -E 's/.*\*(tree_sitter_[a-z_]+).*/\1/')
  [[ -n $sym ]] || { echo "$module@$version: no language function in parser.c" >&2; exit 1; }
  chmod -R u+w "$out"
  cat >"$out/binding.go" <<EOF
//go:build cgo

// Package ts$name is the tree-sitter grammar of $module at $version, vendored by
// scripts/grammars.sh because the grammar publishes no Go binding. Do not edit; run the
// script.
package ts$name

// #cgo CFLAGS: -std=c11 -fPIC -w -I\${SRCDIR}/src
// #include "src/parser.c"
// #if __has_include("src/scanner.c")
// #include "src/scanner.c"
// #endif
import "C"

import "unsafe"

// Module and Version are where the grammar comes from.
const (
	Module  = "$module"
	Version = "$version"
)

// Language is the tree-sitter language of the grammar.
func Language() unsafe.Pointer { return unsafe.Pointer(C.$sym()) }
EOF
  echo "$name: $module@$version ($sym)"
done
