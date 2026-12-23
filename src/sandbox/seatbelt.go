package sandbox

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// The Seatbelt profile of a Policy (RFC 0061 section 5). It is written from nothing, with
// no import of Apple's system.sb, which allows far more lookups and system calls than a
// shell, git or node need. No path is ever part of the text: each one is a parameter
// given with -D, so no file name can change a rule. The text is made on every system, so
// that it is tested on every system; only seatbelt_darwin.go runs it.
//
// Of the rules that match an operation the last one wins, so every deny below comes after
// the allows it narrows.

const seatbeltHead = `(version 1)
(deny default)

; processes: signals and information only within this sandbox. Another process's arguments
; and environment are a sysctl, so process-info does not cover them: kern.procargs is
; refused by name below, for every process.
(allow process-fork)
(allow signal (target same-sandbox))
(deny process-info*)
(allow process-info* (target same-sandbox))
(allow sysctl-read)
(deny sysctl-read (sysctl-name-prefix "kern.procargs"))

; files: the names, sizes and times of any path can be asked, contents only as listed
(allow file-read-metadata)
(allow file-read* (literal "/"))

; devices, and terminals of the program's own. The caller's terminal is already open;
; another one cannot be opened. Typing into a terminal (TIOCSTI) is refused.
(allow file-read* file-write-data (literal "/dev/null") (literal "/dev/zero") (literal "/dev/dtracehelper"))
(allow file-read* (literal "/dev/random") (literal "/dev/urandom"))
(allow file-read* file-write* (literal "/dev/tty"))
(allow pseudo-tty)
(allow file-read* (literal "/dev"))
(allow file-read* file-write* file-ioctl (literal "/dev/ptmx"))
(allow file-read* file-write* (require-all (regex #"^/dev/ttys[0-9]+") (extension "com.apple.sandbox.pty")))
(allow file-ioctl (literal "/dev/tty") (regex #"^/dev/ttys[0-9]+") (literal "/dev/dtracehelper"))
(deny file-ioctl (ioctl-command #x80017472))

; services: user and group names, and checking a certificate. Nothing that starts a
; program outside the sandbox, reads the clipboard or gives out a stored login.
(allow mach-lookup
  (global-name "com.apple.system.opendirectoryd.libinfo")
  (global-name "com.apple.trustd.agent"))
`

// seatbeltProfile is the profile of p, and the NAME=value parameters it names. p is as
// Resolve answers it and has passed Validate. programs are the files of the program to
// start, readable and runnable wherever they are.
func seatbeltProfile(p Policy, programs []string) (text string, params []string) {
	var b strings.Builder
	b.WriteString(seatbeltHead)
	// filters defines a parameter for each path and returns the filters that name them.
	filters := func(prefix string, paths []string, forms ...string) string {
		var f strings.Builder
		for i, path := range paths {
			name := fmt.Sprintf("%s%d", prefix, i)
			params = append(params, name+"="+path)
			for _, form := range forms {
				fmt.Fprintf(&f, "\n  (%s (param %q))", form, name)
			}
		}
		return f.String()
	}
	rule := func(comment, head, filter string) {
		if filter != "" {
			fmt.Fprintf(&b, "\n; %s\n(%s%s)\n", comment, head, filter)
		}
	}
	const read = "allow file-read* process-exec* file-map-executable"
	rule("read", read, filters("READ", p.Read, "subpath"))
	writes := filters("WRITE", p.Write, "subpath")
	rule("read and write", read+" file-write*", writes)
	rule("the program", read, filters("PROGRAM", programs, "literal"))
	b.WriteString("\n; stored keys of the whole machine, inside /Library\n(deny file-read* (subpath \"/Library/Keychains\"))\n")

	// Read only inside a writable folder: what exists (Read) and what may not be made.
	var readOnly []string
	for _, path := range p.Read {
		if slices.ContainsFunc(p.Write, func(w string) bool { return inside(path, w) }) {
			readOnly = append(readOnly, path)
		}
	}
	readOnly = append(readOnly, p.Sealed...)
	rule("read only, existing or not", "deny file-write*", filters("KEEP", readOnly, "literal", "subpath"))
	rule("hidden", "deny file-read* file-write* file-map-executable process-exec*",
		filters("HIDE", p.Hide, "literal", "subpath"))
	// A rule names a path, so no folder above a narrowed one may be renamed, removed or
	// replaced: the same files would then be reached by a name no rule holds.
	rule("the folders above them stay where they are", "deny file-write-unlink",
		filters("ABOVE", above(slices.Concat(readOnly, p.Hide), p.Write), "literal"))

	var sockets strings.Builder
	for i, path := range p.Sockets {
		params = append(params, fmt.Sprintf("SOCKET%d=%s", i, path))
		fmt.Fprintf(&sockets, "\n  (remote unix-socket (path-literal (param \"SOCKET%d\")))", i)
	}
	rule("unix sockets the caller named", "allow network-outbound", sockets.String())
	// "localhost" is this machine: its loopback and its own addresses.
	if p.GatePort != 0 {
		fmt.Fprintf(&b, "\n; the caller's proxy\n(allow network-outbound (remote ip \"localhost:%d\"))\n", p.GatePort)
	}
	for _, port := range p.LocalPorts {
		fmt.Fprintf(&b, "\n; a port of the program's own\n(allow network-outbound (remote ip \"localhost:%d\"))\n"+
			"(allow network-bind network-inbound (local ip \"localhost:%d\"))\n", port, port)
	}
	return b.String(), params
}

// above are the folders from each path up to the writable folders that hold it.
func above(paths, roots []string) []string {
	var out []string
	for _, path := range paths {
		for dir := filepath.Dir(path); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
			if !slices.ContainsFunc(roots, func(r string) bool { return inside(dir, r) }) {
				break
			}
			out = append(out, dir)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
