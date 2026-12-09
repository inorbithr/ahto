package depwatch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/inorbithr/ahto/src/deps"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/internal/childenv"
	"github.com/inorbithr/ahto/src/internal/words"
)

// NoRedirect is the git setting every depwatch fetch carries: git follows no redirect
// itself, git.SameHostURL asked first and allowed the same-host ones.
const NoRedirect = "http.followRedirects=false"

// Run runs a command and returns its standard output; a test replaces it.
type Run func(ctx context.Context, env []string, name string, args ...string) ([]byte, error)

// run runs a command with env added to childenv.Tools of the process's, in a fresh temporary directory.
func run(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
	dir, err := os.MkdirTemp("", "ahto-deps-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	return runIn(ctx, dir, append(childenv.Tools(os.Environ()), env...), name, args...)
}

// Exec runs a command in dir with exactly the environment env and returns its standard
// output; a test replaces it.
type Exec func(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error)

// runIn is the Exec ahto uses: the error carries the start of the command's stderr.
func runIn(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // G204: git, mise or a tool the repository pins, with arguments ahto builds
	cmd.Dir = dir
	cmd.Env = env
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := words.Clip(strings.TrimSpace(stderr.String()), 300)
		return nil, fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, msg)
	}
	return out, nil
}

// Actions reads the tags of a GitHub Action's repository with git ls-remote. Tags carry
// no date, so a tag's first sight stands in for its release.
type Actions struct {
	// Base is where the repositories live; https://github.com when empty.
	Base string
	Run  Run
}

func (a *Actions) Ecosystem() string { return deps.Actions }

func (a *Actions) Source() string { return "git ls-remote" }

// Releases lists the version tags (v4, v4.2.1) of the repository owner/repo.
func (a *Actions) Releases(ctx context.Context, q Query) ([]Release, error) {
	parts := strings.Split(q.Name, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" || optionLike(q.Name) {
		return nil, fmt.Errorf("%q is not owner/repo", q.Name)
	}
	base := strings.TrimSuffix(a.Base, "/")
	if base == "" {
		base = "https://github.com"
	}
	r := a.Run
	if r == nil {
		r = run
	}
	url, err := git.SameHostURL(ctx, base+"/"+q.Name)
	if err != nil {
		return nil, err
	}
	out, err := r(ctx, []string{"GIT_TERMINAL_PROMPT=0"}, "git", "-c", NoRedirect, "ls-remote", "--tags", "--refs", url)
	if err != nil {
		return nil, err
	}
	var rels []Release
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		if tag, ok := strings.CutPrefix(f[1], "refs/tags/"); ok && deps.IsVersion(tag) {
			rels = append(rels, Release{Version: tag})
		}
	}
	return rels, nil
}

// Mise reads the versions of mise tools with mise ls-remote. mise outdated, the first
// plan, lists only the tools installed where it runs (tested on mise 2026.9.12,
// 2026-11-30), so the watch asks for each tool's remote versions instead.
type Mise struct {
	Run Run
	// Bin is the mise binary; looked up on PATH when empty, and a sync skips the
	// ecosystem when it is not there.
	Bin string
}

// ErrNoMise is the error of a sync on a machine without mise.
var ErrNoMise = errors.New("mise is not installed")

func (m *Mise) Ecosystem() string { return deps.Mise }

func (m *Mise) Source() string { return "mise ls-remote" }

func (m *Mise) bin() (string, error) {
	if m.Bin != "" {
		return m.Bin, nil
	}
	p, err := exec.LookPath("mise")
	if err != nil {
		return "", ErrNoMise
	}
	return p, nil
}

// Releases lists a tool's versions with the dates mise gives (not every backend does).
// mise runs apart from any project or user config, so no mise.toml is read or trusted.
func (m *Mise) Releases(ctx context.Context, q Query) ([]Release, error) {
	if optionLike(q.Name) {
		return nil, fmt.Errorf("%q is not a tool", q.Name)
	}
	bin, err := m.bin()
	if err != nil {
		return nil, err
	}
	r := m.Run
	if r == nil {
		r = run
	}
	scratch := filepath.Join(os.TempDir(), "ahto-deps-mise")
	env := []string{
		"MISE_GLOBAL_CONFIG_FILE=" + filepath.Join(scratch, "config.toml"),
		"MISE_CONFIG_DIR=" + scratch,
		"MISE_CEILING_PATHS=" + os.TempDir(),
	}
	out, err := r(ctx, env, bin, "ls-remote", "--json", "--", q.Name)
	if err != nil {
		return nil, err
	}
	var vs []struct {
		Version   string `json:"version"`
		CreatedAt string `json:"created_at"`
	}
	if err := json.Unmarshal(out, &vs); err != nil {
		return nil, fmt.Errorf("mise ls-remote %s: %w", q.Name, err)
	}
	rels := make([]Release, 0, len(vs))
	for _, v := range vs {
		if !deps.IsVersion(v.Version) {
			continue
		}
		rel := Release{Version: v.Version}
		if t, err := time.Parse(time.RFC3339Nano, v.CreatedAt); err == nil {
			rel.Published = t.UTC()
		}
		rels = append(rels, rel)
	}
	return rels, nil
}

// optionLike reports a name or version a tool could read as an option, or that carries
// a space or a control character: it is not passed on a command line.
func optionLike(s string) bool {
	return strings.HasPrefix(s, "-") || strings.IndexFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0
}
