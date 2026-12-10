package history

// A fix task runs the agent's claude on this host, as this user, in the clone. Its Bash tool
// is sandboxed by the CLI, but the CLI itself, and any command the sandbox lets through,
// run as the bench's user. So the user must own nothing worth stealing: the run is refused
// unless the user is an account made for the bench: its home is -bench-home and holds only an
// allowlist of entries (homeAllowed, the bench's own files, the Claude sign-in), it has no
// supplementary group and no XDG variable outside the home (RFC 0031, issue 1355, PR 1373).
// Denylists of credential places (credentialPaths) stay as defence in depth only: three review
// rounds showed an unconfined agent on a shared account cannot be made safe by a denylist. The claude
// child can read the bench home, its CLAUDE_CONFIG_DIR (the subscription sign-in) included, and
// what it reads goes to the model API: an accepted risk the owner sees in the run ask. The other
// choice, confining the claude child with the grader's view, was not built: on a Linux test host a
// bwrap started inside a bwrap view fails ("No permissions to create new namespace",
// 2026-12-09), and the CLI's own sandbox on Linux is bubblewrap too.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/inorbithr/ahto/src/internal/confine"
)

// credentialPaths are what a bench user's home must not hold, relative to the home: the
// places a user keeps a way to act as them elsewhere, or what they typed (shell history).
// None of them may be CLAUDE_CONFIG_DIR, or hold it, either: the bench's own sign-in lives in
// a folder of another name. The list is a denylist and so can only be incomplete.
var credentialPaths = []string{
	".ssh", ".aws", ".gnupg", ".netrc", ".git-credentials", ".config/gh", ".config/gcloud",
	".config/git/credentials", ".docker", ".kube", ".npmrc", ".azure", ".claude", ".claude.json",
	".codex", ".config/claude", ".local/share/keyrings",
	"Library/Keychains", "Library/Cookies", ".pgpass", ".pypirc", ".cargo/credentials",
	".cargo/credentials.toml", ".env", ".envrc", ".bash_history", ".zsh_history", ".zsh_sessions",
	".sh_history", ".python_history", ".psql_history", ".mysql_history", ".node_repl_history",
	".lesshst", ".gem/credentials", ".config/op", ".password-store", ".vault-token", ".boto",
	".s3cfg", ".oci", ".config/rclone", ".terraform.d/credentials.tfrc.json", ".m2/settings.xml",
	".config/doppler", ".mozilla", ".config/google-chrome", ".config/chromium",
	// ahto's own secrets: the node key and the admin key, the write-token file, its config, and
	// the InOrbit login folder.
	".local/share/ahto", ".config/ahto", ".inorbit",
}

// homeAllowed is the ALLOWLIST of what a bench account's home may hold, as paths relative to the
// home (an entry covers everything under it). Besides these, the home may hold only the bench's
// own files (-work, -out, -scratch-lake, -lake, -peer-lake, when they are under it) and the
// Claude sign-in (CLAUDE_CONFIG_DIR, which must be under it). Anything else is refused by name:
// the denylist above can only be incomplete, this list is the rule.
//   - .bashrc, .bash_logout, .profile: what useradd -m copies from /etc/skel;
//   - .local/bin: the ahto binary the bench and its scratch gateways run;
//   - .local/share/mise, .config/mise, .cache/mise: a per-user mise and the toolchains it holds;
//   - .cache/go-build, .cache/uv: build caches of the toolchains.
var homeAllowed = []string{
	".bashrc", ".bash_logout", ".profile", ".local/bin", ".local/share/mise", ".config/mise",
	".cache/mise", ".cache/go-build", ".cache/uv",
}

