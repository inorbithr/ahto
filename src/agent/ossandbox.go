package agent

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/inorbithr/ahto/src/egress"
	"github.com/inorbithr/ahto/src/internal/datadir"
	"github.com/inorbithr/ahto/src/internal/gitdir"
	"github.com/inorbithr/ahto/src/sandbox"
)

// The values of agents.os_sandbox (RFC 0061).
const (
	OSSandboxOff     = "off"
	OSSandboxAuto    = "auto"
	OSSandboxRequire = "require"
	OSSandboxGate    = "gate"
	OSSandboxNoNet   = "none"
	// DefaultToolchain in toolchain_hosts stands for ToolchainHosts.
	DefaultToolchain = "default"
)

var (
	osSandboxModes     = []string{OSSandboxOff, OSSandboxAuto, OSSandboxRequire}
	osSandboxProviders = []string{"auto", "namespace", "landlock", "seatbelt", "firecracker"}
	osSandboxNets      = []string{OSSandboxGate, OSSandboxNoNet}
)

// ToolchainHosts are the hosts package and source fetches need, on port 443.
var ToolchainHosts = []string{
	"registry.npmjs.org", "proxy.golang.org", "sum.golang.org", "pypi.org", "files.pythonhosted.org",
	"index.crates.io", "static.crates.io", "github.com", "api.github.com", "codeload.github.com",
	"objects.githubusercontent.com", "raw.githubusercontent.com",
}

// OSSandbox is the OS-level sandbox of agent programs (RFC 0061). The settings shape the
// policy "ahto sandbox command" is asked for; no run of ahto's own reads them yet.
type OSSandbox struct {
	// Mode is off (default), auto or require. AHTO_AGENTS_OS_SANDBOX_MODE.
	Mode string `yaml:"mode"`
	// Provider is auto (default), namespace, landlock, seatbelt or firecracker.
	// AHTO_AGENTS_OS_SANDBOX_PROVIDER.
	Provider string `yaml:"provider"`
	// Read and Write are folders a sandboxed program may also read, or read and write.
	// AHTO_AGENTS_OS_SANDBOX_READ, AHTO_AGENTS_OS_SANDBOX_WRITE.
	Read  []string `yaml:"read"`
	Write []string `yaml:"write"`
	// EgressHosts are hosts allowed besides ToolchainHosts.
	// AHTO_AGENTS_OS_SANDBOX_EGRESS_HOSTS.
	EgressHosts []string `yaml:"egress_hosts"`
	// ToolchainHosts is [default] (the list ToolchainHosts), other hosts, or [] for none.
	// AHTO_AGENTS_OS_SANDBOX_TOOLCHAIN_HOSTS.
	ToolchainHosts []string `yaml:"toolchain_hosts"`
	// Net is gate (default) or none. AHTO_AGENTS_OS_SANDBOX_NET.
	Net string `yaml:"net"`
}

// On reports whether the settings ask for the sandbox.
func (o OSSandbox) On() bool { return o.Mode == OSSandboxAuto || o.Mode == OSSandboxRequire }

func (o *OSSandbox) setDefaults() {
	o.Mode, o.Provider, o.Net = OSSandboxOff, "auto", OSSandboxGate
	o.ToolchainHosts = []string{DefaultToolchain}
}

// validate takes an empty Mode, Provider or Net as the default.
func (o OSSandbox) validate(bad func(format string, a ...any)) {
	one := func(key, v string, of []string) {
		if v != "" && !slices.Contains(of, v) {
			bad("os_sandbox.%s: %q, want one of %v", key, v, of)
		}
	}
	one("mode", o.Mode, osSandboxModes)
	one("provider", o.Provider, osSandboxProviders)
	one("net", o.Net, osSandboxNets)
	for key, paths := range map[string][]string{"read": o.Read, "write": o.Write} {
		for i, p := range paths {
			if c, err := sandbox.CleanPath(p); err != nil || c != p {
				bad("os_sandbox.%s[%d]: %q is not a clean absolute path", key, i, p)
			}
		}
	}
	for i, h := range o.EgressHosts {
		if err := egress.CheckName(h); err != nil {
			bad("os_sandbox.egress_hosts[%d]: %w", i, err)
		}
	}
	for i, h := range o.ToolchainHosts {
		if h == DefaultToolchain {
			continue
		}
		if err := egress.CheckName(h); err != nil {
			bad("os_sandbox.toolchain_hosts[%d]: %w", i, err)
		}
	}
}

