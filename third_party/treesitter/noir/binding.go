//go:build cgo

// Package tsnoir is the tree-sitter grammar of github.com/hhamud/tree-sitter-noir at v0.0.0-20260325141652-89cc4dbbfbc4, vendored by
// scripts/grammars.sh because the grammar publishes no Go binding. Do not edit; run the
// script.
package tsnoir

// #cgo CFLAGS: -std=c11 -fPIC -w -I${SRCDIR}/src
// #include "src/parser.c"
// #if __has_include("src/scanner.c")
// #include "src/scanner.c"
// #endif
import "C"

import "unsafe"

// Module and Version are where the grammar comes from.
const (
	Module  = "github.com/hhamud/tree-sitter-noir"
	Version = "v0.0.0-20260325141652-89cc4dbbfbc4"
)

// Language is the tree-sitter language of the grammar.
func Language() unsafe.Pointer { return unsafe.Pointer(C.tree_sitter_noir()) }
