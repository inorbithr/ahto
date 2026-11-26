//go:build cgo

// Package tsfunc is the tree-sitter grammar of github.com/tree-sitter-grammars/tree-sitter-func at v1.0.1-0.20240427153908-f780ca55e65e, vendored by
// scripts/grammars.sh because the grammar publishes no Go binding. Do not edit; run the
// script.
package tsfunc

// #cgo CFLAGS: -std=c11 -fPIC -w -I${SRCDIR}/src
// #include "src/parser.c"
// #if __has_include("src/scanner.c")
// #include "src/scanner.c"
// #endif
import "C"

import "unsafe"

// Module and Version are where the grammar comes from.
const (
	Module  = "github.com/tree-sitter-grammars/tree-sitter-func"
	Version = "v1.0.1-0.20240427153908-f780ca55e65e"
)

// Language is the tree-sitter language of the grammar.
func Language() unsafe.Pointer { return unsafe.Pointer(C.tree_sitter_func()) }
