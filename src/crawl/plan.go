package crawl

import (
	"context"
	"fmt"

	"github.com/0x19/ahto/src/git"
	"github.com/0x19/ahto/src/lake"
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

// Discover normalizes the remote, checks Git, lists the remote's refs and selects what
// to fetch. It writes nothing.
func Discover(ctx context.Context, s lake.Settings, raw string, sel Selection) (Plan, error) {
	p := Plan{Input: git.Redact(raw)}
	n, err := git.NormalizeURL(raw)
	if err != nil {
		return p, err
	}
	p.Remote = n
	r, err := git.NewRunner(s.Git, git.Target{Scheme: n.Scheme, Host: n.Host})
	if err != nil {
		return p, err
	}
	if p.Git, err = r.RequireVersion(ctx); err != nil {
		return p, err
	}
	if level, msg := git.CheckVersion(p.Git); level == git.CheckWarn {
		p.Warning = msg
	}
	if p.Advertised, err = r.LsRemote(ctx, n.FetchURL, sel.Patterns()); err != nil {
		return p, err
	}
	if limit := s.Limits.MaxRefs; limit > 0 && len(p.Advertised.Refs) > limit {
		return p, fmt.Errorf("crawl: %s advertises %d refs, more than lake.limits.max_refs (%d)", git.Redact(n.FetchURL), len(p.Advertised.Refs), limit)
	}
	if p.Selected, err = selectRefs(p.Advertised, sel); err != nil {
		return p, fmt.Errorf("crawl: %s: %w", git.Redact(n.FetchURL), err)
	}
	return p, nil
}