// systemRead are what a program reads of the system itself, by GOOS. One this machine
// does not have is left out of the policy.
var systemRead = map[string][]string{
	"linux": {"/usr", "/lib", "/lib64", "/bin", "/sbin", "/etc/ssl/certs",
		"/etc/passwd", "/etc/group", "/etc/hosts", "/etc/nsswitch.conf", "/etc/gitconfig"},
	"darwin": {"/System", "/Library", "/usr", "/bin", "/etc", "/private/etc/ssl", "/opt/homebrew",
		"/private/var/select", "/private/var/db/timezone"},
}

// DefaultPolicy is what a program working in task.Dir may do, with what set adds, its
// links resolved. run is the run's own folder, which holds tmp and home; it is empty for
// a terminal tab, which has no run. A setting's folder that does not exist is an error.
// The caller adds what it has to and then calls Validate.
func DefaultPolicy(set OSSandbox, task Task, run, goos string) (sandbox.Policy, error) {
	p := sandbox.Policy{Version: sandbox.PolicyVersion, Gateway: run != ""}
	system, ok := systemRead[goos]
	if !ok {
		return p, fmt.Errorf("no sandbox policy for %s", goos)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		system = append(slices.Clone(system), filepath.Join(home, ".gitconfig"))
	}
	if goos == "darwin" {
		// /usr/bin/git and the compilers are fronts for what the developer tools hold.
		if dev, err := os.Readlink("/var/db/xcode_select_link"); err == nil && filepath.IsAbs(dev) {
			// Xcode's own tools also load frameworks beside its developer folder.
			if filepath.Base(filepath.Dir(dev)) == "Contents" {
				dev = filepath.Dir(dev)
			}
			system = append(slices.Clone(system), dev)
		}
	}
	for _, path := range system {
		if _, err := os.Stat(path); err == nil {
			p.Read = append(p.Read, path)
		}
	}
	p.Read = append(p.Read, set.Read...)
	p.Write = append([]string{task.Dir}, set.Write...)
	if run != "" {
		p.Write = append(p.Write, filepath.Join(run, "tmp"), filepath.Join(run, "home"))
	}
	if set.Net != OSSandboxNoNet {
		for _, h := range set.ToolchainHosts {
			if h == DefaultToolchain {
				p.Egress = append(p.Egress, ToolchainHosts...)
			} else {
				p.Egress = append(p.Egress, h)
			}
		}
		p.Egress = append(p.Egress, set.EgressHosts...)
		slices.Sort(p.Egress)
		p.Egress = slices.Compact(p.Egress)
	}
	p, err := p.Resolve()
	if err != nil {
		return p, err
	}
	// Every folder the program may write is looked at, not only its own.
	var sealed []string
	for i, dir := range append([]string{task.Dir}, set.Write...) {
		write, read, names, err := gitPaths(dir, task.Isolated && i == 0)
		if err != nil {
			return p, err
		}
		p.Write = append(p.Write, write...)
		p.Read = append(p.Read, read...)
		sealed = append(sealed, names...)
	}
	p.Sealed = sealed
	if p, err = p.Resolve(); err != nil {
		return p, err
	}
	// A link outside the writable folders, such as /tmp on macOS, needs no holding.
	p.Sealed = slices.DeleteFunc(p.Sealed, func(s string) bool {
		return !slices.ContainsFunc(p.Write, func(w string) bool { return datadir.Within(s, w) })
	})
	return p, nil
}

