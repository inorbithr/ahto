package sandbox

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/inorbithr/ahto/src/egress"
	"github.com/inorbithr/ahto/src/internal/datadir"
)

// PolicyVersion is the Policy this build knows. A provider refuses any other, so a stored
// policy is never read as a newer one.
const PolicyVersion = 1

// Policy is what a sandboxed program may do. Everything not listed is denied (RFC 0061).
//
// A path in Read that lies inside a path in Write is read only there: it narrows the
// write, and no Write path may lie inside it. The landlock provider cannot enforce that
// (it grants subtrees and cannot carve one out), as with Hide.
type Policy struct {
	Version  int      `json:"version"`
	Read     []string `json:"read,omitempty"`  // absolute paths, read only
	Write    []string `json:"write,omitempty"` // absolute paths, read and write
	Hide     []string `json:"hide,omitempty"`  // paths inside Read or Write that stay unreadable
	Egress   []string `json:"egress,omitempty"`
	Ports    []uint16 `json:"ports,omitempty"`     // gate ports; empty is 443
	Gateway  bool     `json:"gateway,omitempty"`   // the gateway's MCP route; never the API
	Procs    int      `json:"procs,omitempty"`     // most processes and threads; 0 is the provider's default
	MemoryMB int      `json:"memory_mb,omitempty"` // 0 is no limit where the provider cannot enforce one
	WallSec  int      `json:"wall_sec,omitempty"`  // run time bound; 0 is the run's own

	// Sealed are names inside Write that may not be made, written, moved or removed,
	// whether or not anything is there yet: a git folder's hooks before there are any, or
	// the name of a link. A Read path does the same for what a name leads to.
	Sealed []string `json:"sealed,omitempty"`
	// GatePort is the loopback port of the caller's proxy, the one way out to other
	// hosts; 0 is none. The proxy, not the provider, holds the program to Egress.
	GatePort uint16 `json:"gate_port,omitempty"`
	// LocalPorts are loopback ports the program may connect to and listen on.
	LocalPorts []uint16 `json:"local_ports,omitempty"`
	// Sockets are unix sockets the program may connect to.
	Sockets []string `json:"sockets,omitempty"`
}

// Resolve is p with the symbolic links of every path followed, once, when the policy is
// built: the resolved path is the one that is allowed, so a policy never names a link
// that later points elsewhere. A relative, unclean or missing path is an error; nothing
// is created.
func (p Policy) Resolve() (Policy, error) {
	var errs []error
	paths := func(field string, in []string) []string {
		var out []string
		for _, path := range in {
			r, err := resolvePath(path)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", field, err))
				continue
			}
			out = append(out, r)
		}
		slices.Sort(out)
		return slices.Compact(out)
	}
	p.Read, p.Write, p.Hide = paths("read", p.Read), paths("write", p.Write), paths("hide", p.Hide)
	p.Sockets = paths("sockets", p.Sockets)
	var sealed []string
	for _, path := range p.Sealed {
		r, err := resolveName(path)
		if err != nil {
			errs = append(errs, fmt.Errorf("sealed: %w", err))
			continue
		}
		sealed = append(sealed, r)
	}
	slices.Sort(sealed)
	p.Sealed = slices.Compact(sealed)
	return p, errors.Join(errs...)
}

func resolvePath(path string) (string, error) {
	clean, err := CleanPath(path)
	if err != nil {
		return "", err
	}
	if clean != path {
		return "", fmt.Errorf("path %q is not clean; write %q", path, clean)
	}
	r, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("path %q: %w", path, err)
	}
	return r, nil
}

// resolveName is path with the links of its folder followed, as far as that exists. The
// last name is kept as it is, there or not, a link or not: it is the name that is held.
func resolveName(path string) (string, error) {
	clean, err := CleanPath(path)
	if err != nil {
		return "", err
	}
	if clean != path {
		return "", fmt.Errorf("path %q is not clean; write %q", path, clean)
	}
	rest := filepath.Base(path)
	for q := filepath.Dir(path); ; q = filepath.Dir(q) {
		r, err := filepath.EvalSymlinks(q)
		if err == nil {
			if fi, err := os.Stat(r); err != nil || !fi.IsDir() {
				return "", fmt.Errorf("path %q: %q is not a folder", path, q)
			}
			return filepath.Join(r, rest), nil
		}
		// A file in the middle of the path (ENOTDIR) is an error too.
		if !errors.Is(err, fs.ErrNotExist) || filepath.Dir(q) == q {
			return "", fmt.Errorf("path %q: %w", path, err)
		}
		rest = filepath.Join(filepath.Base(q), rest)
	}
}

