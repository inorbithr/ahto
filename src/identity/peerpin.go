package identity

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/inorbithr/ahto/src/internal/atomicfile"
)

// PeerFile is the sidecar of a device key file at keyFile: the gateway's peer id the key joined,
// kept beside the key so a later sign-in trusts that gateway only (trust on first use, remembered).
func PeerFile(keyFile string) string { return keyFile + ".peer" }

// StorePeer writes the peer id beside the key file, mode 0600, atomically and once as the key is
// written (atomicfile in an os.Root of its folder); an existing sidecar is an error.
func StorePeer(keyFile, peer string) error {
	root, err := os.OpenRoot(filepath.Dir(keyFile))
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return atomicfile.WriteOnce(root, filepath.Base(PeerFile(keyFile)), []byte(peer+"\n"))
}

// LoadPeer reads the peer id kept beside the key file. ok is false, with no error, when there is
// no sidecar (a key made before it existed). A sidecar that group or others can write, or that is
// empty, is an error: anyone able to write it could point the sign-in at another gateway.
func LoadPeer(keyFile string) (peer string, ok bool, err error) {
	path := PeerFile(keyFile)
	fi, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if writableByOthers(fi) {
		return "", false, fmt.Errorf("identity: %s can be written by others (%v); chmod 600 it", path, fi.Mode().Perm())
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", false, err
	}
	if peer = strings.TrimSpace(string(b)); peer == "" {
		return "", false, fmt.Errorf("identity: %s is empty; remove it to ask the gateway again", path)
	}
	return peer, true, nil
}

// writableByOthers is the one mode rule of a file the gateway trusts: group or others can write it.
func writableByOthers(fi fs.FileInfo) bool { return fi.Mode().Perm()&0o022 != 0 }

// CheckTrustFile refuses a file that is a trust root and could have been put there by someone
// else: a symlink or other non-regular file, one the user does not own, or one group or others can
// write. It is the check LoadPeer applies to its sidecar, plus the owner and the link.
func CheckTrustFile(path string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	switch {
	case !fi.Mode().IsRegular():
		return fmt.Errorf("identity: %s is not a regular file (a link is refused)", path)
	case !ownedByUs(fi):
		return fmt.Errorf("identity: %s is not owned by you", path)
	case writableByOthers(fi):
		return fmt.Errorf("identity: %s can be written by others (%v); chmod 600 it", path, fi.Mode().Perm())
	}
	return nil
}
