package history

// The fourth security read of PR 1373 (RFC 0031): the checks of the account that are not about
// what its home holds. The bench runs the agent's claude as this user, so what this user may do
// is what the agent may do: the account must have no privilege, must not own what the bench later
// runs outside a view, must hold no executable or config the agent could plant, and must have no
// process left from the agent when the grader starts.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/internal/childenv"
	"github.com/inorbithr/ahto/src/internal/confine"
)

// capEffNonZero says whether a /proc/<pid>/status text has a CapEff line with any bit set. A
// text with no CapEff line is an error: the check cannot tell.
func capEffNonZero(status string) (bool, error) {
	for l := range strings.SplitSeq(status, "\n") {
		v, ok := strings.CutPrefix(l, "CapEff:")
		if !ok {
			continue
		}
		n, err := strconv.ParseUint(strings.TrimSpace(v), 16, 64)
		if err != nil {
			return false, fmt.Errorf("CapEff %q: %w", strings.TrimSpace(v), err)
		}
		return n != 0, nil
	}
	return false, errors.New("no CapEff line")
}

// sudoSucceeds runs `sudo -n true`: true when this user may become root without a password. A
// host with no sudo is false. The environment is the bench's PATH and nothing else.
var sudoSucceeds = func(ctx context.Context) bool {
	path, err := exec.LookPath("sudo")
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "-n", "true") //nolint:gosec // a fixed command: does the account have passwordless sudo
	cmd.Env = childenv.Build(os.Environ(), []string{"PATH", "LANG", "LC_*"})
	cmd.Stdin = nil
	return cmd.Run() == nil
}

// checkPrivilege refuses an account that is root, holds a capability or may use sudo without a
// password. status is /proc/self/status.
func checkPrivilege(ctx context.Context, uid, euid int, status string, sudo func(context.Context) bool) error {
	if uid == 0 || euid == 0 {
		return errors.New("the bench runs as root (uid 0): the agent would be root; run it as an account made for it")
	}
	caps, err := capEffNonZero(status)
	if err != nil {
		return fmt.Errorf("the account's capabilities cannot be read (/proc/self/status): %w", err)
	}
	if caps {
		return errors.New("this process holds capabilities (CapEff is not zero): the agent would hold them; run it as an account with none")
	}
	if sudo(ctx) {
		return errors.New("`sudo -n true` succeeds for this account: it may become root without a password; remove its sudoers entries")
	}
	return nil
}

// checkPrivilegeNow is checkPrivilege for this process.
func checkPrivilegeNow(ctx context.Context) error {
	st, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return fmt.Errorf("the account's capabilities cannot be read: %w", err)
	}
	return checkPrivilege(ctx, os.Getuid(), os.Geteuid(), string(st), sudoSucceeds)
}

// execPaths are the files and folders the bench starts outside every view, as the paths to check:
// every PATH entry, this binary, the scratch gateway's, and the programs found on PATH that the
// bench runs (git, bwrap, bash, mise) and the claude CLI.
func (b *bench) execPaths() []string {
	var ps []string
	ps = append(ps, filepath.SplitList(os.Getenv("PATH"))...)
	if exe, err := os.Executable(); err == nil {
		ps = append(ps, exe)
	}
	if b.f.ScratchBin != "" {
		ps = append(ps, b.f.ScratchBin)
	}
	claude := b.f.Claude.Binary
	if claude == "" {
		claude = "claude"
	}
	for _, n := range []string{"git", "bwrap", "bash", "mise", claude} {
		if p, err := exec.LookPath(n); err == nil {
			ps = append(ps, p)
		}
	}
	return ps
}

// checkExecPaths refuses a path the running user owns or may write, or any folder above it that
// it owns or may write (it could replace the file): the agent, running as this user, could plant
// a program the bench later runs unconfined. A PATH entry that is not absolute is refused (an
// empty one is the working folder). A path that does not exist is not checked. Swapped by the
// flow tests; the tests about it never do.
var checkExecPaths = func(paths []string) error {
	for _, p := range paths {
		if !filepath.IsAbs(p) {
			return fmt.Errorf("%q is a relative PATH entry or program: the bench runs only what an absolute path names", p)
		}
		r, err := filepath.EvalSymlinks(p)
		if err != nil {
			continue
		}
		if why := ownedOrWritableUp(r); why != "" {
			return fmt.Errorf("%s: %s: install what the bench runs (the bench and scratch binaries, claude, PATH folders) root-owned", p, why)
		}
	}
	return nil
}

