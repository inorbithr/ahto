package p2p

import "unsafe"

// keyChunk is the size of one chunk of a keys arena.
const keyChunk = 64 << 10

// keys is where a state keeps the strings its maps are keyed by (person ids, node ids,
// credential keys). Each would be an allocation of its own, rounded up to a size class (a
// 38-byte node id takes 48), and 25,000 persons keep three of them each. Here they are
// packed one after another in 64 KB chunks, so a key costs its own length (#439).
//
// A chunk is never written after the bytes of a key are in it, which is what makes the
// strings that point into it safe to share; it is freed once no key of it is in use. A keys
// belongs to one state and, like the state, is used by one writer at a time.
type keys struct{ cur []byte }

// of is a copy of b as a string.
func (a *keys) of(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	if len(b) > keyChunk/4 {
		return string(b) // too big to share a chunk well
	}
	if cap(a.cur)-len(a.cur) < len(b) {
		a.cur = make([]byte, 0, keyChunk)
	}
	n := len(a.cur)
	a.cur = append(a.cur, b...)
	return unsafe.String(&a.cur[n], len(b)) //nolint:gosec // the bytes are never written again
}