// temporary are the shared temporary folders no program may write as a whole. The
// caller's own, $TMPDIR, is one more: on macOS it is a folder of the user that every
// program of theirs shares. A run writes a folder of its own below them.
var temporary = []string{"/tmp", "/var/tmp", "/dev/shm"}

// Validate refuses a policy a provider must not apply. p is as Resolve answers it: a path
// that is a link by now is refused. protected are folders no policy may reach, besides
// the gateway's data folder, which is always one: the node key's folders.
func (p Policy) Validate(protected ...string) error {
	if p.Version != PolicyVersion {
		return fmt.Errorf("policy version %d is not one this ahto knows (%d)", p.Version, PolicyVersion)
	}
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	protected = append(slices.Clone(protected), datadir.Join())
	home, _ := os.UserHomeDir()
	check := func(field, path string) bool {
		r, err := resolvePath(path)
		switch {
		case err != nil:
			bad("%s: %w", field, err)
		case r != path:
			bad("%s: path %q is a link to %q", field, path, r)
		default:
			return true
		}
		return false
	}
	reach := func(field string, paths []string) {
		for _, path := range paths {
			if !check(field, path) {
				continue
			}
			if path == "/proc" || path == "/sys" {
				bad("%s: %s as a whole is refused", field, path)
			}
			for _, d := range protected {
				// Both ways: a path below the folder, and one that holds it.
				if d != "" && (inside(path, d) || inside(d, path)) {
					bad("%s: %q reaches %q, where ahto keeps its keys and data", field, path, d)
				}
			}
			if i := slices.IndexFunc(p.Hide, func(h string) bool { return inside(path, h) }); i >= 0 {
				bad("%s: %q is inside the hidden %q", field, path, p.Hide[i])
			}
		}
	}
	reach("read", p.Read)
	reach("write", p.Write)
	for _, path := range p.Write {
		if home != "" && inside(home, path) {
			bad("write: %q holds the whole home folder", path)
		}
		for _, t := range append(slices.Clone(temporary), filepath.Clean(os.TempDir())) {
			if exists(t) && inside(t, path) {
				bad("write: %q holds the whole of %s; give a folder of its own", path, t)
			}
		}
	}
	for _, ro := range p.Read {
		if !slices.ContainsFunc(p.Write, func(w string) bool { return inside(ro, w) }) {
			continue
		}
		for _, w := range p.Write {
			if inside(w, ro) {
				bad("write: %q is inside %q, which is read only", w, ro)
			}
		}
	}
	for _, path := range p.Hide {
		if !check("hide", path) {
			continue
		}
		in := func(dir string) bool { return inside(path, dir) }
		if !slices.ContainsFunc(p.Read, in) && !slices.ContainsFunc(p.Write, in) {
			bad("hide: %q is not inside read or write", path)
		}
	}
	for _, h := range p.Egress {
		if err := egress.CheckName(h); err != nil {
			errs = append(errs, err)
		}
	}
	if slices.Contains(p.Ports, 0) {
		bad("ports: 0 is not a port")
	}
	if slices.Contains(p.LocalPorts, 0) {
		bad("local_ports: 0 is not a port")
	}
	for _, path := range p.Sockets {
		if !check("sockets", path) {
			continue
		}
		if fi, err := os.Stat(path); err != nil || fi.Mode()&fs.ModeSocket == 0 {
			bad("sockets: %q is not a unix socket", path)
		}
		for _, d := range protected {
			if d != "" && inside(path, d) {
				bad("sockets: %q is in %q, where ahto keeps its keys and data", path, d)
			}
		}
	}
	for _, path := range p.Sealed {
		if r, err := resolveName(path); err != nil {
			bad("sealed: %w", err)
		} else if r != path {
			bad("sealed: path %q is a link to %q", path, r)
		}
	}
	if p.Procs < 0 || p.MemoryMB < 0 || p.WallSec < 0 {
		bad("procs, memory_mb and wall_sec are 0 or more")
	}
	return errors.Join(errs...)
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// inside is datadir.Within, and also compares the files themselves, so that another
// spelling of dir (a case-insensitive or doubly mounted file system) is seen too.
func inside(path, dir string) bool {
	if datadir.Within(path, dir) {
		return true
	}
	d, err := os.Stat(dir)
	if err != nil {
		return false
	}
	for q := path; ; q = filepath.Dir(q) {
		if fi, err := os.Stat(q); err == nil && os.SameFile(fi, d) {
			return true
		}
		if filepath.Dir(q) == q {
			return false
		}
	}
}
