//go:build !cgo

package parse

// The tree-sitter grammars are C, so a build without cgo parses Go only.
var treeSitterLanguages []string

func treeSitterParser(string) string { return "" }

func treeSitter(string, []byte, Options) *Result { return nil }
