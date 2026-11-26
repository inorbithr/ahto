//go:build cgo

// Package tssolidity is the tree-sitter grammar of github.com/JoranHonig/tree-sitter-solidity at v1.2.14-0.20260211092514-048fe686cb1f, vendored by
// scripts/grammars.sh because the grammar publishes no Go binding. Do not edit; run the
// script.
package tssolidity

// #cgo CFLAGS: -std=c11 -fPIC -w -I${SRCDIR}/src
// #include "src/parser.c"
// #if __has_include("src/scanner.c")
// #include "src/scanner.c"
// #endif
import "C"

import "unsafe"

// Module and Version are where the grammar comes from.
const (
	Module  = "github.com/JoranHonig/tree-sitter-solidity"
	Version = "v1.2.14-0.20260211092514-048fe686cb1f"
)

// Language is the tree-sitter language of the grammar.
func Language() unsafe.Pointer { return unsafe.Pointer(C.tree_sitter_solidity()) }