// ownedOrWritableUp is why p, or a folder above it, is owned or writable by this user ("" when
// neither is).
func ownedOrWritableUp(p string) string {
	for cur := p; ; cur = filepath.Dir(cur) {
		if why := ownedOrWritable(cur); why != "" {
			if cur == p {
				return why
			}
			return fmt.Sprintf("its folder %s is %s", cur, why)
		}
		if filepath.Dir(cur) == cur {
			return ""
		}
	}
}

// homeExecDirs are the allowed home entries whose files the bench later runs or reads as
// configuration. They are walked in full, and the first two are snapshotted.
var homeExecDirs = []string{".local/bin", ".local/share/mise", ".config/mise"}

// homeSnapDirs are the entries of the home compared before every task: small, and nothing in
// them changes during a run. The toolchains (.local/share/mise) are too big to hash per task; the
// walk checks their shape, and the grader's view verifies the folders it binds.
var homeSnapDirs = []string{".local/bin", ".config/mise", ".bashrc", ".bash_logout", ".profile"}

// miseConfigDenied are the parts of a mise config that run a program or load code: a hook, a
// sourced script, an exec() template, a plugin, a PATH addition. A denylist, as best effort on top
// of the snapshot: a config that changes between tasks is refused anyway.
var miseConfigDenied = []string{"exec(", "[hooks", "hooks.", "_.source", "_.file", "_.path", "[plugins", "plugins."}

// checkTree walks an allowed home entry and refuses what the bench could later run or read as
// configuration and the agent could have planted: a socket, FIFO or device, a set-uid or set-gid
// file, a symbolic link that does not resolve inside the home, and, under .config/mise, a config
// that runs a program.
func checkTree(home, root string) error {
	rel, _ := filepath.Rel(home, root)
	isMiseConfig := rel == filepath.Join(".config", "mise")
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		m := fi.Mode()
		switch {
		case m&os.ModeSymlink != 0:
			r, err := filepath.EvalSymlinks(p)
			if err != nil || !confine.Covers(home, r) {
				return fmt.Errorf("%s is a symbolic link that does not lead to a file in the bench home: refused", p)
			}
		case m.IsDir():
		case m.IsRegular():
			if m&(os.ModeSetuid|os.ModeSetgid) != 0 {
				return fmt.Errorf("%s is set-uid or set-gid: refused", p)
			}
			if isMiseConfig {
				return checkMiseFile(p)
			}
		default:
			return fmt.Errorf("%s is a socket, pipe or device (%s): the bench home holds files and folders only", p, m.Type())
		}
		return nil
	})
}

func checkMiseFile(p string) error {
	f, err := os.Open(p) //nolint:gosec // a file of the bench home
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err != nil {
		return err
	}
	for _, d := range miseConfigDenied {
		if bytes.Contains(b, []byte(d)) {
			return fmt.Errorf("%s holds %q: a mise config of the bench account must not run a program or load code", p, d)
		}
	}
	return nil
}

// homeSnapshot is a path-to-digest map of the entries of homeSnapDirs under home: kind, mode and
// content hash of every file, link target of every link.
type homeSnapshot map[string]string

