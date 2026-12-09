package history

// A fix task runs the agent's claude on this host, as this user, in the clone. Its Bash tool
// is sandboxed by the CLI, but the CLI itself, and any command the sandbox lets through,
// run as the bench's user. So the user must own nothing worth stealing: the run is refused
// unless the user's home is the bench's own (RFC 0031, issue 1355, PR 1373). The other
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
// places a user keeps a way to act as them elsewhere. The CLI's own config folder is
// allowed (and required) under CLAUDE_CONFIG_DIR instead.
var credentialPaths = []string{
	".ssh", ".aws", ".gnupg", ".netrc", ".git-credentials", ".config/gh", ".config/gcloud",
	".config/git/credentials", ".docker", ".kube", ".npmrc", ".azure", ".claude", ".claude.json",
	".codex", ".config/claude", ".local/share/keyrings",
}

// checkBenchHome says why the run is refused, or nil. It holds when all of this is true:
//  1. benchHome is an absolute folder that exists;
//  2. $HOME and the home of this process's user in the account database are both under it
//     (symlinks resolved);
//  3. CLAUDE_CONFIG_DIR is set, under benchHome, and is not a folder the credentialPaths
//     names;
//  4. none of credentialPaths exists in either home (the config folder aside).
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
	homes := map[string]string{}
	for what, p := range map[string]string{"$HOME": envHome, "the account database's home": passwdHome} {
		r, err := real(what, p)
		if err != nil {
			return err
		}
		if !confine.Covers(bh, r) {
			return fmt.Errorf("%s is %s, which is not under -bench-home %s: run the bench as the user whose home it is", what, r, bh)
		}
		homes[what] = r
	}
	cfg, err := real("CLAUDE_CONFIG_DIR", claudeConfig)
	if err != nil {
		return fmt.Errorf("%w (set it to a folder under -bench-home: the bench's own sign-in)", err)
	}
	if !confine.Covers(bh, cfg) {
		return fmt.Errorf("CLAUDE_CONFIG_DIR is %s, which is not under -bench-home %s", cfg, bh)
	}
	for _, h := range homes {
		for _, c := range credentialPaths {
			p := filepath.Join(h, filepath.FromSlash(c))
			if _, err := os.Lstat(p); err != nil {
				continue
			}
			if r, err := filepath.EvalSymlinks(p); err == nil && r == cfg {
				continue // the bench's own config folder
			}
			return fmt.Errorf("%s exists: the user's home is not the bench's own; run the bench as a user without it", p)
		}
	}
	return nil
}

// needsHostAgent says whether the run starts claude on this host for a fix task: not with
// stubbed agents (tests), and not when the only arm runs on a peer.
func (b *bench) needsHostAgent(ts []Task) bool {
	if !hasFix(ts) || b.f.NewAgent != nil {
		return false
	}
	peerOnly := len(b.f.Arms) == 1 && b.f.Arms[0] == FilesGitAhto && b.f.FixPeer.Peer != ""
	return !peerOnly
}

// setupBenchHome refuses a run that starts claude for a fix task as a user whose home is not
// the bench's own (checkBenchHome).
func (b *bench) setupBenchHome(ts []Task) error {
	if !b.needsHostAgent(ts) {
		return nil
	}
	var pw string
	if u, err := user.Current(); err == nil {
		pw = u.HomeDir
	}
	if err := checkBenchHome(b.f.BenchHome, os.Getenv("HOME"), pw, os.Getenv("CLAUDE_CONFIG_DIR")); err != nil {
		return fmt.Errorf("fix tasks: %w", err)
	}
	return nil
}
