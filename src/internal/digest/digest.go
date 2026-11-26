// Package digest is the one sha256-hex helper behind the cache keys: callers choose the
// bytes, the parts are hashed as one run, and the result may be cut to its first bytes.
// The output of each caller is a stored key, so its parts and size must not change.
package digest

import (
	"crypto/sha256"
	"encoding/hex"
)

// Hex is the hex of the first size bytes of the sha256 of parts joined as they are, no
// separator added. A size of 0 or more than 32 keeps all 32 bytes.
func Hex(size int, parts ...[]byte) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write(p)
	}
	sum := h.Sum(nil)
	if size <= 0 || size > len(sum) {
		size = len(sum)
	}
	return hex.EncodeToString(sum[:size])
}
