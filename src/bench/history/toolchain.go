package history

// The grader finds its tools by the paths resolved once at setup, not through the user's mise
// (its shims, MISE_DATA_DIR and MISE_CONFIG_DIR would put the user's install folders and
// config in the grader's view). Only the folders of the tools it needs go on its PATH and
// into its view, read-only (RFC 0031, issue 1355, PR 1373).

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/internal/confine"
)

// toolchain is what a language's grader gets of the host's tools.
type toolchain struct {
	bins []string // the folders of the tools: the grader's PATH, ahead of the system's
	ro   []string // folders bound read-only into the view
	env  []string // GOROOT or RUSTUP_HOME, resolved
	// real is each folder of bins and ro with its symbolic links resolved at setup, before any
	// agent ran; verify compares them again when a view is made.
	real map[string]string
}

// pin records the resolved real path of every folder of the toolchain.
func (tc *toolchain) pin() {
	tc.real = map[string]string{}
	for _, d := range append(slices.Clone(tc.bins), tc.ro...) {
		if r, err := filepath.EvalSymlinks(d); err == nil {
			tc.real[d] = r
		} else {
			tc.real[d] = ""
		}
	}
}

// verify refuses a toolchain folder that is not the one resolved at setup: the agent runs as the
// user who owns these folders, and could have repointed a link or replaced a folder.
func (tc toolchain) verify() error {
	for d, want := range tc.real {
		got, err := filepath.EvalSymlinks(d)
		if err != nil {
			got = ""
		}
		if got != want {
			return fmt.Errorf("the toolchain folder %s resolves to %q, not %q as at setup", d, got, want)
		}
	}
	return nil
}

// toolNames are the programs a language's prefetch and tests start from. optional ones are
// bound when found (rustup is the proxies' target).
var toolNames = map[string]struct{ need, optional []string }{
	"":     {need: []string{"go"}, optional: []string{"gofmt"}},
	Python: {need: []string{"uv"}},
	Rust:   {need: []string{"cargo", "rustc"}, optional: []string{"rustup"}},
}

// which is where name really is, resolved the way `mise which` does when mise is installed
// (in dir, so the project's pinned version is the one), else by PATH. A mise shim is no answer:
// it is the mise binary, which needs the user's mise folders.
func which(ctx context.Context, name, dir string, env []string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var p string
	if m, err := exec.LookPath("mise"); err == nil {
		cmd := exec.CommandContext(ctx, m, "which", name) //nolint:gosec // mise from the bench's PATH, a name from our table
		cmd.Dir, cmd.Env = dir, env
		if out, err := cmd.Output(); err == nil {
			p = strings.TrimSpace(string(out))
		}
	}
	if p == "" {
		var err error
		if p, err = exec.LookPath(name); err != nil {
			return "", fmt.Errorf("the grader needs %s: %w", name, err)
		}
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil && filepath.Base(real) == "mise" && name != "mise" {
		return "", fmt.Errorf("the grader needs %s, and PATH finds a mise shim, not the tool: install it, or run mise install", name)
	}
	return abs, nil
}

// resolveToolchain finds the tools of lang with the bench's environment, before any agent
// runs. dir is a clean clone (mise reads the project's pins there).
func resolveToolchain(ctx context.Context, lang, dir string, parent []string) (toolchain, error) {
	names, ok := toolNames[lang]
	if !ok {
		return toolchain{}, nil
	}
	var tc toolchain
	add := func(name string, need bool) (string, error) {
		p, err := which(ctx, name, dir, parent)
		if err != nil {
			if need {
				return "", err
			}
			return "", nil
		}
		real, err := filepath.EvalSymlinks(p)
		if err != nil {
			return "", err
		}
		if d := filepath.Dir(p); !contains(tc.bins, d) {
			tc.bins = append(tc.bins, d)
			tc.ro = append(tc.ro, d)
		}
		tc.ro = append(tc.ro, filepath.Dir(real)) // a link's target may be elsewhere (Homebrew's Cellar); never a folder above it: ~/.cargo holds credentials
		return p, nil
	}
	var first string
	for i, n := range names.need {
		p, err := add(n, true)
		if err != nil {
			return toolchain{}, err
		}
		if i == 0 {
			first = p
		}
	}
	for _, n := range names.optional {
		if _, err := add(n, false); err != nil {
			return toolchain{}, err
		}
	}
	run := func(name string, args ...string) string {
		cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // a tool resolved above, fixed arguments
		cmd.Dir, cmd.Env = dir, parent
		var out bytes.Buffer
		cmd.Stdout = &out
		if cmd.Run() != nil {
			return ""
		}
		return strings.TrimSpace(out.String())
	}
	switch lang {
	case "":
		root := run(first, "env", "GOROOT")
		if root == "" {
			return toolchain{}, fmt.Errorf("`%s env GOROOT` gave no folder", first)
		}
		tc.env = append(tc.env, "GOROOT="+root)
		tc.ro = append(tc.ro, root)
	case Rust:
		home := envValue(parent, "RUSTUP_HOME")
		if home == "" {
			home = run("rustup", "show", "home")
		}
		if home != "" {
			tc.env = append(tc.env, "RUSTUP_HOME="+home)
			tc.ro = append(tc.ro, home)
		}
	}
	tc.pin()
	return tc, nil
}

// envValue is the value of name in env, or "".
func envValue(env []string, name string) string {
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == name {
			return v
		}
	}
	return ""
}

// path is the grader's PATH.
func (tc toolchain) path() string {
	return strings.Join(append(append([]string{}, tc.bins...), confine.SystemPath), string(os.PathListSeparator))
}

// ErrToolchainSealed is a toolchain asked for after the agent has run (or after setup resolved
// them all), when it was not resolved before.
var ErrToolchainSealed = errors.New("the grader's toolchain was not resolved before the agent ran")

// sealToolchains ends the time when tools are looked up: mise reads the project's own files, so
// it must never run in a clone the agent has edited.
func (b *bench) sealToolchains() { b.sealed.Store(true) }

// toolchainOf is the language's toolchain, resolved once before any agent runs (setupGrader does
// it for every fix task) and kept for the run. After the agent has run, an unresolved language
// is an error, never a lookup: `mise which` would read the agent-edited clone's mise config.
func (b *bench) toolchainOf(ctx context.Context, t Task, dir string) (toolchain, error) {
	b.toolMu.Lock()
	defer b.toolMu.Unlock()
	if tc, ok := b.tools[t.Lang]; ok {
		return tc, nil
	}
	if b.sealed.Load() {
		return toolchain{}, fmt.Errorf("%w: %q has no toolchain from setup; refusing to run mise or a PATH lookup in %s", ErrToolchainSealed, t.Lang, dir)
	}
	tc, err := resolveToolchain(ctx, t.Lang, dir, os.Environ())
	if err != nil {
		return tc, err
	}
	if b.tools == nil {
		b.tools = map[string]toolchain{}
	}
	b.tools[t.Lang] = tc
	return tc, nil
}