// gitPaths are what the repository at dir adds to a policy: write is the common git
// folder of a linked worktree, which a commit writes to, and read are the files and
// folders inside a writable one that stay read only, because git runs what they say
// outside any sandbox (RFC 0061 section 11 item 3). sealed are those that do not exist
// yet, which nothing may make. The repository's files are read; git is never run. A dir
// that is no repository adds nothing. The agent can write dir, so a .git that points
// elsewhere is followed only when the other side points back.
func gitPaths(dir string, isolated bool) (write, read, sealed []string, err error) {
	dot := filepath.Join(dir, ".git")
	fi, err := os.Lstat(dot)
	if err == nil && fi.Mode()&fs.ModeSymlink != 0 {
		return nil, nil, nil, fmt.Errorf("%s is a symbolic link", dot)
	}
	git, common, err := gitdir.Dirs(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil, nil, nil
	case err != nil:
		return nil, nil, nil, err
	case fi == nil && !isGitDir(git, common): // a folder that only has a file HEAD
		return nil, nil, nil, nil
	case !isGitDir(git, common):
		return nil, nil, nil, fmt.Errorf("%s: %s is not a git folder", dot, git)
	}
	if fi != nil && !fi.IsDir() { // a .git file: only a linked worktree of common
		if !sameFile(filepath.Dir(git), filepath.Join(common, "worktrees")) || !pointsBack(git, dot) {
			return nil, nil, nil, fmt.Errorf("%s: %s is not the git folder of a linked worktree here", dot, git)
		}
		write = []string{common}
		read = []string{dot}
	} else if !sameFile(git, common) {
		return nil, nil, nil, fmt.Errorf("%s: commondir points at %s", git, common)
	}
	// keep holds names in a git folder: what is there is read only, the rest is sealed.
	var broken []error
	keep := func(dir string, names ...string) {
		for _, n := range names {
			p := filepath.Join(dir, n)
			// A link is held by its own name, so that it is not swapped, and by what it
			// leads to, which Resolve answers for one that is there.
			links, end, err := followLinks(p)
			sealed = append(sealed, links...)
			switch {
			case err != nil:
				broken = append(broken, err)
			case exists(p):
				read = append(read, p)
			default:
				sealed = append(sealed, end)
			}
		}
	}
	// gitNames are what git runs or follows from any git folder of a repository.
	gitNames := []string{"hooks", "info", "config.worktree", "commondir"}
	shared := gitNames
	// An isolated linked worktree may write the repository's config, as git push -u
	// does. A provider must then rebuild it from the allow-list at the run's end.
	if !isolated || write == nil {
		shared = append(slices.Clone(gitNames), "config")
	}
	keep(common, shared...)
	each := append(slices.Clone(gitNames), "config")
	if !sameFile(git, common) {
		keep(git, each...)
	}
	// Read the folder: a repository's own path may look like a pattern.
	others, err := os.ReadDir(filepath.Join(common, "worktrees"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil, err
	}
	for _, o := range others {
		if !o.IsDir() {
			continue
		}
		w := filepath.Join(common, "worktrees", o.Name())
		keep(w, each...)
		keep(w, "gitdir")
	}
	for _, g := range []string{common, git} {
		err := filepath.WalkDir(filepath.Join(g, "modules"), func(path string, d fs.DirEntry, err error) error {
			switch {
			case errors.Is(err, fs.ErrNotExist):
				return nil
			case err != nil:
				return err
			// No folder is skipped by its name: a submodule may be called objects, and a file
			// beside it that says otherwise may be the program's own.
			case d.IsDir():
				if _, err := os.Stat(filepath.Join(path, "HEAD")); err == nil {
					keep(path, each...)
				}
			}
			return nil
		})
		if err != nil {
			return nil, nil, nil, err
		}
	}
	return write, read, sealed, errors.Join(broken...)
}

// followLinks are the links met on the way from path, in order, and where the way ends,
// which need not exist.
func followLinks(path string) (links []string, end string, err error) {
	for range 40 {
		to, at := "", ""
		parts := strings.Split(path, string(filepath.Separator))
		cur := string(filepath.Separator)
		for i, part := range parts[1:] {
			cur = filepath.Join(cur, part)
			fi, err := os.Lstat(cur)
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
				return links, path, nil
			}
			if err != nil {
				return links, path, err
			}
			if fi.Mode()&fs.ModeSymlink == 0 {
				continue
			}
			dest, err := os.Readlink(cur)
			if err != nil {
				return links, path, err
			}
			// The system follows x before it goes up in x/../y; a joined path would not.
			if up := strings.TrimLeft(filepath.ToSlash(dest), "./"); strings.Contains("/"+up+"/", "/../") {
				return links, path, fmt.Errorf("%s: the link goes to %s; write it without a .. in the middle", cur, dest)
			}
			at, to = cur, filepath.Join(append([]string{gitdir.From(filepath.Dir(cur), dest)}, parts[i+2:]...)...)
			break
		}
		if at == "" {
			return links, path, nil
		}
		links, path = append(links, at), to
	}
	return links, path, fmt.Errorf("%s: too many links", path)
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func isGitDir(git, common string) bool {
	head, err := os.Stat(filepath.Join(git, "HEAD"))
	if err != nil || head.IsDir() {
		return false
	}
	objects, err := os.Stat(filepath.Join(common, "objects"))
	return err == nil && objects.IsDir()
}

// pointsBack reports whether the gitdir file of the linked worktree's git folder names dot.
func pointsBack(git, dot string) bool {
	b, err := os.ReadFile(filepath.Join(git, "gitdir")) //nolint:gosec // G304: a git folder's own file, read only
	return err == nil && sameFile(gitdir.From(git, strings.TrimSpace(string(b))), dot)
}

func sameFile(a, b string) bool {
	x, errA := os.Stat(a) //nolint:gosec // G703: the two files are only compared, never opened
	y, errB := os.Stat(b) //nolint:gosec // G703: the same
	return errA == nil && errB == nil && os.SameFile(x, y)
}
