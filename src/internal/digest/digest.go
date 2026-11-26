// Package digest is the one sha256-hex helper behind the cache keys: callers choose the
// bytes, the parts are hashed as one run, and the result may be cut to its first bytes.
// The output of each caller is a stored key, so its parts and size must not change.
package digest

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
)

// Full is the size that keeps every byte of the sum.
const Full = sha256.Size

// Hex is the hex of the first size bytes of the sha256 of parts joined as they are, no
// separator added. Callers pass Full for the whole sum; a size outside 1..Full is taken
// as Full, so a mistake never cuts a key to nothing.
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

// Tagged is Hex with the "sha256:" prefix, the form the stored checksums, versions and
// fingerprints carry.
func Tagged(size int, parts ...[]byte) string { return "sha256:" + Hex(size, parts...) }

// Reader is the full hex sha256 of everything r yields and the byte count, for a body
// too large to hold in memory.
func Reader(r io.Reader) (string, int64, error) {
	h := sha256.New()
	n, err := io.Copy(h, r)
	if err != nil {
		return "", n, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}