// checkBenchHome says why the run is refused, or nil. It holds when all of this is true:
//  1. benchHome is an absolute folder that exists and is not the root;
//  2. $HOME and the home of this process's user in the account database are both exactly
//     benchHome (symlinks resolved), so benchHome is not a folder above the real home;
//  3. CLAUDE_CONFIG_DIR is set, strictly under benchHome, and is not, and is not under,
//     any of credentialPaths;
//  4. none of credentialPaths exists in either home;
//  5. the home holds only entries of homeAllowed, CLAUDE_CONFIG_DIR and the own paths (an
//     allowlist: an unexpected entry is refused by name).
//
// It is a check of this account's home, NOT proof of a dedicated account: it cannot see a
// file elsewhere the user can read (/proc, /run/user, world-readable files of others), a
// credential in the login keychain or a running agent, or that the account is not the
// owner's own with a clean-looking home. The owner still has to give the bench an account
// made for it (RFC 0031).
func checkBenchHome(benchHome, envHome, passwdHome, claudeConfig string, own ...string) error {
	if benchHome == "" {
		return errors.New("fix tasks run claude as this user: pass -bench-home, the folder that is this user's whole home, on a user that has nothing else (an account made for the bench)")
	}
	real := func(what, p string) (string, error) {
		if p == "" || !filepath.IsAbs(p) {
			return "", fmt.Errorf("%s is %q, not an absolute folder", what, p)
		}
		r, err := filepath.EvalSymlinks(p)
		if err != nil {
			return "", fmt.Errorf("%s: %w", what, err)
		}
		return r, nil
	}
	bh, err := real("-bench-home", benchHome)
	if err != nil {
		return err
	}
	if bh == string(filepath.Separator) {
		return errors.New("-bench-home is the root folder: it must be this user's home, not a folder above it")
	}
	homes := map[string]string{}
	for what, p := range map[string]string{"$HOME": envHome, "the account database's home": passwdHome} {
		r, err := real(what, p)
		if err != nil {
			return err
		}
		if r != bh {
			return fmt.Errorf("%s is %s, which is not -bench-home %s: -bench-home must be exactly this user's home (not a folder above it); run the bench as the user whose home it is", what, r, bh)
		}
		homes[what] = r
	}
	cfg, err := real("CLAUDE_CONFIG_DIR", claudeConfig)
	if err != nil {
		return fmt.Errorf("%w (set it to a folder under -bench-home: the bench's own sign-in)", err)
	}
	if cfg == bh || !confine.Covers(bh, cfg) {
		return fmt.Errorf("CLAUDE_CONFIG_DIR is %s, which is not a folder under -bench-home %s", cfg, bh)
	}
	for _, c := range credentialPaths {
		p := filepath.Join(bh, filepath.FromSlash(c))
		if r, err := filepath.EvalSymlinks(p); err == nil {
			p = r
		}
		if confine.Covers(p, cfg) {
			return fmt.Errorf("CLAUDE_CONFIG_DIR is %s, which is or is under %s, a place a credential lives: give the bench's sign-in a folder of another name", cfg, filepath.Join(bh, filepath.FromSlash(c)))
		}
	}
	for _, h := range homes {
		for _, c := range credentialPaths {
			p := filepath.Join(h, filepath.FromSlash(c))
			if _, err := os.Lstat(p); err != nil {
				continue
			}
			return fmt.Errorf("%s exists: the user's home is not the bench's own; run the bench as a user without it", p)
		}
	}
	allow := slices.Clone(homeAllowed)
	for _, p := range append([]string{cfg}, own...) {
		if p == "" {
			continue
		}
		if rel, ok := relUnder(bh, resolveLoose(p)); ok {
			allow = append(allow, rel)
		}
	}
	for _, h := range homes {
		if err := checkHomeAllowed(h, allow); err != nil {
			return err
		}
	}
	return nil
}

// resolveLoose is p made absolute with the symbolic links of its existing part resolved; a part
// that does not exist yet (a results file) is kept as written.
func resolveLoose(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	rest := ""
	for cur := abs; ; cur = filepath.Dir(cur) {
		if r, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(r, rest)
		}
		if filepath.Dir(cur) == cur {
			return abs
		}
		rest = filepath.Join(filepath.Base(cur), rest)
	}
}

// relUnder is p relative to dir, when p is strictly under dir.
func relUnder(dir, p string) (string, bool) {
	if !confine.Covers(dir, p) || dir == p {
		return "", false
	}
	rel, err := filepath.Rel(dir, p)
	return rel, err == nil
}

// checkHomeAllowed lists home and refuses the first entry that is neither on the allowlist nor a
// folder on the way to one. An entry on the allowlist must not be a link (a link to ~/.ssh
// named .cache/mise would pass otherwise); what is under one is not looked at, except under
// homeExecDirs (what the bench runs or reads as config), which checkTree walks.
func checkHomeAllowed(home string, allow []string) error {
	var walk func(rel string) error
	walk = func(rel string) error {
		es, err := os.ReadDir(filepath.Join(home, rel))
		if err != nil {
			return err
		}
		for _, e := range es {
			r := filepath.Join(rel, e.Name())
			p := filepath.Join(home, r)
			fi, err := os.Lstat(p)
			if err != nil {
				return err
			}
			switch {
			case slices.Contains(allow, r):
				if fi.Mode()&os.ModeSymlink != 0 {
					return fmt.Errorf("%s is a symbolic link: an allowed entry of the bench home must be real", p)
				}
				if slices.Contains(homeExecDirs, r) { // what the bench later runs or reads as config
					if err := checkTree(home, p); err != nil {
						return err
					}
				}
			case slices.ContainsFunc(allow, func(a string) bool { return strings.HasPrefix(a, r+string(filepath.Separator)) }):
				if !fi.IsDir() {
					return fmt.Errorf("%s is not a folder: the bench home holds only its own files and the Claude sign-in", p)
				}
				if err := walk(r); err != nil {
					return err
				}
			default:
				return fmt.Errorf("%s is not an expected entry of the bench home (allowed: %s, the bench's own files and CLAUDE_CONFIG_DIR): run the bench as an account made for it", p, strings.Join(homeAllowed, ", "))
			}
		}
		return nil
	}
	return walk("")
}

