package history

// A fix task runs the agent's claude on this host, as this user, in the clone. Its Bash tool
// is sandboxed by the CLI, but the CLI itself, and any command the sandbox lets through,
// run as the bench's user. So the user must own nothing worth stealing: the run is refused
// unless the user's home is the bench's own (RFC 0031, issue 1355, PR 1373). This is a check
// that refuses the obvious, not proof of a dedicated account (see checkBenchHome). The claude
// child can read the bench home, its CLAUDE_CONFIG_DIR (the subscription sign-in) included, and
// what it reads goes to the model API: an accepted risk the owner sees in the run ask. The other
// choice, confining the claude child with the grader's view, was not built: on nevio-server a
// bwrap started inside a bwrap view fails ("No permissions to create new namespace",
// 2026-12-09), and the CLI's own sandbox on Linux is bubblewrap too.

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"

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
}

// checkBenchHome says why the run is refused, or nil. It holds when all of this is true:
//  1. benchHome is an absolute folder that exists and is not the root;
//  2. $HOME and the home of this process's user in the account database are both exactly
//     benchHome (symlinks resolved), so benchHome is not a folder above the real home;
//  3. CLAUDE_CONFIG_DIR is set, strictly under benchHome, and is not, and is not under,
//     any of credentialPaths;
//  4. none of credentialPaths exists in either home.
//
// It is a check of this account's home, NOT proof of a dedicated account: it cannot see a
// credential in a place the list does not name, a file elsewhere the user can read, a
// credential in the login keychain or a running agent, or that the account is not the
// owner's own with a clean-looking home. The owner still has to give the bench an account
// made for it (RFC 0031).
func checkBenchHome(benchHome, envHome, passwdHome, claudeConfig string) error {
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
	return nil
}

// checkHome is the seam of the bench-home check; the flow tests swap it (unconfinedForTest),
// the tests about the check never do.
var checkHome = checkBenchHome

// setupBenchHome refuses a run with fix tasks as a user whose home is not the bench's own
// (checkBenchHome). It runs for every fix run, whatever the agent (a stubbed one included)
// and wherever the with-ahto arm goes (a peer included): the grader runs the agent's code as
// this user too.
func (b *bench) setupBenchHome(ts []Task) error {
	if !hasFix(ts) {
		return nil
	}
	var pw string
	if u, err := user.Current(); err == nil {
		pw = u.HomeDir
	}
	if err := checkHome(b.f.BenchHome, os.Getenv("HOME"), pw, os.Getenv("CLAUDE_CONFIG_DIR")); err != nil {
		return fmt.Errorf("fix tasks: %w", err)
	}
	return nil
}
