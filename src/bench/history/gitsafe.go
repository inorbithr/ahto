package history

// Every git the host runs in a folder (a clone, a mirror, a lake) goes through safeGit. A clone
// the agent worked in is the agent's: its .git/config can name a core.fsmonitor program, a
// filter or a textconv, and a plain `git status` there runs them as the bench's user, outside
// every confinement (RFC 0031, issue 1355, PR 1373). So git gets the settings that switch those
// off, no hooks, no global or system config, and an environment of a few variables; and
// checkClone refuses a clone whose own config holds more than git's init wrote
// (checkCloneConfig), which also covers filters and textconv, whose names no flag can know.

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/inorbithr/ahto/src/internal/childenv"
)

// safeGitFlags come before the subcommand. core.fsmonitor and core.hooksPath cannot be set by
// the clone's config under them (-c wins over the repository's file).
var safeGitFlags = []string{
	"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-c", "diff.external=",
	"-c", "core.pager=cat", "-c", "core.editor=true", "-c", "core.sshCommand=false",
	"-c", "core.askPass=", "-c", "core.attributesFile=/dev/null", "-c", "credential.helper=",
	"-c", "protocol.ext.allow=never", "-c", "uploadpack.packObjectsHook=",
}

// safeGitEnv is the whole environment of such a git: no variable of the bench passes, no global
// or system config is read, nothing prompts and the index is not locked or rewritten.
func safeGitEnv(parent []string) []string {
	return childenv.Build(parent, []string{"PATH", "LANG", "LC_*"},
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_TERMINAL_PROMPT=0",
		"GIT_OPTIONAL_LOCKS=0", "GIT_ATTR_NOSYSTEM=1", "GIT_EXTERNAL_DIFF=", "GIT_PAGER=cat")
}

// safeGit is git -C dir with safeGitFlags and safeGitEnv.
func safeGit(ctx context.Context, dir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", slices.Concat([]string{"-C", dir}, safeGitFlags, args)...) //nolint:gosec // git with arguments the bench builds
	cmd.Env = safeGitEnv(os.Environ())
	return cmd
}

// cloneConfigKeys are the only keys a clone made by `git init` (cloneAt, git clone) carries in
// its own config.
var cloneConfigKeys = []string{
	"core.repositoryformatversion", "core.filemode", "core.bare", "core.logallrefupdates",
	"core.ignorecase", "core.precomposeunicode", "core.symlinks", "extensions.objectformat",
	// what `git clone` of the bench's own clone adds (runFix, gradePatch): the source's path. No
	// git of the bench fetches from it; a url.*.insteadOf rewrite is still refused.
	"remote.origin.url", "remote.origin.fetch",
}

// cloneEntries are the entries of .git that git init, git clone, a fetch and a checkout write.
// Anything else (commondir, gitdir, worktrees, modules, shallow, config.worktree) points git at
// files outside the clone or changes how it reads its objects, and is refused.
var cloneEntries = []string{
	"HEAD", "config", "description", "hooks", "info", "objects", "refs", "branches", "index",
	"packed-refs", "logs", "FETCH_HEAD", "ORIG_HEAD", "COMMIT_EDITMSG",
}

// objectsRedirects are files under .git/objects that make git read objects from elsewhere.
var objectsRedirects = []string{"info/alternates", "info/http-alternates"}

// checkCloneConfig refuses a clone whose .git is not a plain folder or whose config holds a key
// git init does not write: a filter, a textconv, an include, an fsmonitor, a hook path, a URL
// rewrite. It reads the file with `git config --file`, which runs nothing from the repository.
func checkCloneConfig(ctx context.Context, dir string) error {
	gd := filepath.Join(dir, ".git")
	if fi, err := os.Lstat(gd); err != nil || !fi.IsDir() {
		return fmt.Errorf("%s: .git is not a plain folder", dir)
	}
	es, err := os.ReadDir(gd)
	if err != nil {
		return fmt.Errorf("%s: %w", dir, err)
	}
	for _, e := range es {
		if !slices.Contains(cloneEntries, e.Name()) {
			return fmt.Errorf("%s: .git holds %q, which git init does not write", dir, e.Name())
		}
	}
	for _, r := range objectsRedirects {
		if _, err := os.Lstat(filepath.Join(gd, "objects", filepath.FromSlash(r))); err == nil {
			return fmt.Errorf("%s: .git/objects/%s names objects elsewhere", dir, r)
		}
	}
	cmd := exec.CommandContext(ctx, "git", "config", "--file", filepath.Join(gd, "config"), "--list", "--name-only") //nolint:gosec // our own fixed arguments
	cmd.Env = safeGitEnv(os.Environ())
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("%s: reading the clone's config: %w", dir, err)
	}
	for k := range strings.FieldsSeq(string(out)) {
		if !allowedConfigKey(k) {
			return fmt.Errorf("%s: the clone's config holds %q, which git init does not write", dir, k)
		}
	}
	return nil
}

// allowedConfigKey is true for a key git init or git clone writes: cloneConfigKeys, and the
// branch.<name>.remote and branch.<name>.merge of a clone of a source that has a branch.
func allowedConfigKey(k string) bool {
	k = strings.ToLower(k)
	if slices.Contains(cloneConfigKeys, k) {
		return true
	}
	return strings.HasPrefix(k, "branch.") && (strings.HasSuffix(k, ".remote") || strings.HasSuffix(k, ".merge"))
}
