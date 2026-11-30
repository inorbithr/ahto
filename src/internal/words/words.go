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

// Clip keeps s to at most max bytes: a longer s is cut at a character boundary and ends
// with "…", which counts in max.
func Clip(s string, max int) string {
	const dots = "…"
	if len(s) <= max {
		return s
	}
	if max < len(dots) {
		return ""
	}
	cut := max - len(dots)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + dots
}
