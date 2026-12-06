// Package redact makes untrusted text fit to keep or to show: what an agent read or
// wrote, keys and tokens too, reaches a store or a view only through Text.
package redact

import (
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/internal/words"
	"github.com/inorbithr/ahto/src/secscan"
)

// clipped is what words.Clip adds to a text it cut; Text leaves room for it.
const clipped = "..."

// Text is s printable only (words.Printable: no terminal escapes), its secrets masked
// (secscan.Redact), the passwords and query strings of its URLs dropped (git.Redact),
// and cut to at most n bytes, ending in "..." when it was cut. s is cut to twice n
// before the scan, so a long text costs no more than that.
func Text(s string, n int) string {
	t, _ := TextCut(s, n)
	return t
}

// TextCut is Text, and whether it cut s.
func TextCut(s string, n int) (string, bool) {
	c := git.Redact(secscan.Redact(words.Printable(words.Clip(s, 2*n))))
	return words.Clip(c, n-len(clipped)), len(s) > 2*n || len(c) > n-len(clipped)
}
