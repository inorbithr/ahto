// Package words writes the small bits of English that answers share.
package words

import "strconv"

// Count is "1 call" or "3 calls": n and noun, with an s when n is not 1.
func Count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}
