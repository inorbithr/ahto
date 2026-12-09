package crawl

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/rs/zerolog/log"

	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/lake"
)

// Plan is what a crawl of one remote would fetch: the remote, what it advertises and
// the selection. `crawl --dry-run` prints it; a crawl starts from it.
type Plan struct {
	// Input is the URL or path as given, redacted.
	Input string
	// Remote is the normalized remote; its User is never printed.
	Remote git.Normalized
	// Git is the version of git used.
	Git git.Version
	// Advertised is what ls-remote returned.
	Advertised git.Advertisement
	// Selected is what the crawl fetches.
	Selected Selected
	// Warning is a Git version warning, if any.
	Warning string
}

// Input is one positional argument of crawl, checked before any git process starts.
type Input struct {
	// Arg is the argument as the user typed it, redacted. Messages echo it rather than
	// the absolute path a relative argument resolves to.
	Arg string
	// Remote is the normalized remote.
	Remote git.Normalized
	runner *git.Runner
}

// WithIdentity is in filed under n, another repository's normalized URL, while git still
// fetches from in's own: a copy of a repository, such as a cut of its history, kept as the
// repository the URL names (the bench's cut lake, issue 1347).
func (in Input) WithIdentity(n git.Normalized) Input {
	in.Remote.IdentityKey, in.Remote.Scheme, in.Remote.Host, in.Remote.Path = n.IdentityKey, n.Scheme, n.Host, n.Path
	return in
}

// ResolveInputs checks and normalizes every argument before any git call: a crawl with
// one bad argument runs nothing. It reports every bad argument at once.
func ResolveInputs(s lake.Settings, args []string) ([]Input, error) {
	var in []Input
	var errs []error
	for _, a := range args {
		i, err := ResolveInput(s, a)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		in = append(in, i)
	}
	return in, errors.Join(errs...)
}

// ResolveInput normalizes one argument with git.NormalizeURL. A local path must be an
// existing directory that looks like a git repository (a .git entry, or HEAD and
// objects/ for a bare one); the scheme must be one the settings allow.
func ResolveInput(s lake.Settings, raw string) (Input, error) {
	in := Input{Arg: git.Redact(raw)}
	n, err := git.NormalizeURL(raw)
	if err != nil {
		return in, fmt.Errorf("crawl: %q: %w", in.Arg, err)
	}
	in.Remote = n
	if n.Scheme == "file" {
		if err := checkLocal(in.Arg, n.Path); err != nil {
			return in, err
		}
	}
	if in.runner, err = git.NewRunner(s.Git, git.Target{Scheme: n.Scheme, Host: n.Host, Path: n.Path, User: n.User}); err != nil {
		return in, fmt.Errorf("crawl: %q: %w", in.Arg, err)
	}
	return in, nil
}

// checkLocal says in one line why a local path cannot be crawled. arg is how the user
// typed it; dir is its absolute path, which is not printed.
func checkLocal(arg, dir string) error {
	info, err := os.Stat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("crawl: %q is not a URL and no directory by that name exists", arg)
	case err != nil:
		return fmt.Errorf("crawl: %q: %w", arg, errors.Unwrap(err))
	case !info.IsDir():
		return fmt.Errorf("crawl: %q is a file, not a URL or a git repository", arg)
	case !looksLikeRepo(dir):
		return fmt.Errorf("crawl: %q is a directory but not a git repository", arg)
	}
	return nil
}

// looksLikeRepo reports a work tree (a .git entry) or a bare repository (HEAD and
// objects/). git has the last word; this only catches the common mistake early.
func looksLikeRepo(dir string) bool {
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
		return true
	}
	head, herr := os.Stat(filepath.Join(dir, "HEAD"))
	objs, oerr := os.Stat(filepath.Join(dir, "objects"))
	return herr == nil && oerr == nil && head.Mode().IsRegular() && objs.IsDir()
}

// Discover checks Git, lists the remote's refs and selects what to fetch. It writes
// nothing.
func Discover(ctx context.Context, s lake.Settings, in Input, sel Selection) (Plan, error) {
	p := Plan{Input: in.Arg, Remote: in.Remote}
	if in.runner == nil {
		return p, fmt.Errorf("crawl: %q was not resolved", in.Arg)
	}
	r := in.runner
	var err error
	if s.Git.NoRedirects {
		// A fetch a remote caller started reaches the host it names: a redirect within the
		// host is followed here, one to another host stops the crawl (issue #1239).
		if p.Remote.FetchURL, err = git.SameHostURL(ctx, in.Remote.FetchURL); err != nil {
			return p, fmt.Errorf("crawl: %q: %w", in.Arg, err)
		}
	}
	if p.Git, err = r.RequireVersion(ctx); err != nil {
		return p, err
	}
	if level, msg := git.CheckVersion(p.Git); level == git.CheckWarn {
		p.Warning = msg
	}
	if p.Advertised, err = r.LsRemote(ctx, p.Remote.FetchURL, sel.Patterns()); err != nil {
		if in.Remote.Scheme == "file" {
			log.Debug().Err(err).Msg("git ls-remote of a local path failed")
			return p, fmt.Errorf("crawl: %q is not a git repository git can read (exit %d; --log-level debug shows git's message)", in.Arg, git.ExitCode(err))
		}
		return p, err
	}
	if limit := s.Limits.MaxRefs; limit > 0 && len(p.Advertised.Refs) > limit {
		return p, fmt.Errorf("crawl: %s advertises %d refs, more than lake.limits.max_refs (%d)", in.Arg, len(p.Advertised.Refs), limit)
	}
	if p.Selected, err = selectRefs(p.Advertised, sel); err != nil {
		return p, fmt.Errorf("crawl: %s: %w", in.Arg, err)
	}
	return p, nil
}