// checkBenchGroups refuses an account with a group besides its primary one: a supplementary
// group (docker, sudo, adm, a shared project group) hands the agent files or sockets of others.
// ids are the account database's group ids of the user, supp what getgroups says of this process.
func checkBenchGroups(primary string, ids []string, supp []int) error {
	for _, id := range ids {
		if id != primary {
			return fmt.Errorf("the account is in group %s besides its primary group %s: the bench account must have no supplementary groups", id, primary)
		}
	}
	for _, g := range supp {
		if strconv.Itoa(g) != primary {
			return fmt.Errorf("this process is in group %d besides the primary group %s: the bench account must have no supplementary groups", g, primary)
		}
	}
	return nil
}

// xdgPassed are the XDG variables the claude child can get (childenv.Base, less claudeDropEnv).
var xdgPassed = []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME"}

// checkXDG refuses an XDG variable that the claude child would get and that is not unset or
// under benchHome, and ahto's own folders under the ones that are set.
func checkXDG(env []string, benchHome string) error {
	bh, err := filepath.EvalSymlinks(benchHome)
	if err != nil {
		return err
	}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		if !slices.Contains(xdgPassed, k) || v == "" {
			continue
		}
		if !filepath.IsAbs(v) || !confine.Covers(bh, resolveLoose(v)) {
			return fmt.Errorf("%s is %q, which is not under -bench-home %s: the claude child gets it; unset it or point it into the bench home", k, v, bh)
		}
		if k == "XDG_DATA_HOME" || k == "XDG_CONFIG_HOME" {
			if p := filepath.Join(v, "ahto"); pathExists(p) {
				return fmt.Errorf("%s exists: ahto's own folder (node key, admin key, write token) is not for the bench account", p)
			}
		}
	}
	return nil
}

func pathExists(p string) bool { _, err := os.Lstat(p); return err == nil }

// checkAccount is the whole refusal of a run as this account: its privilege (checkPrivilege: not
// root, no capability, no passwordless sudo), its home (checkBenchHome), its groups
// (checkBenchGroups) and its XDG variables (checkXDG). The flow tests swap it
// (unconfinedForTest); the tests about the checks never do.
var checkAccount = func(benchHome string, own []string) error {
	if err := checkPrivilegeNow(context.Background()); err != nil {
		return err
	}
	var pw, primary string
	var ids []string
	if u, err := user.Current(); err == nil {
		pw, primary = u.HomeDir, u.Gid
		if ids, err = u.GroupIds(); err != nil {
			return fmt.Errorf("the account's groups: %w", err)
		}
	} else {
		return fmt.Errorf("the account: %w", err)
	}
	if err := checkBenchHome(benchHome, os.Getenv("HOME"), pw, os.Getenv("CLAUDE_CONFIG_DIR"), own...); err != nil {
		return err
	}
	supp, err := os.Getgroups()
	if err != nil {
		return fmt.Errorf("getgroups: %w", err)
	}
	if err := checkBenchGroups(primary, ids, supp); err != nil {
		return err
	}
	return checkXDG(os.Environ(), benchHome)
}

// setupBenchHome refuses a run with fix tasks unless the account is a dedicated one
// (checkAccount). It runs for every fix run, whatever the agent (a stubbed one included) and
// wherever the with-ahto arm goes (a peer included): the grader runs the agent's code as this
// user too.
func (b *bench) setupBenchHome(ts []Task) error {
	if !hasFix(ts) {
		return nil
	}
	if err := b.checkRunAccount(); err != nil {
		return fmt.Errorf("fix tasks: %w", err)
	}
	if bh, err := filepath.EvalSymlinks(b.f.BenchHome); err == nil && b.f.BenchHome != "" {
		snap, err := snapshotHome(bh)
		if err != nil {
			return fmt.Errorf("fix tasks: the bench home: %w", err)
		}
		b.homeSnap, b.homeSnapRoot = snap, bh
	}
	return nil
}
