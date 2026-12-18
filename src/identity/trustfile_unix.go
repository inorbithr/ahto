//go:build unix

package identity

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// maxTrustFile bounds what ReadTrustFile reads.
const maxTrustFile = 1 << 20

// ReadTrustFile reads a file that is a trust root and refuses one someone else could have put
// there. It opens the path once without following a link (O_NOFOLLOW), checks that same
// descriptor (a regular file, owned by the user, not writable by group or others) and reads from it,
// so the file checked is the file read. A parent folder that group or others can write is refused
// too. It is the mode rule LoadPeer applies to its sidecar, plus the link, the owner and the parent.
func ReadTrustFile(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	switch {
	case !fi.Mode().IsRegular():
		return nil, fmt.Errorf("identity: %s is not a regular file", path)
	case !ownedByUs(fi):
		return nil, fmt.Errorf("identity: %s is not owned by you", path)
	case writableByOthers(fi):
		return nil, fmt.Errorf("identity: %s can be written by others (%v); chmod 600 it", path, fi.Mode().Perm())
	}
	dir := filepath.Dir(path)
	di, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	if writableByOthers(di) {
		return nil, fmt.Errorf("identity: the folder %s can be written by others (%v)", dir, di.Mode().Perm())
	}
	return io.ReadAll(io.LimitReader(f, maxTrustFile))
}
