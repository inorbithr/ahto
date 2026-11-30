// Package words writes the small bits of English that answers share.
package words

import (
	"strconv"
	"unicode/utf8"
)

// Count is "1 call" or "3 calls": n and noun, with an s when n is not 1.
func Count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}

// Clip shortens s to at most n bytes plus "...", cut at a rune boundary, so a long or
// untrusted string fits in an error or a log line.
func Clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "..."
}
