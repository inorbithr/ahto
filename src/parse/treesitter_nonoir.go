//go:build cgo && !noir

package parse

// optionalGrammars is empty without -tags noir; see treesitter_noir.go.
var optionalGrammars []grammarSpec
