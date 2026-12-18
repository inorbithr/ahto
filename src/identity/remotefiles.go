package identity

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/inorbithr/ahto/src/internal/atomicfile"
)

// ownerChecked says ownedByUs can tell who owns a file. Where it cannot (not unix) the kept
// session and the default folder are refused rather than trusted; --key and --print still work.
// A variable so a test can stand in for such a platform.
var ownerChecked = ownerCheckKnown

var errNoOwnerCheck = errors.New("identity: no owner check on this platform yet; pass --key and --print")

// ConfigHome is the user's config folder: $XDG_CONFIG_HOME, else ~/.config (the folder the
// settings file lives in too). "" when neither is known.
func ConfigHome() string {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config")
}

// RemoteDir is where a person's keys for remote gateways live: <config home>/ahto.
func RemoteDir() (string, error) {
	home := ConfigHome()
	if home == "" {
		return "", errors.New("identity: no config folder (no home folder, no XDG_CONFIG_HOME): pass --key")
	}
	return filepath.Join(home, "ahto"), nil
}

// EnsurePrivateDir makes dir (mode 0700) when it is missing. An existing one must be a real
// folder (not a symlink), owned by this user and not writable by group or others: a key and a
// session secret kept in it would otherwise be replaceable by someone else.
func EnsurePrivateDir(dir string) error {
	if !ownerChecked {
		return errNoOwnerCheck
	}
	fi, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		fi, err = os.Lstat(dir)
	}
	if err != nil {
		return err
	}
	switch {
	case !fi.IsDir():
		return fmt.Errorf("identity: %s is a symlink or not a folder; use a plain folder or pass --key", dir)
	case fi.Mode().Perm()&0o022 != 0:
		return fmt.Errorf("identity: %s can be written by others (%v); chmod 700 it", dir, fi.Mode().Perm())
	case !ownedByUs(fi):
		return fmt.Errorf("identity: %s belongs to another user", dir)
	}
	return nil
}

// DefaultKeyFile is the device key file of the gateway at base (as GatewayBase answers it) in
// dir: <host>.key, one key per gateway. The host is lowercased and the port is left out when it
// is the scheme's own (443 for https, 80 for http), so Demo.Example and demo.example:443 name
// one file; any other port follows after an underscore.
func DefaultKeyFile(dir, base string) (string, error) {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" {
		return "", fmt.Errorf("identity: %q has no host", base)
	}
	name := strings.ToLower(u.Hostname())
	if p := u.Port(); p != "" && p != map[string]string{"https": "443", "http": "80"}[u.Scheme] {
		name += "_" + p
	}
	if strings.ContainsAny(name, `/\:%`) || strings.HasPrefix(name, ".") {
		return "", fmt.Errorf("identity: cannot name a key file after the host %q: pass --key", name)
	}
	return filepath.Join(dir, name+".key"), nil
}

// SessionFile is the saved session of a key made by DefaultKeyFile: <host>.session beside it.
func SessionFile(keyFile string) string { return strings.TrimSuffix(keyFile, ".key") + ".session" }

// SaveSession keeps the session secret beside the key, mode 0600, atomically (a reader sees
// the old secret or the new one), replacing the one there.
func SaveSession(keyFile, secret string) error {
	return atomicfile.Write(SessionFile(keyFile), []byte(secret+"\n"))
}

// LoadSession reads the saved session secret. ok is false, with no error, when there is none.
// A file that is not a plain file, is not owned by this user or is open to group or others is
// an error, like the key.
func LoadSession(keyFile string) (secret string, ok bool, err error) {
	if !ownerChecked {
		return "", false, errNoOwnerCheck
	}
	path := SessionFile(keyFile)
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm()&0o077 != 0 || !ownedByUs(fi) {
		return "", false, fmt.Errorf("identity: %s is not a private file of yours (mode %v); chmod 600 it or remove it", path, fi.Mode())
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", false, err
	}
	if secret = strings.TrimSpace(string(b)); secret == "" {
		return "", false, nil
	}
	return secret, true, nil
}
