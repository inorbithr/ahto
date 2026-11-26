//go:build cgo

// Package tssway is the tree-sitter grammar of github.com/fuellabs/tree-sitter-sway at v1.0.1-0.20250902062214-9b7845ce06ec, vendored by
// scripts/grammars.sh because the grammar publishes no Go binding. Do not edit; run the
// script.
package tssway

// #cgo CFLAGS: -std=c11 -fPIC -w -I${SRCDIR}/src
// #include "src/parser.c"
// #if __has_include("src/scanner.c")
// #include "src/scanner.c"
// #endif
import "C"

import "unsafe"

// Module and Version are where the grammar comes from.
const (
	Module  = "github.com/fuellabs/tree-sitter-sway"
	Version = "v1.0.1-0.20250902062214-9b7845ce06ec"
)

// Language is the tree-sitter language of the grammar.
func Language() unsafe.Pointer { return unsafe.Pointer(C.tree_sitter_sway()) }