func snapshotHome(home string) (homeSnapshot, error) {
	s := homeSnapshot{}
	for _, rel := range homeSnapDirs {
		err := filepath.WalkDir(filepath.Join(home, rel), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) && p == filepath.Join(home, rel) {
					return nil
				}
				return err
			}
			fi, err := d.Info()
			if err != nil {
				return err
			}
			key := strings.TrimPrefix(p, home)
			switch m := fi.Mode(); {
			case m&os.ModeSymlink != 0:
				t, err := os.Readlink(p)
				if err != nil {
					return err
				}
				s[key] = "link " + t
			case m.IsRegular():
				h, err := fileDigest(p)
				if err != nil {
					return err
				}
				s[key] = fmt.Sprintf("file %o %s", m.Perm()|m&(os.ModeSetuid|os.ModeSetgid), h)
			default:
				s[key] = fmt.Sprintf("other %o %s", m.Perm(), m.Type())
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return s, nil
}

func fileDigest(p string) (string, error) {
	f, err := os.Open(p) //nolint:gosec // a file of the bench home
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// diff names the first path that differs between two snapshots.
func (s homeSnapshot) diff(now homeSnapshot) string {
	keys := make([]string, 0, len(s)+len(now))
	for k := range s {
		keys = append(keys, k)
	}
	for k := range now {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if s[k] != now[k] {
			return k
		}
	}
	return ""
}

// recheckHome is the account check again, run before each task: the agent runs as this user and
// could have planted a git, bwrap or mise for the next step that runs outside a view. It repeats
// the account check and compares the executables and configs with the snapshot of setup.
func (b *bench) recheckHome() error {
	if err := b.checkRunAccount(); err != nil {
		return fmt.Errorf("the bench account changed since the start: %w", err)
	}
	if b.homeSnap == nil {
		return nil
	}
	now, err := snapshotHome(b.homeSnapRoot)
	if err != nil {
		return fmt.Errorf("the bench home cannot be read again: %w", err)
	}
	if p := b.homeSnap.diff(now); p != "" {
		return fmt.Errorf("%s in the bench home changed since the start (an executable or config the bench runs): refused", filepath.Join(b.homeSnapRoot, p))
	}
	return nil
}

// checkRunAccount is the whole account refusal as the bench makes it: the account (home, groups,
// XDG, privilege) and what the bench runs outside a view.
func (b *bench) checkRunAccount() error {
	own := []string{b.f.Work, b.f.Out, b.f.ScratchLake, b.f.Lake, b.f.FixPeer.LakeDir}
	if err := checkAccount(b.f.BenchHome, own); err != nil {
		return err
	}
	return checkExecPaths(b.execPaths())
}

// procInfo is a process of /proc: what the scan of leftovers needs.
type procInfo struct {
	pid, ppid int
	uids      []int
	state     string
	name      string
}

// readProcs reads root/<pid>/status for every process.
func readProcs(root string) ([]procInfo, error) {
	es, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var ps []procInfo
	for _, e := range es {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join(root, e.Name(), "status")) //nolint:gosec // /proc
		if err != nil {
			continue // ended since the listing
		}
		p := procInfo{pid: pid}
		for l := range strings.SplitSeq(string(b), "\n") {
			k, v, _ := strings.Cut(l, ":")
			f := strings.Fields(v)
			switch {
			case k == "Name" && len(f) > 0:
				p.name = f[0]
			case k == "State" && len(f) > 0:
				p.state = f[0]
			case k == "PPid" && len(f) > 0:
				p.ppid, _ = strconv.Atoi(f[0])
			case k == "Uid":
				for _, u := range f {
					n, _ := strconv.Atoi(u)
					p.uids = append(p.uids, n)
				}
			}
		}
		ps = append(ps, p)
	}
	return ps, nil
}

// leftovers are the processes of uid that are neither self, nor a descendant of self (the scratch
// gateway is one), nor a zombie. A process the agent left behind with setsid has been given to
// init, so it is not a descendant.
func leftovers(ps []procInfo, self, uid int) []procInfo {
	mine := map[int]bool{self: true}
	for changed := true; changed; {
		changed = false
		for _, p := range ps {
			if !mine[p.pid] && mine[p.ppid] {
				mine[p.pid], changed = true, true
			}
		}
	}
	var out []procInfo
	for _, p := range ps {
		if mine[p.pid] || p.state == "Z" || !slices.Contains(p.uids, uid) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// scanLeftovers refuses when any process of uid other than the bench's own is alive.
func scanLeftovers(root string, self, uid int) error {
	ps, err := readProcs(root)
	if err != nil {
		return fmt.Errorf("the account's processes cannot be listed: %w", err)
	}
	if len(ps) == 0 {
		return fmt.Errorf("%s lists no process: the check cannot tell", root)
	}
	left := leftovers(ps, self, uid)
	if len(left) == 0 {
		return nil
	}
	var names []string
	for _, p := range left[:min(len(left), 3)] {
		names = append(names, fmt.Sprintf("%s (pid %d)", p.name, p.pid))
	}
	return fmt.Errorf("another process of this account is alive (%d: %s): it could write into the clone after the check; not graded", len(left), strings.Join(names, ", "))
}

// refuseOtherProcesses is scanLeftovers for this process on Linux. Swapped by the flow tests (a
// developer's machine runs many processes of its user); the tests about it never do.
var refuseOtherProcesses = func() error { return scanLeftovers("/proc", os.Getpid(), os.Getuid()) }
