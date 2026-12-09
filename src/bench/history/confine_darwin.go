//go:build darwin

package history

import (
	"fmt"
	"os/exec"
	"strings"
)

// sandboxExec is macOS's sandbox launcher. It is deprecated by Apple but works without root.
const sandboxExec = "/usr/bin/sandbox-exec"

// systemReads are the folders the shell, the loader and the system's tools read; each is the
// real path (/etc, /tmp and /var are links into /private). Nothing of /Users, /Volumes,
// /opt or the temp folders is in the list.
var systemReads = []string{
	"/usr", "/bin", "/sbin", "/System", "/Library", "/private/etc", "/private/var/db",
	"/private/var/select", "/dev", "/Applications/Xcode.app", "/Library/Developer",
}

// profile is the sandbox profile of view v: no network unless open, no write outside the
// view's read-write paths (and /dev/null and the terminal), no read of file contents outside
// the system folders and the view. File names and sizes stay visible (file-read-metadata),
// contents and folder listings do not, but the root folder itself can be listed (every program
// reads it).
func (v view) profile(open bool) string {
	var p strings.Builder
	p.WriteString("(version 1)(allow default)")
	if open {
		p.WriteString(`(deny network* (remote unix-socket))`) // the bench's own sockets stay out of reach
	} else {
		p.WriteString("(deny network*)")
	}
	p.WriteString("(deny file-read-data)(deny file-write*)")
	subs := func(ps []string) string {
		var b strings.Builder
		for _, s := range ps {
			fmt.Fprintf(&b, "(subpath %q)", s)
		}
		return b.String()
	}
	fmt.Fprintf(&p, `(allow file-read-data (literal "/") %s %s %s)`, subs(systemReads), subs(v.ro), subs(v.rw))
	fmt.Fprintf(&p, "(allow file-write* %s)", subs(v.rw))
	p.WriteString(`(allow file-write* (literal "/dev/null") (literal "/dev/tty") (regex #"^/dev/fd/"))`)
	return p.String()
}

// confineCmd runs cmd under sandbox-exec with the profile of v.
func confineCmd(cmd *exec.Cmd, v view, open bool) error {
	cmd.Args = append([]string{sandboxExec, "-p", v.profile(open)}, cmd.Args...)
	cmd.Path = sandboxExec
	return nil
}
