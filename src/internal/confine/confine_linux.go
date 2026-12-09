//go:build linux

package confine

import (
	"fmt"
	"os"
	"os/exec"
)

// systemDirs are bound read-only into the view; a symlink among them (/bin on a merged-/usr
// system) is made again. Nothing of /home, /root, /run, /var, /mnt, /media or /opt is in it.
var systemDirs = []string{"/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/libx32"}

// etcEntries are the only parts of /etc in the view: the loader, the account names, name
// resolution and the certificates.
var etcEntries = []string{
	"ld.so.cache", "ld.so.conf", "ld.so.conf.d", "passwd", "group", "nsswitch.conf", "hosts",
	"resolv.conf", "host.conf", "ssl", "ca-certificates", "ca-certificates.conf", "localtime",
	"alternatives", "os-release",
}

// Cmd runs cmd inside bubblewrap (bwrap), the sandbox tool Claude Code's own Linux sandbox
// uses: new user (the caller's uid only), mount, pid, IPC and UTS namespaces, and a new
// network namespace unless open, no capability, no new privileges. The root is a tmpfs with
// the system's folders bound read-only, a /proc of the new pid namespace, a /dev of the
// basic nodes, an empty /tmp, and v's folders bound; nothing else of the host exists there.
// Pathname unix sockets outside the view are not in it, abstract ones belong to the network
// namespace, and no host process is in the pid namespace.
//
// bwrap, not the namespaces called directly: on a host that restricts unprivileged user
// namespaces with AppArmor (Ubuntu 24.04) a plain process may create them but may not mount
// in them, and the distribution's bwrap profile is what allows it. Without bwrap, or where it
// cannot start, the error wraps ErrNoConfinement.
func Cmd(cmd *exec.Cmd, v View, open bool) error {
	bwrap, err := exec.LookPath("bwrap")
	if err != nil {
		return fmt.Errorf("%w: bubblewrap (bwrap) is not installed", ErrNoConfinement)
	}
	if len(cmd.Args) == 0 {
		return fmt.Errorf("%w: no command", ErrNoConfinement)
	}
	args := []string{"bwrap", "--unshare-user", "--unshare-ipc", "--unshare-pid", "--unshare-uts",
		"--die-with-parent", "--new-session", "--cap-drop", "ALL"}
	if !open {
		args = append(args, "--unshare-net")
	}
	for _, d := range systemDirs {
		fi, err := os.Lstat(d)
		switch {
		case err != nil:
		case fi.Mode()&os.ModeSymlink != 0:
			t, err := os.Readlink(d)
			if err != nil {
				return err
			}
			args = append(args, "--symlink", t, d)
		default:
			args = append(args, "--ro-bind", d, d)
		}
	}
	for _, n := range etcEntries {
		args = append(args, "--ro-bind-try", "/etc/"+n, "/etc/"+n)
	}
	args = append(args, "--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp")
	for _, p := range v.RO {
		args = append(args, "--ro-bind", p, p)
	}
	for _, p := range v.RW {
		args = append(args, "--bind", p, p)
	}
	if cmd.Dir != "" {
		args = append(args, "--chdir", cmd.Dir)
	}
	args = append(args, "--")
	cmd.Path, cmd.Args = bwrap, append(args, cmd.Args...)
	return nil
}
