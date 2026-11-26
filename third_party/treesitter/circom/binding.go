//go:build cgo

// Package tscircom is the tree-sitter grammar of github.com/Decurity/tree-sitter-circom at v0.0.0-20261018084425-75f447fd955e, vendored by
// scripts/grammars.sh because the grammar publishes no Go binding. Do not edit; run the
// script.
package tscircom

// #cgo CFLAGS: -std=c11 -fPIC -w -I${SRCDIR}/src
// #include "src/parser.c"
// #if __has_include("src/scanner.c")
// #include "src/scanner.c"
// #endif
import "C"

import "unsafe"

// Module and Version are where the grammar comes from.
const (
	Module  = "github.com/Decurity/tree-sitter-circom"
	Version = "v0.0.0-20261018084425-75f447fd955e"
)

// Language is the tree-sitter language of the grammar.
func Language() unsafe.Pointer { return unsafe.Pointer(C.tree_sitter_circom()) }
