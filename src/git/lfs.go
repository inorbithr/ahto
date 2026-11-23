package git

import (
	"bytes"
	"strconv"
)

// lfsPointerMax is the largest blob read as a Git LFS pointer; the LFS spec keeps
// pointers under 1,024 bytes.
const lfsPointerMax = 1024

// ParseLFSPointer reads a Git LFS pointer file: "version https://git-lfs.github.com/spec/v1",
// "oid sha256:<64 hex>" and "size <bytes>" lines. ok is false for anything else.
func ParseLFSPointer(b []byte) (oid string, size int64, ok bool) {
	if len(b) >= lfsPointerMax || !bytes.HasPrefix(b, []byte("version https://git-lfs.github.com/spec/v1\n")) {
		return "", 0, false
	}
	size = -1
	for line := range bytes.SplitSeq(b, []byte{'\n'}) {
		key, value, _ := bytes.Cut(line, []byte{' '})
		switch string(key) {
		case "oid":
			hex, found := bytes.CutPrefix(value, []byte("sha256:"))
			if !found || len(hex) != 64 || len(bytes.Trim(hex, "0123456789abcdef")) != 0 {
				return "", 0, false
			}
			oid = string(hex)
		case "size":
			n, err := strconv.ParseInt(string(value), 10, 64)
			if err != nil || n < 0 {
				return "", 0, false
			}
			size = n
		}
	}
	if oid == "" || size < 0 {
		return "", 0, false
	}
	return oid, size, true
}
