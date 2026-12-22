//go:build unix

package identity

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// maxTrustFile is the largest file ReadTrustFile accepts.
const maxTrustFile = 1 << 20

// ReadTrustFile reads a file that is a trust root and refuses one someone else could have put
// there. It opens the path once without following a link (O_NOFOLLOW), checks that same
// descriptor (a regular file, owned by the user, not writable by group or others) and reads from it,
// so the file checked is the file read. The parent folder must be the user's or root's and not
// writable by group or others: its owner can swap the file. A file over maxTrustFile is refused, not
// cut. It is the mode rule LoadPeer applies to its sidecar, plus the link, the owner and the parent.
func ReadTrustFile(path string) ([]byte, error) {
	// O_NONBLOCK keeps a FIFO from blocking the open; the regular-file check below refuses it.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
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
	if err := checkTrustDir(dir, di, os.Getuid()); err != nil {
		return nil, err
	}
	// One byte past the cap tells a file that is too large from one that just fits, even if it grows.
	b, err := io.ReadAll(io.LimitReader(f, maxTrustFile+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxTrustFile {
		return nil, fmt.Errorf("identity: %s is larger than %d bytes", path, maxTrustFile)
	}
	return b, nil
}

// checkTrustDir refuses a folder whose files someone other than uid or root could replace: its owner
// can, whatever its mode says, and so can anyone its mode lets write.
func checkTrustDir(dir string, di fs.FileInfo, uid int) error {
	st, ok := di.Sys().(*syscall.Stat_t)
	switch {
	case !ok || (int(st.Uid) != uid && st.Uid != 0):
		return fmt.Errorf("identity: the folder %s belongs to another user", dir)
	case writableByOthers(di):
		return fmt.Errorf("identity: the folder %s can be written by others (%v)", dir, di.Mode().Perm())
	}
	return nil
}
